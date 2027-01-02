package application

import (
	"fmt"
	"sync"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"
)

// ObserverConfig は、常駐でないプロセスが同期の様子を読むための部品です。
type ObserverConfig struct {
	// Store は、常駐の状態のファイルです。読むだけで、書きません。常駐の Engine とは別の値を渡します。
	Store StateStore
	// Link は、常駐が残すつながりの様子です（無ければ状態のファイルの様子を使う）。
	Link LinkStore
	// Alive は、常駐のロックが取られているかを返します。
	Alive func() bool
	// BadEntries は、形が誤っている項目があるかを、何も書かずに返します（無ければ無いとみなす）。
	BadEntries func() bool
}

// Observer は、常駐でないプロセスの読み取りの口です。状態のロックを取らず、何も書かず、通知もしません（POL-0XFATGNJ）。
// 読めないときは、直前に読めた値を返します。
type Observer struct {
	e   *Engine
	cfg ObserverConfig

	mu    sync.Mutex
	last  *State
	fails int
	err   error
}

// NewObserver は、e と同じ PC の部品で読み取りの口を作ります。e の状態は使わず、変えません。
func (e *Engine) NewObserver(cfg ObserverConfig) *Observer { return &Observer{e: e, cfg: cfg} }

// read は、今の状態だけを持つ、読むための使い捨ての Engine を作ります。
func (o *Observer) read() *Engine {
	o.mu.Lock()
	defer o.mu.Unlock()
	var st *State
	var err error
	for range 3 { // 書き換えと重なると、フォルダーの覚えを読めないことがある
		if st, err = o.cfg.Store.Load(); err == nil {
			st.fill()
			if !damaged(st) {
				break
			}
		}
	}
	if err != nil {
		o.fails++
		if o.fails >= 2 {
			o.err = fmt.Errorf("同期の様子を読めません：%w", err)
		}
		st = o.last
		if st == nil {
			st = NewState()
		}
	} else {
		o.last, o.fails, o.err = st, 0, nil
	}
	v := &Engine{st: st, FS: o.e.FS, Clock: o.e.Clock, EntryDir: o.e.EntryDir, ExcludeDir: o.e.ExcludeDir,
		Cipher: o.e.shownCipher(), entryFiles: map[domain.ItemName]string{}}
	for name := range st.Folders {
		v.entryFiles[name] = ssdomain.EncodeFileName(ssdomain.ItemName(name))
	}
	return v
}

func damaged(st *State) bool {
	for _, f := range st.Folders {
		if f.Damaged != "" {
			return true
		}
	}
	return false
}

// Err は、読み込みに続けて失敗している理由です（無ければ nil）。
func (o *Observer) Err() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.err
}

// Health は、今の同期の様子です。常駐が動いていなければ Running は false で、保存されたつながりの様子は返しません。
func (o *Observer) Health() domain.SyncHealth {
	v := o.read()
	alive := o.cfg.Alive != nil && o.cfg.Alive()
	if !alive {
		v.st = v.st.Clone()
		v.st.Link = Link{}
	} else if o.cfg.Link != nil {
		if l, ok, err := o.cfg.Link.Load(); err == nil && ok {
			v.st = v.st.Clone()
			v.st.Link = l
		}
	}
	bad := v.st.Membership.State == domain.Joined && o.cfg.BadEntries != nil && o.cfg.BadEntries()
	h := v.healthOf(bad)
	h.Running = alive
	return h
}

// Membership は、この PC の加わり方です。
func (o *Observer) Membership() domain.DeviceMembership { return o.read().st.Membership }

// QueueLength は、送り待ちの件数です。
func (o *Observer) QueueLength() int { return o.read().pendingCount() }

// LastFull は、保管庫の全体といちばん新しく突き合わせた時刻です。
func (o *Observer) LastFull() time.Time { return o.read().st.LastFull }

// Troubles は、保管庫の中身を読めなくて同期できていない項目の文です。
func (o *Observer) Troubles() []string { return o.read().troubles() }

// PendingNames は、選び待ちの項目の名前です。
func (o *Observer) PendingNames() []domain.ItemName { return o.read().pendingNames() }

// Folders は、フォルダーの項目の様子を、名前の順に返します。
func (o *Observer) Folders() ([]FolderView, error) {
	v := o.read()
	if v.Cipher == nil { // 鍵が無ければ、中の名前は読めない
		v.st = v.st.Clone()
		for _, f := range v.st.Folders {
			f.Sealed = nil
		}
	}
	return v.folderViews(), nil
}

// shownCipher は、状態のロックを待たずに、今の鍵を返します。
func (e *Engine) shownCipher() domain.Cipher {
	if c := e.shown.Load(); c != nil {
		return *c
	}
	if !e.mu.TryLock() {
		return nil
	}
	defer e.mu.Unlock()
	return e.Cipher
}

// KeyReady は、今の鍵があるかを返します（状態のロックを待ちません）。
func (e *Engine) KeyReady() bool { return e.shownCipher() != nil }
