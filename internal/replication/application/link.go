package application

import (
	"errors"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// LinkStore は、常駐がいちばん新しく気づいた、つながりの様子の置き場所です。状態のロックを持ったままの長いやり取りの間も、
// ほかのプロセスが読めるように、状態のファイルとは別に置きます（POL-0XFATGNJ）。
type LinkStore interface {
	// Load は、残した様子を返します。残していなければ ok=false です。
	Load() (link Link, ok bool, err error)
	Save(Link) error
	Remove() error
}

// linkOf は、つながらなかった誤りを、つながりの様子にします。
func linkOf(err error) Link {
	auth := errors.Is(err, domain.ErrAuth)
	text := "保管庫につながっていない"
	if auth {
		text = "AWS の認証に失敗している（認証情報の期限や設定を確かめてください）"
	}
	var why notReady
	if errors.As(err, &why) {
		text = "保管庫を使う準備ができない（" + why.Error() + "）"
	}
	return Link{Offline: true, Auth: auth, Text: text}
}

// reportLink は、つながりの様子が変わっていれば残します。状態のロックを取りません。
func (e *Engine) reportLink(l Link) {
	if e.LinkReport == nil {
		return
	}
	e.linkMu.Lock()
	defer e.linkMu.Unlock()
	if e.linkSaved != nil && *e.linkSaved == l {
		return
	}
	if err := e.LinkReport.Save(l); err != nil {
		e.linkSaved = nil
		return
	}
	e.linkSaved = &l
}

// forgetLink は、前に動いていた常駐が残した様子を消します。
func (e *Engine) forgetLink() {
	if e.LinkReport == nil {
		return
	}
	e.linkMu.Lock()
	defer e.linkMu.Unlock()
	e.linkSaved = nil
	_ = e.LinkReport.Remove()
}

// lockWait は、受け取りの部品が、状態のロックを待つ長さです。長い送りの間は待たずに受け取りを続けます。
const lockWait = 100 * time.Millisecond

// tryLock は、lockWait の間だけ状態のロックを取ろうとします。
func (e *Engine) tryLock() bool {
	for end := time.Now().Add(lockWait); ; time.Sleep(10 * time.Millisecond) {
		if e.mu.TryLock() {
			return true
		}
		if time.Now().After(end) {
			return false
		}
	}
}
