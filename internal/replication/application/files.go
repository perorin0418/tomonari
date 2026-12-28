package application

import (
	"bytes"
	"errors"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// StatLimit は、置き場所の見え方を待つ長さです。返らなければ「読めない」とします（INV-0150）。
const StatLimit = 5 * time.Second

// RestoreAfter は、置き場所でファイルが無いと見えてから、写し直すまでに待つ長さです（INV-0150）。
const RestoreAfter = 2 * time.Second

// UncopyableShownAfter は、同期できない置き場所を、状態に出すまでの長さです（POL-0161。これより長く続いたら出す）。
const UncopyableShownAfter = time.Minute

// uncopyable は、写せない置き場所の理由です（INV-0150 の (c)）。空なら写せます。
type uncopyable string

const (
	unreadable uncopyable = "unreadable"
	mountGone  uncopyable = "mount-gone"
	unwritable uncopyable = "unwritable"
)

// localState は、置き場所 1 つの今の中身です。
type localState struct {
	loc     string
	path    string // 中のファイルなら、置き場所のフォルダーからのパス
	exists  bool
	hash    string
	content []byte
	size    int64
	mod     time.Time
	settled bool       // 書き終えている（無いものも含む。INV-0104）
	first   bool       // 動き出してから初めて見たので、書き終えているか分からない
	blocked uncopyable // 写せない（読めない・マウントが外れている）
	why     error      // 写せない理由の誤り
	mount   *domain.MountRecord
}

func (l localState) version() domain.Version { return domain.Version{Exists: l.exists, Hash: l.hash} }

// localReadError は、この PC のファイルを 1 つ読めないことを表します。そのファイルだけを飛ばし、ほかは写し続けます（E2E-0012）。
type localReadError struct{ error }

func (l localReadError) Unwrap() error { return l.error }

func isLocalRead(err error) bool {
	var l localReadError
	return errors.As(err, &l)
}

// errStatHang は、置き場所の見え方が StatLimit のあいだ返らなかったことを表します。
var errStatHang = errors.New("ファイルの様子を問い合わせても応答がありません（止まったネットワークのマウントかもしれません）")

// errMountGone は、置き場所を含むマウントが、覚えたものと違うことを表します。
var errMountGone = errors.New("置き場所のマウントが外れています")

// observe は、置き場所を見ます。1 つでも写せなければ、読めない誤りを返します（項目の記載と、利用者の操作で使う）。
func (e *Engine) observe(locs []string) ([]localState, error) {
	out := e.observePlaces("", locs, false)
	for _, ls := range out {
		if ls.blocked != "" {
			return nil, localReadError{ls.why}
		}
	}
	return out, nil
}

// observePlaces は、置き場所を見ます。更新から 1 秒たっていて、前に見た大きさと更新時刻が同じなら、書き終えたとみなします
// （INV-0104）。写せない置き場所は blocked を付けて返します（INV-0150）。mounts なら、マウントを確かめて、
// 覚えが空ならファイルがあると見えたときに覚えます（item はその置き場所を指定している項目）。
func (e *Engine) observePlaces(item domain.ItemName, locs []string, mounts bool) []localState {
	now := e.Clock.Now()
	var out []localState
	for _, loc := range locs {
		fi, m, err := e.inspect(loc)
		ls := localState{loc: loc, exists: fi.Exists, size: fi.Size, mod: fi.ModTime, settled: true, mount: m}
		if err != nil {
			ls.blocked, ls.why = unreadable, err
			out = append(out, ls)
			continue
		}
		if mounts && m != nil {
			if memo, ok := e.st.Mounts[loc]; ok && memo.MountRecord != *m {
				ls.blocked, ls.why = mountGone, errMountGone
				out = append(out, ls)
				continue
			}
		}
		e.notePresence(loc, fi.Exists)
		if !fi.Exists {
			delete(e.st.Observed, loc)
			out = append(out, ls)
			continue
		}
		if mounts {
			e.learnMount(item, ls)
		}
		prev := e.st.Observed[loc]
		same := prev.Exists && prev.Size == fi.Size && prev.ModTime.Equal(fi.ModTime)
		if same && prev.Hash != "" {
			ls.hash = prev.Hash
		} else {
			if ls.content, err = e.FS.Read(loc); err != nil {
				ls.blocked, ls.why = unreadable, err
				out = append(out, ls)
				continue
			}
			ls.hash = hashOf(ls.content)
			age := now.Sub(fi.ModTime)
			ls.settled = same && (age >= StableAfter || age < 0) // 更新時刻が未来のファイルは、変わらないことだけを見る
			obs := Observation{Exists: true, Size: fi.Size, ModTime: fi.ModTime}
			if ls.settled {
				obs.Hash = ls.hash
			}
			e.st.Observed[loc] = obs
		}
		out = append(out, ls)
	}
	return out
}

// statCall は、置き場所の見え方の、別に動かした問い合わせです。
type statCall struct {
	done  chan struct{}
	fi    domain.LocalFile
	mount *domain.MountRecord
	err   error
}

// inspect は、置き場所の見え方とマウントを、別に動かして StatLimit まで待ちます。前の問い合わせがまだ返っていなければ、
// 新しく問い合わせずに「読めない」とします（止まったファイルシステムで、問い合わせが溜まらないようにする）。
func (e *Engine) inspect(loc string) (domain.LocalFile, *domain.MountRecord, error) {
	if c := e.stats[loc]; c != nil {
		select {
		case <-c.done:
			delete(e.stats, loc)
		default:
			return domain.LocalFile{}, nil, errStatHang
		}
	}
	c := &statCall{done: make(chan struct{})}
	fs := e.FS
	go func() {
		defer close(c.done)
		if c.fi, c.err = fs.Stat(loc); c.err != nil {
			return
		}
		if mt, ok := fs.(domain.MountTable); ok {
			m, known, err := mt.MountOf(loc)
			if err != nil {
				c.err = err
			} else if known {
				c.mount = &m
			}
		}
	}()
	wait := e.StatTimeout
	if wait <= 0 {
		wait = StatLimit
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-c.done:
		return c.fi, c.mount, c.err
	case <-timer.C:
		if e.stats == nil {
			e.stats = map[string]*statCall{}
		}
		e.stats[loc] = c
		return domain.LocalFile{}, nil, errStatHang
	}
}

// mono は、PC の時計を合わせ直しても進み方の変わらない時計の、今の時刻です（POL-0161）。
func (e *Engine) mono() time.Time {
	if e.Mono != nil {
		return e.Mono.Now()
	}
	return e.Clock.Now()
}

// notePresence は、置き場所でファイルが無いと最初に見えた時刻を覚えます（見えたら捨てる。INV-0150 の 2 秒）。
func (e *Engine) notePresence(loc string, exists bool) {
	if exists {
		delete(e.absent, loc)
		return
	}
	if e.absent == nil {
		e.absent = map[string]time.Time{}
	}
	if _, ok := e.absent[loc]; !ok {
		e.absent[loc] = e.mono()
	}
}

// restoreDue は、無いと見えてから RestoreAfter 以上たったかを返します。
func (e *Engine) restoreDue(loc string) bool {
	since, ok := e.absent[loc]
	return ok && e.mono().Sub(since) >= RestoreAfter
}

// learnMount は、覚えが空の置き場所のマウントを覚えます（INV-0150）。覚えがあれば覚え直しません。
func (e *Engine) learnMount(item domain.ItemName, ls localState) {
	if ls.mount == nil || item == "" {
		return
	}
	if _, ok := e.st.Mounts[ls.loc]; ok {
		return
	}
	if e.st.Mounts == nil {
		e.st.Mounts = map[string]MountMemo{}
	}
	e.st.Mounts[ls.loc] = MountMemo{MountRecord: *ls.mount, Item: item}
}

// mountNow は、置き場所の今のマウントが、覚えと違わないかを確かめ直します（フォルダーを作る前。INV-0150）。
func (e *Engine) mountNow(loc string) (*domain.MountRecord, uncopyable, error) {
	_, m, err := e.inspect(loc)
	if err != nil {
		return nil, unreadable, err
	}
	if memo, ok := e.st.Mounts[loc]; ok && m != nil && memo.MountRecord != *m {
		return m, mountGone, errMountGone
	}
	return m, "", nil
}

// uncopyState は、写せない置き場所の、理由と、写せないと最初に見えた時刻（単調な時計）です。
type uncopyState struct {
	item   domain.ItemName
	reason uncopyable
	since  time.Time
}

// markUncopyable は、写せない置き場所を覚えます。続いている間は、最初に見えた時刻を変えません（POL-0161）。
func (e *Engine) markUncopyable(item domain.ItemName, loc string, why uncopyable) {
	if e.uncopy == nil {
		e.uncopy = map[string]*uncopyState{}
	}
	if u := e.uncopy[loc]; u != nil {
		u.item, u.reason = item, why
		return
	}
	e.uncopy[loc] = &uncopyState{item: item, reason: why, since: e.mono()}
}

// clearUncopyable は、写せるようになった置き場所を忘れます。keepUnwritable なら、書けないことだけは書けるまで残します。
func (e *Engine) clearUncopyable(loc string, keepUnwritable bool) {
	if u := e.uncopy[loc]; u != nil && !(keepUnwritable && u.reason == unwritable) {
		delete(e.uncopy, loc)
	}
}

// uncopyableRows は、1 分より長く写せない置き場所の、利用者に見せる行です（POL-0161）。
func (e *Engine) uncopyableRows() []domain.UncopyablePlace {
	now := e.mono()
	var out []domain.UncopyablePlace
	for loc, u := range e.uncopy {
		if now.Sub(u.since) > UncopyableShownAfter {
			f := e.st.Folders[u.item]
			out = append(out, uncopyableText(u.item, loc, u.reason, f != nil && f.Places[loc] != nil))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Item != out[j].Item {
			return out[i].Item < out[j].Item
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// pruneUncopyable は、一覧から外れた項目・指定を外した置き場所の、写せないことの覚えを捨てます（POL-0161）。
func (e *Engine) pruneUncopyable(items []domain.SyncItem) {
	keep := map[string]bool{}
	for _, it := range items {
		if string(it.State) == "removed" {
			continue
		}
		for _, l := range it.Locations {
			keep[string(l)] = true
		}
	}
	for loc := range e.uncopy {
		if !keep[loc] {
			delete(e.uncopy, loc)
		}
	}
	for loc := range e.absent {
		if !keep[loc] && !keep[e.absentRoot(loc)] {
			delete(e.absent, loc)
		}
	}
}

// absentRoot は、無いと見えた時刻の覚えが中のファイルのものなら、その置き場所のフォルダーを返します。
func (e *Engine) absentRoot(loc string) string {
	for _, f := range e.st.Folders {
		for root := range f.Places {
			if strings.HasPrefix(loc, root+"/") {
				return root
			}
		}
	}
	return ""
}

// contentOf は、手元の中身を返します。
func (e *Engine) contentOf(ls localState) ([]byte, error) {
	if !ls.exists || ls.content != nil || ls.hash == hashOf(nil) {
		return ls.content, nil
	}
	var b []byte
	var err error
	if ls.path == "" {
		b, err = e.FS.Read(ls.loc)
	} else {
		b, err = e.folderFS().ReadIn(ls.loc, ls.path)
	}
	if err != nil {
		return nil, localReadError{err}
	}
	if hashOf(b) != ls.hash {
		return nil, localReadError{errors.New(ls.loc + " が、見ている間に変わりました")}
	}
	return b, nil
}

// seenSaveInterval は、除外の記載があると確かめた時刻を、PC の中の状態に書き出す間隔です（INV-0126）。
const seenSaveInterval = 10 * time.Second

// sawFile は、除外の記載のファイルが、あると確かめた時刻を覚えます。設定ファイルの項目とフォルダーの中のファイルでは
// 使いません（無いことを消したとみなさないので、最後にあると確かめた時刻を覚えない。INV-0126・INV-0150・POL-0147）。
func (e *Engine) sawFile(loc string) {
	if e.seen == nil {
		e.seen = map[string]time.Time{}
	}
	e.seen[loc] = e.now()
}

// lastSeen は、置き場所にファイルがあると最後に確かめた時刻です（INV-0126）。
func (e *Engine) lastSeen(loc string) time.Time {
	t := e.st.Seen[loc]
	if m := e.seen[loc]; m.After(t) {
		return m
	}
	return t
}

// look は、入れ替え待ちの停止の間に、フォルダーの項目の置き場所を並べるだけを行います（POL-0141）。写し直しも書くこともしません。
func (e *Engine) look() error {
	for _, it := range e.folders {
		if f, r, ok := e.tendFolder(it); ok {
			e.scanFolder(f, r)
		}
	}
	return nil
}

// saveSeen は、確かめた時刻を、10 秒に 1 回まで、PC の中の状態に移します。
func (e *Engine) saveSeen() {
	now := e.Clock.Now()
	if since := now.Sub(e.lastSeenSave); since >= 0 && since < seenSaveInterval {
		return
	}
	e.lastSeenSave = now
	for l, t := range e.seen {
		e.st.Seen[l] = t
	}
}

// writeLocals は、勝った版をそろった版として先に覚えてから、置き場所に書きます（自分で書いた中身を変わったと数えない）。
// 書けなかった置き場所は、前の中身を覚えておき、次の見回りで書き直します。origin は、写し元が保管庫と最後にそろったときの版で、
// 写した先に無ければ引き継ぎます（INV-0115）。ファイルが無い置き場所には、同じ名前のファイルが無いときだけ置きます。
// 前に中身のあった置き場所でファイルが無いときは、無いと見えてから 2 秒たつまで書きません（INV-0150）。
func (e *Engine) writeLocals(rf *domain.ReplicaFile, locals []localState, win domain.Version, content []byte, origin *domain.Version) {
	config := rf.Kind == domain.ConfigFile
	wait := map[string]bool{}
	for _, ls := range locals {
		p := rf.Place(ls.loc)
		if config && !ls.exists && p.Base != nil && p.Base.Exists && !(e.mayRestore(rf) && e.restoreDue(ls.loc)) {
			wait[ls.loc] = true
		}
		p.Base, p.Stale = copyOf(win), nil
		if !win.Same(ls.version()) {
			p.Stale = copyOf(ls.version())
		}
		if p.Vault == nil && origin != nil {
			p.Vault = copyOf(*origin)
		}
	}
	e.keep(rf, win.Hash, win.Exists, content)
	_ = e.save()
	for _, ls := range locals {
		p := rf.Place(ls.loc)
		if p.Stale == nil {
			if config && !wait[ls.loc] {
				e.learnMount(rf.Name, ls) // 保管庫かほかの置き場所とそろえた
			}
			continue
		}
		if wait[ls.loc] {
			continue
		}
		mod := time.Time{}
		if win.Exists && win.At.Unix() > 0 {
			mod = win.At.Add(e.st.Skew)
		}
		var err error
		switch {
		case config && !ls.exists && win.Exists:
			err = e.placeNew(rf, ls, content, mod)
			if errors.Is(err, domain.ErrExists) {
				continue // ほかのプログラムが先に置いた：次の見回りでふつうに判定する（INV-0150）
			}
		default:
			if fi, serr := e.FS.Stat(ls.loc); serr != nil {
				e.warn(serr)
				continue
			} else if fi.Exists != ls.exists || fi.Exists && (fi.Size != ls.size || !fi.ModTime.Equal(ls.mod)) {
				continue // 見た後に利用者が変えた：上書きせず、次の見回りで変更として比べる
			}
			if win.Exists {
				err = e.FS.WriteAt(ls.loc, content, mod)
			} else {
				err = e.FS.Remove(ls.loc)
			}
		}
		if err != nil {
			e.warn(err)
			if config && !errors.Is(err, errMountGone) && !errors.Is(err, errStatHang) {
				e.markUncopyable(rf.Name, ls.loc, unwritable)
			}
			continue
		}
		delete(e.st.Observed, ls.loc)
		p.Stale, e.wrote = nil, true
		if config {
			e.clearUncopyable(ls.loc, false)
			if m, _, merr := e.mountNow(ls.loc); merr == nil && m != nil {
				ls.mount = m
				e.learnMount(rf.Name, ls)
			}
		}
	}
}

// placeNew は、ファイルが無い置き場所に、同じ名前のファイルが無いときだけ中身を置きます（INV-0150 の restore_absent）。
// 始める前に置き場所と書く中身を PC の中に覚え、終えたら消します（常駐が途中で止まったときに片付けるため）。
func (e *Engine) placeNew(rf *domain.ReplicaFile, ls localState, content []byte, mod time.Time) error {
	if _, why, err := e.mountNow(ls.loc); err != nil {
		e.markUncopyable(rf.Name, ls.loc, why)
		return err
	}
	if e.st.Restoring == nil {
		e.st.Restoring = map[string]RestoreNote{}
	}
	e.st.Restoring[ls.loc] = RestoreNote{Hash: hashOf(content), Size: int64(len(content))}
	if err := e.save(); err != nil {
		delete(e.st.Restoring, ls.loc)
		return err
	}
	err := e.FS.CreateNew(ls.loc, content, mod)
	delete(e.st.Restoring, ls.loc)
	_ = e.save()
	return err
}

// placeMember は、フォルダーの中のファイルが無い置き場所に、同じ名前のファイルが無いときだけ中身を置きます（POL-0151）。
// 途中のフォルダーが無ければ作ります。書き方と書きかけの片付けは、ファイルの項目と同じです（INV-0150）。
func (e *Engine) placeMember(root, path string, content []byte, mod time.Time) error {
	loc := memberLoc(root, path)
	if e.st.Restoring == nil {
		e.st.Restoring = map[string]RestoreNote{}
	}
	e.st.Restoring[loc] = RestoreNote{Hash: hashOf(content), Size: int64(len(content))}
	if err := e.save(); err != nil {
		delete(e.st.Restoring, loc)
		return err
	}
	err := e.FS.CreateNew(loc, content, mod)
	delete(e.st.Restoring, loc)
	_ = e.save()
	return err
}

// tempName は、写し直しの別名です（OSFS・試験のファイルの層と同じ名前）。
func tempName(loc string) string { return path.Join(path.Dir(loc), "~"+path.Base(loc)+".tomonari~") }

// cleanRestores は、常駐が動き出したときに、終えていない写し直しの書きかけを片付けます（INV-0150）。
// 残った別名のファイルを消し、置き場所の中身が書く中身の先頭からの一部なら、変更とみなさずに消して、写し直しをやり直します。
func (e *Engine) cleanRestores() {
	for loc, note := range e.st.Restoring {
		if err := e.FS.Remove(tempName(loc)); err != nil {
			e.warn(err)
			continue
		}
		if fi, err := e.FS.Stat(loc); err == nil && fi.Exists && fi.Size < note.Size {
			if b, err := e.FS.Read(loc); err == nil {
				if full := e.contentByHash(note.Hash); full != nil && bytes.HasPrefix(full, b) {
					if err := e.FS.Remove(loc); err != nil {
						e.warn(err)
						continue
					}
					delete(e.st.Observed, loc)
				}
			}
		}
		delete(e.st.Restoring, loc)
	}
}

// contentByHash は、覚えている中身のうち、指紋が hash のものを返します。
func (e *Engine) contentByHash(hash string) []byte {
	for _, rf := range e.st.Replicas {
		if b, ok := rf.Contents[hash]; ok {
			return b
		}
	}
	for _, f := range e.st.Folders {
		for _, m := range f.Members {
			if b, ok := m.Contents[hash]; ok {
				return b
			}
		}
	}
	return nil
}

// keep は、版の中身を覚え、もう使わない中身を捨てます。
func (e *Engine) keep(rf *domain.ReplicaFile, hash string, exists bool, content []byte) {
	if exists {
		if rf.Contents == nil {
			rf.Contents = map[string][]byte{}
		}
		rf.Contents[hash] = append([]byte{}, content...)
	}
	rf.KeepContents()
}

func copyOf(v domain.Version) *domain.Version { return &v }

// warn は、見回りを止めずに知らせる誤りです（常駐はログに書く）。
func (e *Engine) warn(err error) {
	if e.OnWarn != nil {
		e.OnWarn(err)
	}
}
