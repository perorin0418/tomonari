package application

import (
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// quitCheckInterval は、常駐が終了の頼みを見る間隔です。
const quitCheckInterval = time.Second

// Quitter は、常駐でないプロセスが、常駐に終了を頼む口です。
type Quitter struct {
	Store domain.QuitRequestStore
	// Alive は、常駐のロックが取られているかを返します。
	Alive func() bool
	// Now は今の時刻です（無ければ PC の時計）。
	Now func() time.Time
}

// Request は、常駐が動いていれば終了の頼みを残します。動いていなければ domain.ErrDaemonNotRunning を返し、何も残しません。
func (q *Quitter) Request() error {
	now := time.Now
	if q.Now != nil {
		now = q.Now
	}
	var r domain.QuitRequest
	if err := r.Request(q.Alive(), now()); err != nil {
		return err
	}
	return q.Store.Save(r)
}

// takeQuit は、残っている終了の頼みを見て、常駐を終えるかを返します。
func (d *Daemon) takeQuit() bool {
	if d.Quit == nil {
		return false
	}
	r, err := d.Quit.Load()
	if err != nil || r.State() != domain.QuitRequested {
		return false
	}
	if r.Stale(d.Engine.Clock.Now()) {
		r.Discard()
		d.removeQuit()
		return false
	}
	if d.OnQuit != nil && !d.OnQuit() {
		return false // 入れ替えて起動し直すところ：頼みを残して、起動した常駐に任せる
	}
	r.Take()
	d.removeQuit()
	return true
}

func (d *Daemon) removeQuit() {
	if err := d.Quit.Remove(); err != nil && d.OnError != nil {
		d.OnError(err)
	}
}
