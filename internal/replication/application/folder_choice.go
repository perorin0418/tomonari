package application

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"
)

// PendingFolder は、フォルダーの項目の選び待ちです（POL-0153-FOLDER-CHOICE）。
type PendingFolder struct {
	Locations []string        // 選べる置き場所
	Differs   []PendingDiffer // 中身の違うファイル
	Missing   []string        // 無くなっていたファイル
	NoShared  bool            // 保管庫にまだ何も無いので、共有のものは選べない
	Differed  bool            // 違うファイルの方は、もう選んだ
	Decided   bool            // 無くなっていたファイルの方は、もう選んだ
}

// PendingDiffer は、中身の違うファイルの 1 つです。中身は PendingFile で見ます。
type PendingDiffer struct {
	Path   string
	Reason domain.PendingReason
	Locals []PendingSide
	Shared PendingSide
}

// 無くなっていたファイルの選び方です。
const (
	MissingRestore = "restore"
	MissingDelete  = "delete"
)

// ErrNoShared は、共有のものがまだ無いので選べないことを表します。
var ErrNoShared = errors.New("共有のものはまだありません。この PC の置き場所のどれかを選んでください")

// openFolder は、常駐とは別のプロセスからでも比べられるよう、フォルダーを並べ、保管庫の版の一覧を読みます。
func (e *Engine) openFolder(name domain.ItemName) (f *domain.FolderReplica, r *folderRun, online bool, err error) {
	if _, err := e.items(); err != nil {
		return nil, nil, false, err
	}
	i := slices.IndexFunc(e.folders, func(it domain.SyncItem) bool { return domain.ItemName(it.Name) == name })
	if i < 0 {
		return nil, nil, false, fmt.Errorf("%s は%w", name, ErrItemRemoved)
	}
	it := e.folders[i]
	switch it.State {
	case ssdomain.Removed:
		return nil, nil, false, fmt.Errorf("%s は%w", name, ErrItemRemoved)
	case ssdomain.Invalid:
		return nil, nil, false, fmt.Errorf("%s の記載の形が誤っています。tomonari item add --folder %s で直してください", name, name)
	}
	if f, r, _ = e.tendFolder(it); f == nil || f.Damaged != "" {
		return nil, nil, false, fmt.Errorf("%s の、この PC の中の同期の覚えを読めません。tomonari status で直し方を確かめてください", name)
	}
	e.st.touchFolder(name)
	for e.scanFolder(f, r); slices.ContainsFunc(r.usable(f), func(root string) bool { return len(r.trees[root].unread) > 0 }); {
		e.scanFolder(f, r)
	}
	if e.st.Link.cut() || e.Cipher == nil {
		return f, r, false, nil
	}
	job := e.listJob(f, r)
	if err := job.run(e.Vault); errors.Is(err, domain.ErrOffline) {
		return f, r, false, nil
	} else if err := job.commit(f, r, err); err != nil {
		return nil, nil, false, err
	}
	return f, r, true, nil
}

// folderToken は、集めたすべてのファイルの、手元の指紋と保管庫の版を、まとめて 1 つの識別にします。
func (e *Engine) folderToken(f *domain.FolderReplica, r *folderRun) string {
	var b strings.Builder
	c := f.Choice
	for _, path := range slices.Sorted(maps.Keys(c.Differs)) {
		fmt.Fprintf(&b, "%s\n%s\n", path, r.tags[e.keyOf(f, r, path)])
		for _, root := range r.usable(f) {
			fmt.Fprintf(&b, "%s=%s\n", root, r.trees[root].files[path].hash)
		}
	}
	for _, path := range slices.Sorted(maps.Keys(c.Missing)) {
		fmt.Fprintf(&b, "-%s\n%s\n", path, r.tags[e.keyOf(f, r, path)])
	}
	return hashOf([]byte(b.String()))[:16]
}

// folderPending は、フォルダーの項目の選び待ちを見せる形にします。
func (e *Engine) folderPending(name domain.ItemName) (PendingItem, error) {
	it := PendingItem{Name: name, Reason: domain.PendingDiffers}
	f, r, online, err := e.openFolder(name)
	if err != nil {
		return it, err
	}
	p := &PendingFolder{Locations: r.usable(f), NoShared: true}
	it.Folder = p
	if f.Choice == nil {
		return it, nil
	}
	p.Missing = slices.Sorted(maps.Keys(f.Choice.Missing))
	p.Differed = len(f.Choice.Differs) > 0 && (f.Choice.DiffersShared || f.Choice.DiffersLocation != "")
	p.Decided = f.Choice.MissingAnswer != ""
	for _, path := range slices.Sorted(maps.Keys(f.Choice.Differs)) {
		m := f.Member(path)
		if online && r.check[path] {
			if err := e.fetchNow(f, r, path); err != nil {
				return it, err
			}
		}
		v := metaSide(m)
		d := PendingDiffer{Path: path, Reason: f.Choice.Differs[path], Shared: e.sharedSide(v)}
		p.NoShared = p.NoShared && !v.Known && !v.Shared
		for _, root := range r.usable(f) {
			ls := r.trees[root].files[path]
			d.Locals = append(d.Locals, PendingSide{Location: root, Exists: ls.exists, At: ls.mod})
		}
		p.Differs = append(p.Differs, d)
	}
	if it.SharedOK = online; online {
		it.Token = e.folderToken(f, r)
	}
	return it, nil
}

// fetchNow は、中のファイルの保管庫の版を、今ここで読みます。
func (e *Engine) fetchNow(f *domain.FolderReplica, r *folderRun, path string) error {
	job := e.getJob(f, r, path)
	return job.commit(f, r, job.run(e.Vault))
}

// PendingFile は、フォルダーの項目の選び待ちの、違うファイル 1 つの中身を返します。
func (e *Engine) PendingFile(name domain.ItemName, path string) (PendingItem, error) {
	it := PendingItem{Name: name}
	done, err := e.begin()
	if err != nil {
		return it, err
	}
	defer done()
	f, r, online, err := e.openFolder(name)
	if err != nil {
		return it, err
	}
	if f.Choice == nil || f.Choice.Differs[path] == "" && !f.Choice.Missing[path] {
		return it, ErrNotShown
	}
	if it.Reason = f.Choice.Differs[path]; it.Reason == "" {
		it.Reason = domain.PendingMissing
	}
	for _, root := range r.usable(f) {
		ls := r.trees[root].files[path]
		s := PendingSide{Location: root, Exists: ls.exists, At: ls.mod}
		if ls.exists {
			if s.Content, err = e.contentOf(ls); err != nil {
				return it, err
			}
		}
		it.Locals = append(it.Locals, s)
	}
	if !online {
		return it, nil
	}
	if err := e.fetchNow(f, r, path); errors.Is(err, domain.ErrOffline) {
		return it, nil
	} else if err != nil {
		return it, err
	}
	it.Shared, it.SharedOK = e.sharedSide(metaSide(f.Member(path))), true
	it.Shared.Content = r.content[path]
	return it, nil
}

// chooseFolder は、フォルダーの項目の選び待ちで、利用者が選んだものを使います。両方とも選び終えるまで写しません（POL-0153）。
func (e *Engine) chooseFolder(name domain.ItemName, c Choice) error {
	f, r, online, err := e.openFolder(name)
	if err != nil {
		return err
	}
	ch := f.Choice
	if ch == nil || f.State != domain.AwaitingChoice {
		return fmt.Errorf("%s は%w", name, ErrNotPending)
	}
	if !online {
		return ErrChoiceOnline
	}
	if c.Token == "" && ch.Shown {
		if c.Token = ch.Token; c.Token == "" {
			return ErrPendingStale
		}
	}
	if c.Token != "" && c.Token != e.folderToken(f, r) {
		return ErrPendingStale
	}
	for _, set := range [][]string{slices.Collect(maps.Keys(ch.Differs)), slices.Collect(maps.Keys(ch.Missing))} {
		for _, path := range set {
			if r.check[path] {
				if err := e.fetchNow(f, r, path); errors.Is(err, domain.ErrOffline) {
					return ErrChoiceOnline
				} else if err != nil {
					return err
				}
			}
		}
	}
	switch {
	case c.Missing != "":
		if len(ch.Missing) == 0 || c.Missing != MissingRestore && c.Missing != MissingDelete {
			return ErrNotShown
		}
		ch.MissingAnswer = c.Missing
	case len(ch.Differs) == 0:
		return ErrNotShown
	case c.Shared:
		if !slices.ContainsFunc(slices.Collect(maps.Keys(ch.Differs)), func(p string) bool {
			v := metaSide(f.Member(p))
			return v.Known || v.Shared
		}) {
			return ErrNoShared
		}
		ch.DiffersShared, ch.DiffersLocation = true, ""
	default:
		if !slices.Contains(r.usable(f), c.Location) {
			return ErrNotShown
		}
		ch.DiffersShared, ch.DiffersLocation = false, c.Location
	}
	if !ch.Answered() {
		return nil
	}
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return err
	}
	return e.applyChoice(f, r)
}

// applyChoice は、選んだ結果を、中のファイルごとの版にします。届けるのは、ふだんの見回りです。
func (e *Engine) applyChoice(f *domain.FolderReplica, r *folderRun) error {
	ch, roots := f.Choice, r.usable(f)
	contents := map[string][]byte{} // 先にすべて読む：途中で読めなければ、何も変えない
	for path := range ch.Differs {
		for _, root := range roots {
			if ls := r.trees[root].files[path]; ls.exists {
				b, err := e.contentOf(ls)
				if err != nil {
					return ErrPendingStale
				}
				contents[ls.hash] = b
			}
		}
	}
	now := e.now()
	for _, path := range slices.Sorted(maps.Keys(ch.Differs)) {
		e.chooseMember(f, r, path, roots, contents, now)
	}
	for path := range ch.Missing {
		if ch.Differs[path] != "" {
			continue // どちらを使うかで決まった
		}
		m := f.Member(path)
		v := metaSide(m)
		if ch.MissingAnswer == MissingDelete && v.Known && v.Exists {
			win := domain.Version{At: domain.OperationTime(now, v.At), Maker: e.st.Membership.Name, Before: v.Hash}
			m.Unsent, m.Chosen, m.Unseen, m.Back, m.From = &win, true, false, false, ""
			gone := slices.DeleteFunc(e.localsAt(f, r, path, m, roots), func(ls localState) bool {
				if !ls.exists || ls.ghost || ls.settled {
					return false
				}
				m.Place(ls.loc).Late = true // 書きかけの中身は、見せていない：消さずに、落ち着いてから選ばせる（POL-0147）
				return true
			})
			e.writeMember(f, r, path, m, gone, win, nil, nil)
		}
		for root, p := range m.Places {
			if p.Was == nil {
				continue
			}
			p.Was = nil
			if tv := r.trees[root]; tv != nil && !tv.files[path].exists && !tv.unsure[path] { // 中身のある置き場所と、今は見えない置き場所の「まだ比べていない」は、選んでいない
				p.Late = false
			}
		}
	}
	f.Choice = nil
	for _, root := range roots {
		if pl := f.Place(root); !pl.First && pl.WaitingOn == "" && (f.Batch == nil || !slices.Contains(f.Batch.Places, root)) {
			e.finishFirst(f, r, root)
		}
	}
	f.Settle(len(r.roots), false)
	e.countLeft(f, r)
	return nil
}

func (e *Engine) chooseMember(f *domain.FolderReplica, r *folderRun, path string, roots []string, contents map[string][]byte, now time.Time) {
	m := f.Member(path)
	locals, v := e.localsAt(f, r, path, m, roots), metaSide(m)
	locals = slices.DeleteFunc(locals, func(ls localState) bool { return ls.exists && ls.hash == "" }) // 読めない置き場所は後回しのまま残す（POL-0147）
	var pick, newest *localState
	for i := range locals {
		ls := &locals[i]
		if !ls.exists || ls.ghost {
			continue
		}
		if ls.loc == f.Choice.DiffersLocation {
			pick = ls
		}
		if newest == nil || ls.mod.After(newest.mod) {
			newest = ls
		}
		m.Place(ls.loc).Late = false
	}
	if pick == nil && !v.Known && !v.Shared {
		pick = newest // 保管庫に無いので、残りの中でいちばん新しいものにする
	}
	win := v.Version
	if pick != nil {
		win = domain.Version{Exists: true, Hash: pick.hash, At: domain.OperationTime(now, v.At), Maker: e.st.Membership.Name}
	}
	kept := map[string]bool{}
	for _, ls := range locals {
		if !ls.exists || ls.ghost || kept[ls.hash] || ls.version().Same(win) {
			continue
		}
		kept[ls.hash] = true
		b := BackupToSend{DeletedAt: now, Content: contents[ls.hash], Kind: keptAs(win), Maker: e.st.Membership.Name, Exec: r.trees[ls.loc].exec[path]}
		if !win.Exists {
			b.By, b.ErasedAt = e.st.Membership.Name, now
		}
		e.queueBackup(m, b)
	}
	switch {
	case pick != nil:
		m.Unsent, m.Chosen, m.Unseen, m.Back, m.From = &win, true, false, false, ""
		e.noteExec(r, path, m, locals)
		e.writeMember(f, r, path, m, locals, win, contents[pick.hash], nil)
	case !win.Exists:
		m.Unsent, m.VaultVersion = nil, v.tag
		e.writeMember(f, r, path, m, locals, win, nil, &win)
	default:
		m.Unsent = nil
		for _, ls := range locals { // 手元の中身を「変わっていない」とみなし、共有の中身を受け取らせる
			p := m.Place(ls.loc)
			p.Base, p.Stale = nil, nil
			if ls.exists && !ls.ghost {
				p.Base, p.Vault = copyOf(ls.version()), copyOf(ls.version())
			} else if !ls.exists {
				p.Was, p.Late = nil, false // 共有のものに決まった：無くなっていたことを、もう一度尋ねない
			}
		}
	}
}

// folderWaiting は、フォルダーの項目を、まだ保管庫と比べ終えていない理由です。待っても終わらないものは stuck です。
func (e *Engine) folderWaiting(it domain.SyncItem) (why string, stuck bool) {
	f := e.st.Folders[domain.ItemName(it.Name)]
	switch {
	case f == nil:
		return e.waitReason(), false
	case it.State == ssdomain.Invalid || it.ExcludesUnreadable || len(f.Sealed) > 0:
		return "項目か除外の記載を読めないので、比べられません", true
	case f.Choice != nil:
		return "", false
	}
	for _, root := range configTarget(it).locs {
		switch p := f.Places[root]; {
		case p == nil:
			return e.waitReason(), false
		case p.Mode != domain.PlaceUsable || p.Error != "":
			return placeText(p, root), true
		case p.WaitingOn != "":
			return p.WaitingOn + " が最初の分を送り終えるのを待っています", true
		case !p.First:
			return e.waitReason(), false
		}
	}
	return "", false
}

// pendingFolders は、フォルダーの項目の選び待ちと、まだ比べていないものを足します。
func (e *Engine) pendingFolders(rep *PendingReport) {
	for _, it := range slices.Clone(e.folders) {
		name := domain.ItemName(it.Name)
		if it.State == ssdomain.Removed || len(configTarget(it).locs) == 0 {
			continue
		}
		if f := e.st.Folders[name]; f != nil && f.Choice != nil && f.State == domain.AwaitingChoice {
			p, err := e.folderPending(name)
			if err != nil {
				rep.Waiting = append(rep.Waiting, WaitingItem{Name: name, Reason: "保管庫の中身と比べられません：" + err.Error(), Stuck: true})
			} else {
				rep.Items = append(rep.Items, p)
			}
			continue
		}
		if why, stuck := e.folderWaiting(it); why != "" {
			rep.Waiting = append(rep.Waiting, WaitingItem{Name: name, Reason: why, Stuck: stuck})
		}
	}
}
