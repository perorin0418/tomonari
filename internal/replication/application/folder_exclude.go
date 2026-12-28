package application

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"
)

// excludeRun は、除外の記載を読み終えたかです（POL-0148-EXCLUDES-READ-FIRST）。
type excludeRun struct {
	read     bool
	stale    bool                 // 読み終えた後に、切れたか停止した：つながって見回るときに読み直す（POL-0148）
	tags     map[string]string    // 読み終えたときの、保管庫での名前 → 版の識別
	local    string               // そのときの、手元の記載の様子
	sealedAt map[string]time.Time // 直せない記載ごとの、見つけた時刻（つながっていて、止めていない見回りで数える）
	told     map[string]bool      // 覚えを読めない項目の、通知を頼んだ記載（状態のファイルに残せない）
	failedAt time.Time            // つながっているのに読み終えられない間の、始まりの時刻
}

// 除外をまだ読み終えていない理由の文です。
const (
	unreadYet     = "除外の指定を、保管庫からまだ読み終えていない"
	unreadOffline = "保管庫につながっていないので、除外の指定をまだ読み終えていない"
)

func (e *Engine) excludeTarget(item domain.ItemName, file string) target {
	return target{kind: domain.ExcludeEntry, name: domain.MemberName(item, file), locs: []string{path.Join(e.excludeDir(item), file)}}
}

func (e *Engine) excludeDir(item domain.ItemName) string {
	return path.Join(e.ExcludeDir, e.entryFiles[item])
}

// excludeFiles は、項目の除外の記載の写しを、ファイル名ごとに返します。
func (e *Engine) excludeFiles(item domain.ItemName) map[string]*domain.ReplicaFile {
	out := map[string]*domain.ReplicaFile{}
	for _, rf := range e.st.Replicas {
		if rf.Kind != domain.ExcludeEntry {
			continue
		}
		if it, file, ok := domain.SplitMember(rf.Name); ok && it == item {
			out[file] = rf
		}
	}
	return out
}

// healExcludes は、手元の除外の記載が無くなった・壊れたときに、覚えているそろった版で書き戻します。変更には数えません。
func (e *Engine) healExcludes(items []domain.SyncItem) ([]domain.SyncItem, error) {
	healed := false
	for _, it := range e.folders {
		name := domain.ItemName(it.Name)
		if it.State == ssdomain.Removed || e.entryFiles[name] == "" {
			continue
		}
		for file, rf := range e.excludeFiles(name) {
			t := e.excludeTarget(name, file)
			p := rf.Places[t.locs[0]]
			if p == nil || p.Base == nil || !p.Base.Exists {
				continue
			}
			content, ok := rf.Contents[p.Base.Hash]
			if !ok || !e.excludeLost(it, file, t.locs[0], p.Base.Hash) {
				continue
			}
			if err := e.FS.WriteAt(t.locs[0], content, p.Base.At.Add(e.st.Skew)); err != nil {
				e.warn(err)
				continue
			}
			delete(e.st.Observed, t.locs[0])
			healed = true
		}
	}
	if !healed {
		return items, nil
	}
	return e.items()
}

// excludeLost は、手元の記載が、無いか、そろった版と違う読めない中身になっているかです。
func (e *Engine) excludeLost(it domain.SyncItem, file, loc, base string) bool {
	fi, err := e.FS.Stat(loc)
	if err != nil {
		return false
	}
	if !fi.Exists {
		return true
	}
	if !slices.Contains(it.UnreadableExcludes, file) {
		return false
	}
	b, err := e.FS.Read(loc)
	return err == nil && hashOf(b) != base
}

// syncExcludes は、フォルダーの項目の除外の記載を、項目の記載と中のファイルより先にそろえます（POL-0148）。
func (e *Engine) syncExcludes(noticed map[string]bool, full bool) error {
	e.heldEntries, e.waitEntries = map[domain.ItemName]bool{}, map[domain.ItemName]bool{}
	if e.owedEntries == nil {
		e.owedEntries = map[domain.ItemName]bool{}
	}
	reload := false
	for _, it := range e.folders {
		if it.State == ssdomain.Removed || e.entryFiles[domain.ItemName(it.Name)] == "" {
			continue
		}
		f, r, _ := e.tendFolder(it)
		if f == nil {
			continue
		}
		wrote, err := e.syncExcludesOf(f, r, noticed, full)
		reload = reload || wrote
		if err != nil {
			return err
		}
		if f.Damaged == "" && e.waitEntry(f, r) { // 覚えを読めない項目は待たない。除外の記載の送り受けは続ける（REQ-0011-15）
			e.waitEntries[domain.ItemName(e.entryFiles[f.Item])] = true
			e.again = true
		}
		for _, rf := range e.excludeFiles(f.Item) {
			if rf.Unsent != nil {
				e.heldEntries[domain.ItemName(e.entryFiles[f.Item])] = true
			}
		}
	}
	if !reload {
		return nil
	}
	if _, err := e.items(); err != nil {
		return err
	}
	for _, it := range e.folders {
		if it.State == ssdomain.Listed {
			e.tendFolder(it)
		}
	}
	return nil
}

// waitEntry は、除外を読み終えるまで、項目の記載を保管庫と比べずに待つかです（REQ-0011-09）。待つのは写したことのある項目だけで、
// つながっているのに 1 分続けて読み終えられなければ、最後に読み終えた除外に当たらない変更の時刻を記載に映して、待つのをやめます。
func (e *Engine) waitEntry(f *domain.FolderReplica, r *folderRun) bool {
	if !e.online || r.exclude.read || !f.Synced() {
		return false
	}
	if r.item.ExcludesUnreadable || len(f.Sealed) > 0 {
		return false // 読めないと分かって止まっている：書き換えを数えずに、すぐ比べる
	}
	if e.Clock.Now().Sub(r.exclude.failedAt) < time.Minute {
		return true
	}
	if f.State == domain.Syncing && f.EverRead {
		if !r.scanned(f) {
			e.scanFolder(f, r)
		}
		r.meet(f)
		e.touchEntry(f.Item, e.newestChange(f, r))
	}
	return false
}

func (e *Engine) localExcludes(item domain.ItemName) (files []string, id string, err error) {
	dir := e.excludeDir(item)
	all, err := e.FS.List(dir)
	if err != nil {
		return nil, "", err
	}
	slices.Sort(all)
	var b strings.Builder
	for _, file := range all {
		if !safeEntryFile(file) {
			continue
		}
		c, err := e.FS.Read(path.Join(dir, file))
		if err != nil {
			continue
		}
		files = append(files, file)
		b.WriteString(file + "=" + hashOf(c) + "\n")
	}
	return files, b.String(), nil
}

func (e *Engine) syncExcludesOf(f *domain.FolderReplica, r *folderRun, noticed map[string]bool, full bool) (wrote bool, err error) {
	x := &r.exclude
	files, id, err := e.localExcludes(f.Item)
	if err != nil { // 除外のフォルダーを開けない：この項目だけを止める（E2E-0012）
		x.read, f.Unread, e.missed = false, "除外の記載のフォルダーを読めない："+err.Error(), true
		return false, nil
	}
	prefix := e.folderPrefix(prefixExclude, f.Item)
	need := !x.read || !f.EverRead || e.online && x.stale || full || id != x.local || noticed[r.entryKey]
	for k := range noticed {
		need = need || strings.HasPrefix(k, prefix)
	}
	if !need {
		return false, nil
	}
	x.read = false
	defer func() {
		if _, now, lerr := e.localExcludes(f.Item); lerr == nil {
			wrote = now != id
			x.local = now
		}
		if x.read {
			f.Unread, f.EverRead = "", true
		}
		e.st.touchFolder(f.Item)
	}()
	for _, file := range files { // 手元の変更を、先に覚える（つながらない間に足した除外も、すぐに当てはめる）
		if !slices.Contains(r.item.UnreadableExcludes, file) {
			if err := e.noteExclude(f.Item, file); err != nil {
				return false, err
			}
		}
	}
	if !e.online {
		x.failedAt = time.Time{}
		f.Unread = unreadOffline
		return false, nil
	}
	f.Unread = unreadYet
	if x.failedAt.IsZero() {
		x.failedAt = e.Clock.Now()
	}
	failed := func(err error) {
		f.Unread = "除外の指定を保管庫から読み出せない：" + err.Error()
		e.missed = true // この項目だけを止める
	}
	for attempt := 0; attempt < 4; attempt++ {
		tags, err := e.Vault.ListVersions(prefix)
		if errors.Is(err, domain.ErrOffline) {
			e.wentOffline(err)
			return false, nil
		}
		if err != nil {
			failed(err)
			return false, nil
		}
		done, err := e.alignExcludes(f, r, files, tags)
		if errors.Is(err, domain.ErrOffline) {
			e.wentOffline(err)
			return false, nil
		}
		if errors.Is(err, domain.ErrRemoved) {
			return false, err
		}
		if err != nil {
			failed(err)
			return false, nil
		}
		if done {
			x.read, x.stale, x.tags, x.failedAt = true, false, tags, time.Time{}
			break
		}
	}
	return false, nil
}

func (e *Engine) noteExclude(item domain.ItemName, file string) error {
	online := e.online
	e.online = false
	defer func() { e.online = online }()
	if err := e.reconcile(e.excludeTarget(item, file), false); err != nil && !isLocalRead(err) {
		return err
	}
	return nil
}

// alignExcludes は、並べた記載と手元の記載の違うものをそろえます。違いが無ければ done です。
func (e *Engine) alignExcludes(f *domain.FolderReplica, r *folderRun, local []string, tags map[string]string) (done bool, err error) {
	known := e.excludeFiles(f.Item)
	for _, file := range local {
		if known[file] == nil {
			known[file] = nil
		}
	}
	keys := map[string]string{}
	for file := range known {
		keys[e.excludeKey(f.Item, file)] = file
	}
	for k, tag := range f.Sealed {
		if tags[k] != tag {
			delete(f.Sealed, k) // 直ったか、替わった：読み直す
		}
	}
	todo := map[string]bool{}
	for k, tag := range tags {
		if _, sealed := f.Sealed[k]; sealed {
			continue
		}
		file, ok := keys[k]
		if ok {
			if rf := known[file]; rf == nil || rf.VaultVersion != tag || rf.Unsent != nil {
				todo[file] = true
			}
			continue
		}
		obj, err := e.Vault.Get(k)
		if errors.Is(err, domain.ErrNotFound) {
			continue
		}
		if err != nil {
			return false, err
		}
		var env envelope
		if e.openJSON(obj.Data, &env) != nil {
			f.Seal(k, tag)
			continue
		}
		if env.Kind == domain.ExcludeEntry && env.Name == f.Item && safeEntryFile(env.Path) && e.excludeKey(f.Item, env.Path) == k {
			todo[env.Path] = true
		}
	}
	for file, rf := range known {
		if p := e.excludeTarget(f.Item, file).locs[0]; rf != nil && rf.Unsent == nil && rf.Place(p).Base == nil && tags[e.excludeKey(f.Item, file)] == "" && !slices.Contains(local, file) {
			delete(e.st.Replicas, replicaKey(rf.Kind, rf.Name)) // 手元にも保管庫にも無く、そろえた版も無い：ほかの PC が捨てた
			continue
		}
		if _, there := tags[e.excludeKey(f.Item, file)]; !there && (rf != nil || !slices.Contains(r.item.UnreadableExcludes, file)) {
			todo[file] = true
		}
	}
	for _, file := range slices.Sorted(maps.Keys(todo)) {
		if err := e.alignExclude(f, r, file, tags); err != nil {
			return false, err
		}
	}
	return len(todo) == 0 && e.excludesSettled(f, r), nil
}

// excludesSettled は、手元の読める記載がどれも、そろった版のとおりかです。違うもの（まだ取り上げていない変更）があれば、読み終えていません。
func (e *Engine) excludesSettled(f *domain.FolderReplica, r *folderRun) bool {
	files, _, err := e.localExcludes(f.Item)
	if err != nil {
		return false
	}
	known := e.excludeFiles(f.Item)
	for _, file := range files {
		if slices.Contains(r.item.UnreadableExcludes, file) {
			continue
		}
		b, err := e.FS.Read(path.Join(e.excludeDir(f.Item), file))
		if err != nil || known[file] == nil {
			return false
		}
		if p := known[file].Places[path.Join(e.excludeDir(f.Item), file)]; p == nil || p.Base == nil || !p.Base.Exists || p.Base.Hash != hashOf(b) {
			if nerr := e.noteExclude(f.Item, file); nerr != nil {
				e.warn(nerr)
			}
			return false
		}
	}
	return true
}

func (e *Engine) excludeKey(item domain.ItemName, file string) string {
	return e.objectKey(domain.ExcludeEntry, domain.MemberName(item, file))
}

func (e *Engine) alignExclude(f *domain.FolderReplica, r *folderRun, file string, tags map[string]string) error {
	t := e.excludeTarget(f.Item, file)
	rf := e.replica(t.kind, t.name)
	if rf.Place(t.locs[0]).Base == nil && slices.Contains(r.item.UnreadableExcludes, file) {
		if err := e.FS.Remove(t.locs[0]); err != nil { // 読めない記載は変更に数えない：保管庫の版で置き直す
			return err
		}
		delete(e.st.Observed, t.locs[0])
	}
	err := e.reconcile(t, true)
	switch {
	case err == nil, isLocalRead(err):
		return nil
	case !errors.Is(err, errSealed) && !errors.Is(err, errMisplaced):
		return err
	}
	// 復号できない：この PC がそろえた版（外した印の無いもの）で書き直す。無ければ、直せる PC を待つ。
	k := e.excludeKey(f.Item, file)
	if p := rf.Place(t.locs[0]); p.Base != nil && p.Base.Exists {
		content := rf.Contents[p.Base.Hash]
		if _, listed := ssdomain.ExcludeText(string(f.Item), file, content); listed {
			v := vaultSide{tag: tags[k]}
			v.Known = true
			env := envelope{Kind: t.kind, Name: t.name, Exists: true, Content: content, At: atOf(p.Base.At), Maker: p.Base.Maker, ID: newID()}
			tag, err := e.putEnvelope(t, env, v)
			if err == nil {
				rf.Unsent, rf.VaultVersion = nil, tag
				return nil
			}
			if !isPrecondition(err) {
				return err
			}
			return nil
		}
	}
	f.Seal(k, tags[k])
	return nil
}

// noticeSealed は、直せない記載が 1 分続いたことを、記載 1 つにつき 1 回だけ知らせます。同時に 1 分に達した分は、1 つにまとめます（POL-0148）。
func (e *Engine) noticeSealed(f *domain.FolderReplica, r *folderRun) {
	x := &r.exclude
	if !e.online || x.sealedAt == nil {
		x.sealedAt = map[string]time.Time{} // 切れたら、初めから数え直す
	}
	if !e.online {
		return
	}
	gone := func(k string) bool { _, still := f.Sealed[k]; return !still }
	maps.DeleteFunc(x.sealedAt, func(k string, _ time.Time) bool { return gone(k) })
	if x.read {
		maps.DeleteFunc(x.told, func(k string, _ bool) bool { return gone(k) })
	}
	if x.read {
		maps.DeleteFunc(f.Noticed, func(k string, _ bool) bool { return gone(k) }) // 直ったものだけ、知らせたことを忘れる
	}
	var due []string
	for _, k := range slices.Sorted(maps.Keys(f.Sealed)) {
		switch at, seen := x.sealedAt[k]; {
		case f.Noticed[k] || x.told[k]:
		case !seen:
			x.sealedAt[k] = e.Clock.Now()
		case e.Clock.Now().Sub(at) >= time.Minute:
			due = append(due, k)
		}
	}
	if len(due) == 0 {
		return
	}
	if x.told == nil {
		x.told = map[string]bool{}
	}
	if f.Noticed == nil {
		f.Noticed = map[string]bool{}
	}
	for _, k := range due {
		f.Noticed[k] = true
		if f.Damaged != "" {
			x.told[k] = true
		}
	}
	e.st.touchFolder(f.Item)
	names, patterns := e.sealedNames(f, due)
	e.events().FolderNoticeRequested(domain.FolderNoticeRequested{Item: f.Item, Text: sealedText(f.Item, names, patterns, e.Screen)})
}

// recountExcludes は、入れ替え待ちの停止に入ったので、除外の 1 分を、解いた後に初めから数え直させます（POL-0101・POL-0148）。
func (e *Engine) recountExcludes() {
	for _, r := range e.fruns {
		r.exclude.sealedAt, r.exclude.failedAt = nil, time.Time{}
	}
	e.staleExcludes()
}

// staleExcludes は、つながりが切れたか停止したので、次につながって見回るときに、除外を読み直させます（POL-0148）。
func (e *Engine) staleExcludes() {
	for _, r := range e.fruns {
		r.exclude.stale = true
	}
}

// excludesMoved は、手元の除外の記載が、読み終えたときから変わったかです。
func (e *Engine) excludesMoved(f *domain.FolderReplica, r *folderRun) bool {
	_, id, err := e.localExcludes(f.Item)
	return err != nil || id != r.exclude.local
}

// waitUnread は、まだ 1 度も読んでいないファイルの残る項目の記載を、読み終えるまで比べずに待たせます。
// 止まっていた間の書き換えを、外したことと比べる前に数えるためです（REQ-0011-09）。
func (e *Engine) waitUnread() {
	for _, it := range e.folders {
		name := domain.ItemName(it.Name)
		f, r := e.st.Folders[name], e.fruns[name]
		if f == nil || r == nil || f.State != domain.Syncing || !f.Synced() {
			continue
		}
		for _, root := range r.usable(f) {
			if r.trees[root].unseen > 0 {
				e.waitEntries[domain.ItemName(e.entryFiles[name])], e.again = true, true
			}
		}
	}
}

// ExcludeCount は、除外を足すと、同期をやめるファイルと、戻せなくなる版の数です（POL-0156-EXCLUDED-PURGED）。
type ExcludeCount struct {
	Files    int
	Versions int
	Names    []string // 当てはまるファイルの、はじめの数個
}

// ErrCountOffline は、保管庫につながっていないので、数えられないことを表します。
var ErrCountOffline = errors.New("保管庫につながっていないので、同期をやめるファイルと、戻せなくなる版の数を数えられません。保管庫に残っている中身は、つながったときに消えて、戻せなくなります")

// errCountUnseen は、この PC がまだこの項目の中身を確かめていないので、数えられないことを表します。
var errCountUnseen = errors.New("この PC では、この項目の中身をまだ確かめていないので、同期をやめるファイルと、戻せなくなる版の数は分かりません。保管庫に残っている中身は消えて、戻せなくなります")

// CountExcluded は、指定を足すと同期をやめることになるファイルと、戻せなくなる版を数えます。何も変えません。
func (e *Engine) CountExcluded(name domain.ItemName, patterns []string) (ExcludeCount, error) {
	var n ExcludeCount
	if _, err := (domain.SyncItem{}).ExcluderIf(patterns); err != nil {
		return n, err // 書き方の誤りは、ほかの確かめより先に断る
	}
	done, err := e.begin()
	if err != nil {
		return n, err
	}
	defer done()
	if e.st.Membership.State != domain.Joined {
		return n, ErrNotJoined
	}
	if e.Cipher == nil {
		return n, domain.ErrNotVerified
	}
	f := e.st.Folders[name]
	if f == nil {
		return n, errCountUnseen
	}
	if _, err := e.items(); err != nil {
		return n, err
	}
	var item domain.SyncItem
	for _, it := range e.folders {
		if domain.ItemName(it.Name) == name {
			item = it
		}
	}
	match, err := item.ExcluderIf(patterns)
	if err != nil {
		return n, err
	}
	hit := func(p string) bool { return match(p, false) }
	if e.st.Link.cut() {
		return n, ErrCountOffline
	}
	paths, err := e.pathsIn(f, prefixMember)
	if errors.Is(err, domain.ErrOffline) {
		return n, ErrCountOffline
	}
	if err != nil {
		return n, err
	}
	files := map[string]bool{}
	for p, ks := range paths {
		if m := f.Members[p]; hit(p) && len(ks) > 0 && (m == nil || m.Meta == nil || m.Meta.Now.Exists) {
			files[p] = true
		}
	}
	for p, m := range f.Members {
		for _, pl := range m.Places {
			if hit(p) && pl.Base != nil && pl.Base.Exists {
				files[p] = true
			}
		}
	}
	n.Files = len(files)
	n.Names = slices.Sorted(maps.Keys(files))
	n.Names = n.Names[:min(len(n.Names), planNames)]
	old, err := e.pathsIn(f, prefixMemberBackup)
	if errors.Is(err, domain.ErrOffline) {
		return n, ErrCountOffline
	}
	for p, ks := range old {
		if hit(p) {
			n.Versions += len(ks)
		}
	}
	return n, err
}

// pathsIn は、保管庫の、項目の接頭辞の下にあるものを、中のファイルのパスごとにまとめます。知らない名前は、1 つ読んで確かめます。
func (e *Engine) pathsIn(f *domain.FolderReplica, prefix string) (map[string][]string, error) {
	base := e.folderPrefix(prefix, f.Item)
	keys, err := e.Vault.List(base)
	if err != nil {
		return nil, err
	}
	known := map[string]string{}
	for p := range f.Members {
		known[e.memberID(f.Item, p)] = p
	}
	out := map[string][]string{}
	for _, k := range keys {
		id, _, _ := strings.Cut(strings.TrimPrefix(k, base), "/")
		p, ok := known[id]
		if !ok {
			obj, err := e.Vault.Get(k)
			if errors.Is(err, domain.ErrOffline) {
				return nil, err
			}
			var rec struct {
				Path string `json:"q"`
			}
			if err != nil || e.openJSON(obj.Data, &rec) != nil || e.memberID(f.Item, rec.Path) != id {
				continue
			}
			p, known[id] = rec.Path, rec.Path
		}
		out[p] = append(out[p], k)
	}
	return out, nil
}

// memberID は、保管庫での名前のうち、中のファイルのパスから作る部分です。
func (e *Engine) memberID(item domain.ItemName, p string) string {
	return e.objectName(string(domain.FolderMember), string(domain.MemberName(item, p)))
}

// DiscardSealed は、復号できない除外の記載を、保管庫から消します（REQ-0012-16）。file は、状態に示した名前です。
func (e *Engine) DiscardSealed(name domain.ItemName, file string) error {
	done, err := e.begin()
	if err != nil {
		return err
	}
	defer done()
	if e.st.Membership.State != domain.Joined {
		return ErrNotJoined
	}
	if err := e.refuse(); err != nil {
		return err
	}
	f := e.st.Folders[name]
	if f == nil {
		return fmt.Errorf("%s は%w", name, ErrItemRemoved)
	}
	if _, err := e.items(); err != nil {
		return err
	}
	for _, it := range e.folders {
		if domain.ItemName(it.Name) == name {
			f, _, _ = e.tendFolder(it)
		}
	}
	if f.State == domain.Untracked {
		return fmt.Errorf("この PC には %s の置き場所が無いので、記載を捨てられません。置き場所のある PC で捨ててください", name)
	}
	k := ""
	for key := range f.Sealed {
		if id, _, _ := strings.Cut(file, "-"); id == sealedID(key) {
			k = key
		}
	}
	if k == "" {
		return fmt.Errorf("%s に、読めない除外の記載 %s はありません（もう直ったか、捨てられています）。tomonari status で確かめてください", name, file)
	}
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return err
	}
	version, err := e.sealedUnchanged(f, k, file)
	if err != nil {
		return err
	}
	if version != "" {
		err = e.Vault.DeleteIf(k, version)
		if errors.Is(err, domain.ErrPrecondition) { // 確かめてから消すまでの間に変わった
			now, serr := e.sealedUnchanged(f, k, file)
			if serr != nil {
				return serr
			}
			if now == "" {
				version, err = "", nil // その間に、ほかの PC が捨てた
			}
		}
		if err != nil {
			return err
		}
	}
	for file, rf := range e.excludeFiles(name) {
		if e.excludeKey(name, file) == k {
			delete(e.st.Replicas, replicaKey(rf.Kind, rf.Name))
		}
	}
	delete(f.Sealed, k)
	e.runOf(name).exclude.read = false
	e.st.touchFolder(name)
	if version == "" {
		return fmt.Errorf("%s の除外の記載 %s は、すでに捨てられています（ほかの PC で捨てたか、項目を外しました）。%s", name, file, afterSealed(f))
	}
	return nil
}

// sealedUnchanged は、消す直前に保管庫の記載を読み直し、利用者に見せたときのままかを確かめます。変わっていれば、消さずに、
// 直ったことか、今の記載の名前を示します。返す版は、条件付きの削除に使います（もう無ければ空）（ほかの PC が直したばかりの除外を消して、当たっていたファイルを送らないため。REQ-0012-16）。
func (e *Engine) sealedUnchanged(f *domain.FolderReplica, k, shown string) (version string, err error) {
	obj, err := e.Vault.Get(k)
	if errors.Is(err, domain.ErrNotFound) {
		return "", nil // もう捨てられている
	}
	if err != nil {
		return "", err
	}
	if sealedName(k, obj.Version) == shown {
		return obj.Version, nil
	}
	e.runOf(f.Item).exclude.read = false
	e.st.touchFolder(f.Item)
	var env envelope
	if e.openJSON(obj.Data, &env) == nil {
		delete(f.Sealed, k)
		return "", fmt.Errorf("%s の除外の記載 %s は、もう直っています（ほかの PC が正しい記載に書き直しました）。捨てていません。%s", f.Item, shown, afterSealed(f))
	}
	f.Seal(k, obj.Version)
	return "", fmt.Errorf("%s の除外の記載 %s は、確かめている間に別の中身に変わったので、捨てていません。今の記載は %s です。捨てるなら、この名前でもう一度操作してください", f.Item, shown, sealedName(k, obj.Version))
}

// afterSealed は、読めない記載が無くなった後にどうなるかの文です。
func afterSealed(f *domain.FolderReplica) string {
	if f.Damaged != "" {
		return "この項目は、この PC の中の同期の覚えも読めないので、置き場所を指定し直すまで止まったままです"
	}
	if len(f.Sealed) > 0 {
		return "この項目には、ほかにも復号できない除外の記載があるので、止まったままです"
	}
	return "このまま同期を再開します"
}

// sealedID は、復号できない記載の、保管庫での名前から作る部分です。
func sealedID(key string) string {
	id := key[strings.LastIndex(key, "/")+1:]
	return id[:min(len(id), 16)]
}

// sealedName は、復号できない記載を、利用者に示すときの名前です。見せたときから変わったことに気づけるよう、中身の版も入れます。
func sealedName(key, tag string) string { return sealedID(key) + "-" + hashOf([]byte(tag))[:6] }
