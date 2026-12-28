package application

import (
	"errors"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// seenSaveInterval は、ファイルがあると確かめた時刻を、PC の中の状態に書き出す間隔です（INV-0126）。
const seenSaveInterval = 10 * time.Second

// localState は、置き場所 1 つの今の中身です。
type localState struct {
	loc     string
	path    string // 中のファイルなら、置き場所のフォルダーからのパス
	exists  bool
	hash    string
	content []byte
	size    int64
	mod     time.Time
	settled bool // 書き終えている（無いものも含む。INV-0104）
	first   bool // 動き出してから初めて見たので、書き終えているか分からない
	ghost   bool // 見分けられない置き場所で無くなったので、そろった版のままとみなしている（POL-0151）。本当は無い
}

// real は、置き場所にいま本当にあるものです。
func (l localState) real() domain.Version {
	if l.ghost {
		return domain.Version{}
	}
	return l.version()
}

func (l localState) version() domain.Version { return domain.Version{Exists: l.exists, Hash: l.hash} }

// localReadError は、この PC のファイルを 1 つ読めないことを表します。そのファイルだけを飛ばし、ほかは写し続けます（E2E-0012）。
type localReadError struct{ error }

func (l localReadError) Unwrap() error { return l.error }

func isLocalRead(err error) bool {
	var l localReadError
	return errors.As(err, &l)
}

// observe は、置き場所を見て、あると確かめた時刻を覚えます。更新から 1 秒たっていて、前に見た大きさと更新時刻が同じなら、
// 書き終えたとみなします（INV-0104）。
func (e *Engine) observe(locs []string) ([]localState, error) {
	now := e.Clock.Now()
	var out []localState
	for _, loc := range locs {
		fi, err := e.FS.Stat(loc)
		if err != nil {
			return nil, localReadError{err}
		}
		ls := localState{loc: loc, exists: fi.Exists, size: fi.Size, mod: fi.ModTime, settled: true}
		if !fi.Exists {
			delete(e.st.Observed, loc)
			out = append(out, ls)
			continue
		}
		prev := e.st.Observed[loc]
		same := prev.Exists && prev.Size == fi.Size && prev.ModTime.Equal(fi.ModTime)
		if same && prev.Hash != "" {
			ls.hash = prev.Hash
		} else {
			if ls.content, err = e.FS.Read(loc); err != nil {
				return nil, localReadError{err}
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
		e.sawFile(loc)
		out = append(out, ls)
	}
	return out, nil
}

// contentOf は、手元の中身を返します。
func (e *Engine) contentOf(ls localState) ([]byte, error) {
	if !ls.exists || ls.ghost || ls.content != nil || ls.hash == hashOf(nil) {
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

// lookAt は、ファイルがあるかだけを見て、確かめた時刻を覚えます。
func (e *Engine) lookAt(locs []string) {
	for _, l := range locs {
		if fi, err := e.FS.Stat(l); err == nil && fi.Exists {
			e.sawFile(l)
		}
	}
}

// look は、入れ替え待ちの停止の間に、すべての置き場所を見て、あると確かめた時刻だけを覚えます（POL-0141）。
func (e *Engine) look() error {
	items, err := e.items()
	if err != nil {
		return err
	}
	for _, it := range items {
		e.lookAt(configTarget(it).locs)
	}
	for _, it := range e.folders {
		if f, r, ok := e.tendFolder(it); ok {
			e.scanFolder(f, r)
			e.st.touchFolder(f.Item) // 無くなった時刻を残す：動かし直しても、見つけたときのままにする（POL-0147）
		}
	}
	e.saveSeen()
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
// 写した先に無ければ引き継ぎます（INV-0115）。
func (e *Engine) writeLocals(rf *domain.ReplicaFile, locals []localState, win domain.Version, content []byte, origin *domain.Version) {
	for _, ls := range locals {
		p := rf.Place(ls.loc)
		p.Base, p.Stale, p.Missing = copyOf(win), nil, false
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
			continue
		}
		if fi, err := e.FS.Stat(ls.loc); err != nil {
			e.warn(err)
			continue
		} else if fi.Exists != ls.exists || fi.Exists && (fi.Size != ls.size || !fi.ModTime.Equal(ls.mod)) {
			continue // 見た後に利用者が変えた：上書きせず、次の見回りで変更として比べる
		}
		var err error
		if win.Exists {
			mod := time.Time{}
			if win.At.Unix() > 0 {
				mod = win.At.Add(e.st.Skew)
			}
			if err = e.FS.WriteAt(ls.loc, content, mod); err == nil {
				e.sawFile(ls.loc)
			}
		} else {
			err = e.FS.Remove(ls.loc)
		}
		if err != nil {
			e.warn(err)
			continue
		}
		delete(e.st.Observed, ls.loc)
		p.Stale, e.wrote = nil, true
	}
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
