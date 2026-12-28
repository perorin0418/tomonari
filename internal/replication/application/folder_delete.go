package application

import (
	"cmp"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"
)

// ここは、フォルダーの項目の中のファイルを消す操作です（INV-0152）。中のファイルごとに、ファイルの項目の消す操作（INV-0151）の
// (2)〜(6) を当てはめます。保管庫とのやり取りも、状態のロックを取ったまま行います（選び待ちで選ぶ操作と同じ）。

// 消さないパスの理由（INV-0152。利用者に見せる文）。
const (
	skipExcludedText = "除外に当たるので消しません"
	skipUnsharedText = "まだ共有されていないので消しません（この PC のファイルは残っています）"
	skipNotFoundText = "見つかりません"
)

// DeleteSkip は、フォルダーの項目の消す操作で、消さないパスとその理由です。
type DeleteSkip struct {
	Path   string
	Reason string
}

// DeletableList は、画面が消すファイルを選ぶための、同期している中のファイルのパスの一覧です（INV-0152）。
type DeletableList struct {
	Paths   []string // パスの文字の順
	Offline bool     // つながっていないので、覚えているそろった版から作った
}

// folderDeletePlan は、フォルダーの項目の、消す対象と消さないパスです。
type folderDeletePlan struct {
	targets []string // 消す対象の中のパス（文字の順）
	skips   []DeleteSkip
}

// deleteFolderOf は、名前がフォルダーの項目なら真を返します。パスを / にそろえて確かめ、使い方の誤りなら理由を返します。
func (e *Engine) deleteFolderOf(name domain.ItemName, paths []string) (folder bool, clean []string, why string) {
	found := false
	why = e.lockedDelete(func() string {
		items, err := e.items()
		if err != nil {
			return deleteRefusal(err)
		}
		for _, it := range slices.Concat(items, e.folders) {
			if domain.ItemName(it.Name) == name {
				found, folder = true, it.Kind == ssdomain.FolderItem
			}
		}
		return ""
	})
	if why != "" || !found {
		return false, nil, why // 一覧に無い名前は、ファイルの項目と同じに断る
	}
	if !folder {
		if len(paths) > 0 {
			return false, nil, fmt.Sprintf("使い方の誤りです：%s はファイルの項目なので、中のパスは書けません。", name)
		}
		return false, nil, ""
	}
	for _, p := range paths {
		p = strings.ReplaceAll(p, `\`, "/")
		if !domain.SafeMemberPath(p) || len(p) >= 2 && p[1] == ':' {
			return true, nil, fmt.Sprintf("使い方の誤りです：%q は、フォルダーの中のパスとして使えません（空・絶対パス・空の段・. か .. の段は使えません）。", p)
		}
		clean = append(clean, p)
	}
	return true, clean, ""
}

// openForDelete は、(1) の断る場面と、フォルダーの写しの断る場面を確かめ、保管庫の版を読み終えた写しを返します（ロックの中で呼ぶ）。
func (e *Engine) openForDelete(name domain.ItemName) (*domain.FolderReplica, *folderRun, string) {
	if why := e.notJoined(); why != "" {
		return nil, nil, why
	}
	if err := e.refuse(); err != nil {
		return nil, nil, err.Error()
	}
	f, r, online, err := e.openFolder(name)
	if err != nil {
		return nil, nil, err.Error()
	}
	if !online {
		return nil, nil, offlineDeleteText
	}
	for try := 0; try < 4; try++ { // 除外の記載をそろえると当てはめる指定が変わるので、変わらなくなるまで読み直す（戻す操作と同じ）
		was := e.online
		e.online = true // つながっていることは、いま確かめた
		wrote, err := e.syncExcludesOf(f, r, nil, true)
		e.online = was
		if err != nil {
			return nil, nil, deleteRefusal(err)
		}
		if !wrote {
			break
		}
		if f, r, _, err = e.openFolder(name); err != nil {
			return nil, nil, err.Error()
		}
	}
	switch {
	case f.State == domain.Suspended || r.item.ExcludesUnreadable || len(f.Sealed) > 0:
		return nil, nil, fmt.Sprintf("%s の除外の記載か、この PC の中の同期の覚えを読めずに同期を止めているので、消せません。tomonari status で直し方を確かめてください。", name)
	case !r.exclude.read:
		return nil, nil, fmt.Sprintf("%s は、%sので、いまは消せません。少し待ってから、もう一度試してください。", name, cmp.Or(f.Unread, unreadYet))
	}
	if err := e.fetchAll(f, r); err != nil {
		return nil, nil, deleteRefusal(err)
	}
	return f, r, ""
}

// fetchAll は、パスの分からない中のファイルと、読み直す中のファイルの、保管庫の版を今ここで読みます。
func (e *Engine) fetchAll(f *domain.FolderReplica, r *folderRun) error {
	for _, k := range slices.Sorted(maps.Keys(r.strange)) {
		job := e.learnJob(f, r, k)
		if err := job.commit(f, r, job.run(e.Vault)); err != nil {
			return err
		}
	}
	for _, p := range slices.Sorted(maps.Keys(r.check)) {
		if err := e.fetchNow(f, r, p); err != nil {
			return err
		}
	}
	return nil
}

// planFolderDelete は、パスに当たる、消す対象と消さないパスを決めます。パスが無ければ、フォルダーの中のすべてです。
func (e *Engine) planFolderDelete(f *domain.FolderReplica, r *folderRun, paths []string) folderDeletePlan {
	match := func(path string) bool {
		return len(paths) == 0 || slices.ContainsFunc(paths, func(p string) bool { return path == p || strings.HasPrefix(path, p+"/") })
	}
	hit := map[string]bool{} // どれかに当たったパス
	mark := func(path string) {
		for _, p := range paths {
			if path == p || strings.HasPrefix(path, p+"/") {
				hit[p] = true
			}
		}
	}
	var plan folderDeletePlan
	targets := map[string]bool{}
	for path, m := range f.Members {
		if !match(path) || r.excluded(path, false) {
			continue
		}
		shared := m.Meta != nil && m.Meta.Tag != "" && m.Meta.Now.Exists
		if shared || f.Choice != nil && f.Choice.Differs[path] != "" {
			targets[path] = true
			mark(path)
		}
	}
	plan.targets = slices.Sorted(maps.Keys(targets))
	skips := map[string]string{}
	for _, root := range r.usable(f) {
		tree, err := e.folderFS().Walk(root, nil)
		if err != nil {
			continue
		}
		for _, t := range tree.Entries {
			if t.Type != domain.TreeFile || !match(t.Path) || targets[t.Path] {
				continue
			}
			switch m := f.Members[t.Path]; {
			case r.excluded(t.Path, false):
				skips[t.Path] = skipExcludedText
			case m == nil || m.Meta == nil || m.Meta.Tag == "":
				skips[t.Path] = skipUnsharedText
			default:
				continue
			}
			mark(t.Path)
		}
	}
	for _, p := range paths {
		if !hit[p] {
			skips[p] = skipNotFoundText
		}
	}
	for _, p := range slices.Sorted(maps.Keys(skips)) {
		plan.skips = append(plan.skips, DeleteSkip{Path: p, Reason: skips[p]})
	}
	return plan
}

// deleteToken は、消す対象の中のファイルごとの、保管庫の今の版の識別をまとめた、消す口へ渡す識別です。
func (e *Engine) deleteToken(f *domain.FolderReplica, r *folderRun, targets []string) string {
	var b strings.Builder
	for _, p := range targets {
		tag := noVersion
		if m := f.Members[p]; m.Meta != nil && m.Meta.Tag != "" {
			tag = m.Meta.Tag
		}
		fmt.Fprintf(&b, "%s\x00%s\n", p, tag)
	}
	return base64.RawURLEncoding.EncodeToString([]byte(b.String()))
}

// readToken は、確かめの口が返した識別を、パスごとの版の識別に戻します。読めなければ nil です。
func readToken(token string) map[string]string {
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for line := range strings.Lines(string(b)) {
		if p, tag, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\x00"); ok {
			out[p] = tag
		}
	}
	return out
}

// previewFolder は、フォルダーの項目の確かめの口です。何も変えません（INV-0152）。
func (e *Engine) previewFolder(name domain.ItemName, paths []string) DeletePreview {
	done, err := e.begin()
	if err != nil {
		return preview(DeleteRefused, deleteRefusal(err), "")
	}
	defer done()
	f, r, why := e.openForDelete(name)
	if why != "" {
		return preview(DeleteRefused, why, "")
	}
	plan := e.planFolderDelete(f, r, paths)
	if len(plan.targets) == 0 {
		return preview(DeleteNothing, folderNothingText(name)+skipsText(plan.skips), "")
	}
	return preview(DeleteAll, folderConfirmText(name, len(plan.targets))+skipsText(plan.skips), e.deleteToken(f, r, plan.targets))
}

// memberResult は、中のファイル 1 つを消した結果です。
type memberResult struct {
	kind DeleteKind
	why  string // 消せなかった理由（kind が DeleteRefused のとき）
}

// deleteFolder は、フォルダーの項目の消す口です（INV-0152）。token が空でなければ、確かめたときの対象だけを消します。
func (e *Engine) deleteFolder(name domain.ItemName, token string, paths []string) DeleteAnswer {
	at := e.now()
	done, err := e.begin()
	if err != nil {
		return refusedAnswer(deleteRefusal(err))
	}
	defer done()
	f, r, why := e.openForDelete(name)
	if why != "" {
		return refusedAnswer(why)
	}
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return refusedAnswer(deleteRefusal(err))
	}
	plan := e.planFolderDelete(f, r, paths)
	targets, added, changed := plan.targets, 0, map[string]bool{}
	if token != "" {
		seen := readToken(token)
		targets = slices.DeleteFunc(slices.Clone(targets), func(p string) bool {
			if _, ok := seen[p]; !ok {
				added++ // 確かめた後に増えた：消さない
				return true
			}
			return false
		})
		for _, p := range targets {
			if m := f.Members[p]; m.Meta != nil && m.Meta.Tag != "" && seen[p] != m.Meta.Tag && seen[p] != noVersion {
				changed[p] = true // 確かめた後に、ほかの PC の版が届いた（上書きされた版として残す）
			}
		}
	}
	if len(targets) == 0 {
		return answer(DeleteNothing, folderNothingText(name)+skipsText(plan.skips))
	}
	opAt := domain.OperationTime(at, time.Time{})
	for _, p := range targets { // 比べる時刻は 1 つにする：どの中のファイルの保管庫の版よりも後（INV-0125・REQ-0017-22）
		if m := f.Members[p]; m.Meta != nil && m.Meta.Tag != "" && !m.Meta.Now.At.Before(opAt) {
			opAt = domain.OperationTime(at, m.Meta.Now.At)
		}
	}
	count := map[DeleteKind]int{}
	fails := map[string]int{}
	for _, p := range targets {
		res := e.deleteMemberNow(f, r, p, opAt, changed[p])
		count[res.kind]++
		if res.kind == DeleteRefused {
			fails[res.why]++
		}
	}
	f.Settle(len(r.roots), false)
	e.st.touchFolder(f.Item)
	_ = e.save()
	if count[DeleteAll]+count[DeleteThisPC] > 0 {
		if _, err := e.sendTouch(f.Item, opAt); err != nil {
			e.warn(fmt.Errorf("%s の記載の比べる時刻を送れません（常駐が送り直します）：%w", f.Item, err))
		}
	}
	if count[DeleteLocalNewer] > 0 {
		e.events().OverwriteNoticeRequested(domain.OverwriteNoticeRequested{Item: f.Item, Kind: domain.NoticeDeletionReverted})
	}
	text := folderDeletedText(name, count, fails, added) + skipsText(plan.skips)
	failed := count[DeleteRefused]
	switch {
	case failed > 0 && failed == len(targets):
		return DeleteAnswer{Kind: DeleteRefused, Text: text, Refused: true}
	case count[DeleteAll] > 0:
		return DeleteAnswer{Kind: DeleteAll, Text: text, Partial: failed > 0}
	case count[DeleteThisPC] > 0:
		return DeleteAnswer{Kind: DeleteThisPC, Text: text, Partial: failed > 0}
	case count[DeleteLocalNewer] > 0:
		return DeleteAnswer{Kind: DeleteLocalNewer, Text: text, Partial: failed > 0}
	}
	return answer(DeleteNothing, text)
}

// deleteMemberNow は、中のファイル 1 つに、INV-0151 の (2)〜(6) を当てはめます。changed は、確かめた後にほかの PC の版が
// 届いたことです。
func (e *Engine) deleteMemberNow(f *domain.FolderReplica, r *folderRun, path string, opAt time.Time, changed bool) memberResult {
	start, me := e.Clock.Now(), e.st.Membership.Name
	m := f.Member(path)
	pending := f.Choice != nil && f.Choice.Differs[path] != ""
	var roots []string // (6) で消す置き場所：写せて、最初の突き合わせが済んだところ（選び待ちのファイルは、集めたところも）
	for _, root := range r.usable(f) {
		if f.Places[root].First || pending {
			roots = append(roots, root)
		}
	}
	locals := e.localsAt(f, r, path, m, roots)
	for tries := 0; ; tries++ {
		if e.Clock.Now().Sub(start) > DeleteLimit {
			return memberResult{DeleteRefused, "保管庫の応答がありません"}
		}
		v := metaSide(m)
		live := v.Known && v.Exists
		keep := map[string][]byte{} // 消す前の版として残す、手元の中身
		if pending {
			// (3) 選び待ち：保管庫の今の版と違う手元の中身を、すべて残す。(4) は当てはめない。
			for _, ls := range locals {
				if ls.exists && !(live && ls.hash == v.Hash) {
					b, err := e.contentOf(ls)
					if err != nil {
						return memberResult{DeleteRefused, "この PC のファイルを読めません"}
					}
					keep[ls.hash] = b
				}
			}
		} else {
			if !live {
				return memberResult{kind: DeleteNothing}
			}
			// (4) まだ送っていない書き換え：消す操作より新しいものがあれば、消さずに常駐が届ける。古いものは残す。
			for _, c := range e.candidates(m, locals) {
				if !c.Change || !c.Exists || c.Same(v.Version) {
					continue
				}
				if c.At.After(opAt) {
					return memberResult{kind: DeleteLocalNewer}
				}
				b, ok := e.memberContent(r, path, m, locals, c.Hash)
				if !ok {
					return memberResult{DeleteRefused, "この PC のファイルを読めません"}
				}
				keep[c.Hash] = b
			}
		}
		// (5) 消す前の版を先に置き、続けて条件付きの書き込みで消した印を置く。
		now, exec := e.now(), m.Meta != nil && m.Meta.Exec
		var backups []BackupToSend
		if live {
			b, ok := e.memberContent(r, path, m, locals, v.Hash)
			if !ok {
				if _, read := r.content[path]; read {
					return memberResult{DeleteRefused, "保管庫の中身を読めません"}
				}
				if err := e.fetchNow(f, r, path); err != nil {
					return memberResult{DeleteRefused, deleteFailText(err)}
				}
				continue // 保管庫の版の中身を読んだ：(2) からやり直す
			}
			kind := domain.BeforeDelete
			if changed {
				kind = domain.Overwritten
				if v.Maker != "" && v.Maker != me {
					e.queueNote(m, NoteToSend{To: v.Maker, Kind: domain.NoticeOverwritten, At: now})
				}
			}
			backups = append(backups, BackupToSend{DeletedAt: now, Content: b, Kind: kind, Maker: v.Maker, Exec: exec, By: me, ErasedAt: opAt})
		}
		for _, h := range slices.Sorted(maps.Keys(keep)) {
			if live && h == v.Hash {
				continue
			}
			backups = append(backups, BackupToSend{DeletedAt: now, Content: keep[h], Kind: domain.BeforeDelete, Maker: me, Exec: exec, By: me, ErasedAt: opAt})
		}
		for _, b := range backups {
			w, err := e.backupWrite(m.Name, b)
			if err == nil {
				_, err = e.Vault.Put(w.key, w.data, w.opt)
			}
			if err != nil {
				return memberResult{DeleteRefused, deleteFailText(err)}
			}
		}
		tomb := domain.Version{At: opAt, Maker: me}
		kind := DeleteThisPC
		if live {
			id := newID()
			env := envelope{Kind: domain.FolderMember, Name: f.Item, Path: path, At: atOf(opAt), Maker: me, ID: id, DeletedAt: opAt}
			if v.env.ID != "" {
				env.Prev = append(append([]string{}, v.env.Prev...), v.env.ID)
				env.Prev = env.Prev[max(0, len(env.Prev)-maxPrev):]
			}
			data, err := e.sealJSON(env)
			if err != nil {
				return memberResult{DeleteRefused, deleteFailText(err)}
			}
			tag, err := e.Vault.Put(e.keyOf(f, r, path), data, domain.PutOptions{IfMatch: v.tag, Tags: map[string]string{ExpireTagKey: expireTag(opAt, now)}})
			if isPrecondition(err) {
				if tries >= deleteRetries {
					return memberResult{DeleteRefused, "ほかの PC の書き込みとぶつかり続けました"}
				}
				if err := e.fetchNow(f, r, path); err != nil {
					return memberResult{DeleteRefused, deleteFailText(err)}
				}
				continue // ほかの PC の版が届いた：読み直して、(2) からやり直す
			}
			if err != nil {
				return memberResult{DeleteRefused, deleteFailText(err)}
			}
			r.tags[e.keyOf(f, r, path)] = tag
			m.Meta = &domain.VaultMeta{Tag: tag, Now: tomb, ID: id, Prev: env.Prev}
			m.VaultVersion, kind = tag, DeleteAll
		} else if v.Known {
			tomb = v.Version
		}
		e.removeMember(f, r, path, m, locals, tomb, live || v.Known, keep, v)
		if pending {
			delete(f.Choice.Differs, path)
			if len(f.Choice.Differs) == 0 {
				f.Choice = nil // 集めたものが無くなった：選び待ちを終える（delete_members）
			}
		}
		return memberResult{kind: kind}
	}
}

// removeMember は、(6) です。置き場所のそろった版を「無い」にして状態のファイルに書いてから、置き場所のファイルを消します。
// 消す直前の中身が、残した中身・保管庫の今の版・操作の前のそろった版のどれとも違えば、消さずにふつうの変更として扱います。
func (e *Engine) removeMember(f *domain.FolderReplica, r *folderRun, path string, m *domain.ReplicaFile, locals []localState, tomb domain.Version, vaultSet bool, keep map[string][]byte, v vaultSide) {
	allowed := map[string]bool{}
	for h := range keep {
		allowed[h] = true
	}
	if v.Known && v.Exists {
		allowed[v.Hash] = true
	}
	m.Unsent, m.Chosen, m.Back, m.From, m.Unseen = nil, false, false, "", false
	var ready []localState
	for _, ls := range locals {
		if !e.mountOK(f, r, ls.loc) {
			continue // 写せない置き場所は、ファイルもそろった版も変えずに残す
		}
		p := m.Place(ls.loc)
		if p.Base != nil && p.Base.Exists {
			allowed[p.Base.Hash] = true
		}
		p.Base, p.Stale, p.Late, p.Compared = copyOf(tomb), nil, false, true
		p.Vault = nil
		if vaultSet {
			p.Vault = copyOf(tomb)
		}
		ready = append(ready, ls)
	}
	m.KeepContents()
	e.st.touchFolder(f.Item)
	if err := e.save(); err != nil {
		e.warn(fmt.Errorf("状態を書けないので、%s の置き場所のファイルは常駐が消します：%w", m.Name, err))
		return
	}
	fs := e.folderFS()
	for _, ls := range ready {
		if !ls.exists || !allowed[ls.hash] || !e.mountOK(f, r, ls.loc) {
			continue
		}
		if err := fs.RemoveIn(ls.loc, path); err != nil {
			e.warn(err)
			e.markUncopyable(f.Item, ls.loc, unwritable)
			continue
		}
		if tv := r.trees[ls.loc]; tv != nil {
			delete(tv.files, path)
			delete(tv.exec, path)
		}
		delete(r.obs[ls.loc], path)
		for i := strings.LastIndexByte(path, '/'); i > 0; i = strings.LastIndexByte(path[:i], '/') {
			if err := fs.RemoveEmptyDir(ls.loc, path[:i]); err != nil {
				break
			}
		}
	}
}

// ListDeletable は、画面が消すファイルを選ぶための、同期している中のファイル（保管庫の今の版が中身の版で、除外に当たらない
// もの）のパスの一覧を返します。つながっていなければ、覚えているそろった版から作り、そのことを添えます。何も変えません。
func (e *Engine) ListDeletable(name domain.ItemName) (DeletableList, error) {
	var out DeletableList
	done, err := e.begin()
	if err != nil {
		return out, err
	}
	defer done()
	f, r, online, err := e.openFolder(name)
	if err != nil {
		return out, err
	}
	if online {
		if err := e.fetchAll(f, r); errors.Is(err, domain.ErrOffline) {
			online = false
		} else if err != nil {
			return out, err
		}
	}
	out.Offline = !online
	for path, m := range f.Members {
		if r.excluded(path, false) {
			continue
		}
		if online && m.Meta != nil && m.Meta.Tag != "" && m.Meta.Now.Exists ||
			!online && slices.ContainsFunc(slices.Collect(maps.Values(m.Places)), func(p *domain.Place) bool { return p.Base != nil && p.Base.Exists }) {
			out.Paths = append(out.Paths, path)
		}
	}
	slices.Sort(out.Paths)
	return out, nil
}

// deleteFailText は、中のファイルを消せなかった理由の短い文です。
func deleteFailText(err error) string {
	switch {
	case errors.Is(err, domain.ErrOffline), errors.Is(err, domain.ErrNoAnswer):
		return "保管庫の応答がありません"
	case errors.Is(err, domain.ErrAuth):
		return "AWS の認証に失敗しました"
	}
	return err.Error()
}
