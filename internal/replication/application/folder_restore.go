package application

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// ここは、フォルダーの項目の、残した版を見ることと戻すことです（POL-0157-RESTORE-TOGETHER）。

// restoreWindow は、一緒に消したとみなす、消した時刻の差です（ちょうどを含む）。
const restoreWindow = time.Minute

// memberBackup は、中のファイルの、残した版 1 つです。
type memberBackup struct {
	storedBackup
	path     string
	exec     bool
	by       string // 消した PC
	erasedAt time.Time
}

// 戻せない理由です。
var (
	ErrChooseMember   = errors.New("フォルダーの項目では、戻す版を選んでください")
	ErrTogetherErased = errors.New("まとめて戻せるのは、消す前の版だけです。上書きされた版は、1 つずつ戻してください")
	ErrRestoreExclude = errors.New("除外に当たるので戻せません。戻すには、先に除外を外してください")
)

// RestorePlan は、まとめて戻す前に見せる数です。
type RestorePlan struct {
	Files    int      // 戻すファイルの数
	Names    []string // 戻すファイルの、はじめの数個
	Excluded int      // 除外に当たるので戻さない数
	Resume   bool     // 前に途中で止まった操作の続き
}

// planNames は、続ける前に見せる文に名前を出すファイルの数です。
const planNames = 5

// Text は、まとめて戻す前に見せる文です。端末と画面で同じ文を使います。
func (p RestorePlan) Text() string {
	s := fmt.Sprintf("一緒に消した %d 個のファイルを、消す前の中身に戻します。いまの中身があるものは置き換え、置き換えた中身も 30 日間戻せます。", p.Files)
	if p.Resume {
		s = fmt.Sprintf("途中で止まった操作の続きです。残りの %d 個のファイルを戻します。", p.Files)
	}
	if p.Excluded > 0 {
		s += fmt.Sprintf("除外に当たるので戻さないものが %d 個あります。", p.Excluded)
	}
	return s + namesText(p.Names, p.Files)
}

// ErrRestoreStopped は、まとめて戻す途中で止まったことを表します。戻せたものはそのままです。
type ErrRestoreStopped struct {
	Done, Left int
	Cause      error
}

func (e ErrRestoreStopped) Error() string {
	return fmt.Sprintf("%d 個を戻したところで止まりました（%v）。残りは %d 個です。同じ操作をもう一度すると、続きから戻します", e.Done, e.Cause, e.Left)
}

func (e ErrRestoreStopped) Unwrap() error { return e.Cause }

// memberBackups は、中のファイルの残した版を、新しい順に返します。path を指定したら、そのパスの版だけです。
func (e *Engine) memberBackups(f *domain.FolderReplica, only string) ([]memberBackup, error) {
	prefix := e.folderPrefix(prefixMemberBackup, f.Item)
	if only != "" {
		prefix = e.backupPrefix(domain.MemberName(f.Item, only))
	}
	keys, err := e.Vault.List(prefix)
	if err != nil {
		return nil, err
	}
	var all []memberBackup
	for _, k := range keys {
		b, ok, err := e.readMemberBackup(f, k)
		if err != nil {
			return nil, err
		}
		if ok {
			all = append(all, b)
		}
	}
	slices.SortFunc(all, func(a, b memberBackup) int {
		return cmp.Or(b.DeletedAt.Compare(a.DeletedAt), cmp.Compare(a.path, b.path), cmp.Compare(a.Key, b.Key))
	})
	var out []memberBackup
	at := map[string]int{}
	for _, b := range all { // 2 台の PC が残した同じ版は、1 つにまとめる
		id := fmt.Sprint(b.path, "\x00", b.Kind, hashOf(b.Content), b.by, b.erasedAt.UnixNano())
		if i, ok := at[id]; ok {
			out[i].keys = append(out[i].keys, b.Key)
			continue
		}
		at[id] = len(out)
		out = append(out, b)
	}
	return out, nil
}

// readMemberBackup は、残した版を 1 つ読みます。読めない・もう無いものは ok が偽です。
func (e *Engine) readMemberBackup(f *domain.FolderReplica, key string) (b memberBackup, ok bool, err error) {
	obj, err := e.Vault.Get(key)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return b, false, err // 読めていないだけなので、「戻せる版が無い」とは言わない
	}
	var rec backupRecord
	if err != nil || e.openJSON(obj.Data, &rec) != nil || !domain.SafeMemberPath(rec.Path) ||
		!strings.HasPrefix(key, e.backupPrefix(domain.MemberName(f.Item, rec.Path))) {
		return b, false, nil
	}
	rec.Why = cmp.Or(rec.Why, domain.BeforeDelete)
	if rec.ErasedAt.IsZero() {
		rec.ErasedAt = rec.DeletedAt
	}
	return memberBackup{storedBackup: storedBackup{keys: []string{key}, DeletedBackup: domain.DeletedBackup{
		Item: domain.MemberName(f.Item, rec.Path), Kind: rec.Why, DeletedAt: rec.DeletedAt, Maker: rec.Maker, Content: rec.Content, State: domain.Kept, Key: key}},
		path: rec.Path, exec: rec.Exec, by: rec.By, erasedAt: rec.ErasedAt}, true, nil
}

// folderNamed は、フォルダーの項目の写しです。違えば nil です。
func (e *Engine) folderNamed(name domain.ItemName) *domain.FolderReplica {
	if f := e.st.Folders[name]; f != nil && !f.Removed {
		return f
	}
	return nil
}

// VersionsIn は、フォルダーの項目の、30 日以内に戻せる版を新しい順に返します（REQ-0016-01）。path が空なら、すべてのファイルの版です。
func (e *Engine) VersionsIn(name domain.ItemName, path string) ([]BackupView, error) {
	done, err := e.begin()
	if err != nil {
		return nil, err
	}
	defer done()
	if e.st.Membership.State != domain.Joined {
		return nil, ErrNotJoined
	}
	if e.Cipher == nil {
		return nil, domain.ErrNotVerified
	}
	f := e.folderNamed(name)
	if f == nil {
		return nil, fmt.Errorf("%s は、フォルダーの項目ではありません", name)
	}
	bs, err := e.memberBackups(f, path)
	if err != nil {
		return nil, err
	}
	var out []BackupView
	for _, b := range bs {
		if !b.Restorable(e.now()) {
			continue
		}
		v := viewsOf([]storedBackup{b.storedBackup})[0]
		v.Path = b.path
		if b.Kind == domain.BeforeDelete {
			v.By = b.by
		}
		out = append(out, v)
	}
	return out, nil
}

// readyToRestore は、戻してよい様子かを確かめます（REQ-0016-05）。除外は、ここで保管庫と比べ直します。
func (e *Engine) readyToRestore(name domain.ItemName) (*domain.FolderReplica, *folderRun, error) {
	if e.st.Membership.State != domain.Joined {
		return nil, nil, ErrNotJoined
	}
	if err := e.refuse(); err != nil {
		return nil, nil, err
	}
	if e.Cipher == nil {
		return nil, nil, domain.ErrNotVerified
	}
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return nil, nil, err
	}
	f, r, online, err := e.openFolder(name)
	if err != nil {
		return nil, nil, err
	}
	switch f.State {
	case domain.AwaitingChoice:
		return nil, nil, fmt.Errorf("%s は%w", name, ErrPending)
	case domain.Untracked:
		return nil, nil, fmt.Errorf("%s は、この PC に置き場所がないので戻せません。先に tomonari item set-location で指定してください", name)
	}
	if !online {
		return nil, nil, domain.ErrOffline
	}
	for try := 0; online && try < 4; try++ { // 除外の記載をそろえると当てはめる指定が変わるので、変わらなくなるまで読み直す
		was := e.online
		e.online = true // つながっていることは、いま確かめた
		wrote, err := e.syncExcludesOf(f, r, nil, true)
		e.online = was
		if err != nil {
			return nil, nil, err
		}
		if !wrote {
			break
		}
		if f, r, online, err = e.openFolder(name); err != nil {
			return nil, nil, err
		}
	}
	switch {
	case f.State == domain.Suspended || r.item.ExcludesUnreadable || len(f.Sealed) > 0:
		return nil, nil, fmt.Errorf("%s は、除外の指定を読めないので同期を止めています。tomonari status で直し方を確かめてください", name)
	case !online || !r.exclude.read:
		return nil, nil, fmt.Errorf("%s は、%sので、いまは戻せません。少し待ってから、もう一度行ってください", name, cmp.Or(f.Unread, unreadYet))
	}
	if len(r.active(f)) == 0 {
		why := "この PC の置き場所を、まだ保管庫と比べ終えていません。少し待ってから、もう一度行ってください"
		for _, root := range r.roots {
			if p := f.Places[root]; p != nil {
				if p.WaitingOn != "" {
					why = fmt.Sprintf("%s が最初の分を送り終えるのを待っています。送り終えるのを待つか、待たずに始めて（tomonari start-now %s %s）から、もう一度行ってください", p.WaitingOn, name, root)
				}
				why = cmp.Or(placeText(p, root), why)
			}
		}
		return nil, nil, fmt.Errorf("%s は、いま写せる置き場所がこの PC に無いので、戻せません。%s", name, why)
	}
	r.verified = true
	return f, r, nil
}

// pickMember は、選んだ版を返します。
func (e *Engine) pickMember(name domain.ItemName, bs []memberBackup, version string) (memberBackup, error) {
	for _, b := range bs {
		if !strings.HasPrefix(b.id(), version) {
			continue
		}
		if !b.Restorable(e.now()) {
			return b, fmt.Errorf("%s：%w", name, ErrExpired)
		}
		return b, nil
	}
	return memberBackup{}, fmt.Errorf("%s：%w（%s という版はありません。30 日を過ぎると消えます。tomonari versions %s で確かめてください）", name, ErrNoBackup, version, name)
}

// together は、選んだ版と一緒に消した版を、パスごとに 1 つずつ集めます。
func (e *Engine) together(pick memberBackup, bs []memberBackup) []memberBackup {
	by := map[string]memberBackup{pick.path: pick}
	for _, b := range bs { // 新しい順なので、先に見つけたものを使う
		if _, have := by[b.path]; have || b.Kind != domain.BeforeDelete || b.by != pick.by || !b.Restorable(e.now()) ||
			b.erasedAt.Sub(pick.erasedAt).Abs() > restoreWindow {
			continue
		}
		by[b.path] = b
	}
	var out []memberBackup
	for _, p := range slices.Sorted(maps.Keys(by)) {
		out = append(out, by[p])
	}
	return out
}

// planRestore は、戻す版を決めます。前に途中で止まった同じ操作があれば、その残りです（REQ-0016-06）。
func (e *Engine) planRestore(f *domain.FolderReplica, r *folderRun, version string) (todo []memberBackup, id string, p RestorePlan, err error) {
	if run := f.Restore; run != nil && strings.HasPrefix(run.Pick, version) {
		p.Resume, id = true, run.Pick
		for _, k := range run.Rest {
			b, ok, err := e.readMemberBackup(f, k)
			if err != nil {
				return nil, "", p, err
			}
			if ok && b.Restorable(e.now()) {
				todo = append(todo, b)
			}
		}
	}
	if len(todo) == 0 {
		p.Resume = false
		bs, err := e.memberBackups(f, "")
		if err != nil {
			return nil, "", p, err
		}
		pick, err := e.pickMember(f.Item, bs, version)
		if err != nil {
			return nil, "", p, err
		}
		if pick.Kind != domain.BeforeDelete {
			return nil, "", p, ErrTogetherErased
		}
		todo, id = e.together(pick, bs), pick.id()
	}
	n := len(todo)
	todo = slices.DeleteFunc(todo, func(b memberBackup) bool { return r.excluded(b.path, false) })
	p.Files, p.Excluded = len(todo), n-len(todo)
	for _, b := range todo[:min(len(todo), planNames)] {
		p.Names = append(p.Names, string(b.path))
	}
	return todo, id, p, nil
}

// PlanRestore は、まとめて戻すファイルの数を答えます。何も戻しません（REQ-0016-03）。
func (e *Engine) PlanRestore(name domain.ItemName, version string) (RestorePlan, error) {
	done, err := e.begin()
	if err != nil {
		return RestorePlan{}, err
	}
	defer done()
	if version == "" {
		return RestorePlan{}, ErrChooseMember
	}
	f, r, err := e.readyToRestore(name)
	if err != nil {
		return RestorePlan{}, err
	}
	_, _, p, err := e.planRestore(f, r, version)
	return p, err
}

// RestoreTogether は、選んだ消す前の版と、一緒に消した版を、まとめて戻します。戻した数を返します。
// 1 つ戻すたびにロックを放し、ほかの項目の見回りを待たせません（POL-0155）。
func (e *Engine) RestoreTogether(name domain.ItemName, version string) (n int, err error) {
	if version == "" {
		return 0, ErrChooseMember
	}
	id := ""
	for {
		left, err := e.restoreNext(name, version, &id)
		if err != nil {
			if id == "" {
				return n, err // 決める前に断った
			}
			return n, ErrRestoreStopped{Done: n, Left: left, Cause: err}
		}
		if left < 0 {
			return n, nil
		}
		n++
		if left == 0 {
			return n, nil
		}
	}
}

// restoreNext は、まだ戻していない版を 1 つ戻し、残りの数を返します。戻すものが無ければ -1 です。
func (e *Engine) restoreNext(name domain.ItemName, version string, id *string) (left int, err error) {
	done, err := e.begin()
	if err != nil {
		return e.leftToRestore(name), err
	}
	defer done()
	f, r, err := e.readyToRestore(name)
	if err != nil {
		return e.leftToRestore(name), err
	}
	if *id == "" { // 初めに、戻す版をすべて決めて覚える
		todo, pick, _, err := e.planRestore(f, r, version)
		if err != nil {
			return 0, err
		}
		f.Restore = &domain.RestoreRun{Pick: pick, At: e.now()}
		for _, b := range todo {
			f.Restore.Rest = append(f.Restore.Rest, b.Key)
		}
		*id = pick
		e.st.touchFolder(name)
	}
	run := f.Restore
	if run == nil || run.Pick != *id {
		return -1, nil
	}
	restored := false
	for len(run.Rest) > 0 && !restored {
		b, ok, err := e.readMemberBackup(f, run.Rest[0])
		if err != nil {
			return len(run.Rest), err
		}
		if ok && !r.excluded(b.path, false) {
			if err := e.restoreMember(f, r, b, run.At); err != nil {
				return len(run.Rest), err
			}
			restored = true
		}
		run.Rest = run.Rest[1:]
		e.st.touchFolder(name)
	}
	if left = len(run.Rest); left == 0 {
		f.Restore = nil
	}
	if !restored {
		return -1, nil // 残りは、もう無い版か、除外に当たる版だけだった
	}
	return left, nil
}

func (e *Engine) leftToRestore(name domain.ItemName) int {
	if f := e.st.Folders[name]; f != nil && f.Restore != nil {
		return len(f.Restore.Rest)
	}
	return 0
}

// RestoreMember は、中のファイルの版を 1 つ選んで戻します（REQ-0016-02）。
func (e *Engine) RestoreMember(name domain.ItemName, version string) error {
	done, err := e.begin()
	if err != nil {
		return err
	}
	defer done()
	f, r, err := e.readyToRestore(name)
	if err != nil {
		return err
	}
	bs, err := e.memberBackups(f, "")
	if err != nil {
		return err
	}
	b, err := e.pickMember(name, bs, version)
	if err != nil {
		return err
	}
	if r.excluded(b.path, false) {
		return fmt.Errorf("%s：%w", b.path, ErrRestoreExclude)
	}
	return e.restoreMember(f, r, b, e.now())
}

// restoreMember は、版を、戻した時刻の新しい変更として、置き場所と保管庫に届け、届いたら版を消します。
func (e *Engine) restoreMember(f *domain.FolderReplica, r *folderRun, b memberBackup, now time.Time) error {
	path := b.path
	m, key := f.Member(path), e.keyOf(f, r, path)
	if m.Meta == nil {
		m.Meta = &domain.VaultMeta{Shared: r.shared[key]}
		r.check[path] = r.check[path] || r.tags[key] != ""
	}
	if r.check[path] {
		if err := e.fetchNow(f, r, path); err != nil {
			return err
		}
	}
	if r.bad[key] != "" {
		return fmt.Errorf("%s の、いまの共有の中身を読めないので、戻していません：%s", path, r.bad[key])
	}
	v, locals := metaSide(m), e.localsAt(f, r, path, m, r.active(f))
	win := domain.Version{Exists: true, Hash: hashOf(b.Content), At: domain.OperationTime(now, v.At), Maker: e.st.Membership.Name}
	kept := map[string]bool{win.Hash: true, v.Hash: v.Known && v.Exists}
	for _, ls := range locals { // まだ送っていない手元の変更も、上書きされた版として残す
		if !ls.exists || ls.ghost || kept[ls.hash] {
			continue
		}
		content, err := e.contentOf(ls)
		if err != nil {
			return fmt.Errorf("%w（%s）", domain.ErrLocalWrite, ls.loc)
		}
		kept[ls.hash] = true
		e.queueBackup(m, BackupToSend{DeletedAt: e.now(), Content: content, Kind: domain.Overwritten, Maker: e.st.Membership.Name, Exec: r.trees[ls.loc].exec[path]})
	}
	m.Unsent, m.Chosen, m.Unseen, m.Back, m.From = &win, false, false, true, ""
	m.Exec = &domain.ExecMark{On: b.exec, At: win.At}
	r.content[path] = b.Content
	e.st.touchFolder(f.Item)
	e.writeMember(f, r, path, m, locals, win, b.Content, nil)
	for _, ls := range locals {
		if m.Place(ls.loc).Stale != nil {
			return fmt.Errorf("%w（%s）", domain.ErrLocalWrite, ls.loc)
		}
	}
	for try := 0; m.Unsent != nil; try++ {
		job, err := e.stepMember(f, r, path)
		if err != nil {
			return err
		}
		if job == nil || try > 20 {
			return fmt.Errorf("%s を保管庫へ送れませんでした。この PC では戻っているので、常駐が送り直します", path)
		}
		if err := job.commit(f, r, job.run(e.Vault)); err != nil {
			return err
		}
	}
	for _, k := range b.keys { // 選ばなかったほかの版は、それぞれの期限まで残す（INV-0108）
		if err := e.Vault.Delete(k); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}
	return nil
}

// compareMember は、中のファイルの版の中身と、いまの共有の中身を返します。
func (e *Engine) compareMember(name domain.ItemName, id string) (old, now PendingSide, err error) {
	f, _, online, err := e.openFolder(name)
	if err != nil {
		return old, now, err
	}
	if !online {
		return old, now, domain.ErrOffline
	}
	bs, err := e.memberBackups(f, "")
	if err != nil {
		return old, now, err
	}
	b, err := e.pickMember(name, bs, id)
	if err != nil {
		return old, now, err
	}
	v, err := e.getVault(domain.FolderMember, domain.MemberName(name, b.path))
	return PendingSide{Exists: true, Content: b.Content, Maker: b.Maker}, e.sharedSide(v), err
}
