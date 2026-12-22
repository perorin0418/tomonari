package application

import (
	"context"
	"errors"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// LongPollWait は、SQS の長いポーリングの待ち時間です（API の回数を抑える）。
const LongPollWait = 20 * time.Second

// Daemon は常駐です。SQS の長いポーリングで知らせを受け、0.5 秒ごとに見回ります（POL-0103）。
type Daemon struct {
	Engine *Engine
	// OnError は、見回りの誤りを知らせます（ログに書く）。
	OnError func(error)
	// Done は、入れ替えて起動し直すために常駐を終える合図です（無ければ使わない）。
	Done <-chan struct{}
}

// Run は、ctx が終わるまで常駐します。
func (d *Daemon) Run(ctx context.Context) error {
	got := make(chan Received, 16)
	go func() {
		for ctx.Err() == nil {
			q := d.Engine.QueueRef()
			if q == "" {
				select {
				case <-ctx.Done():
					return
				case <-time.After(2 * time.Second):
				}
				continue
			}
			keys, err := d.Engine.Notices.Receive(q, LongPollWait)
			select {
			case got <- Received{Done: true, Keys: keys, Err: err}:
			case <-ctx.Done():
				return
			}
			if errors.Is(err, domain.ErrOffline) {
				select {
				case <-ctx.Done():
					return
				case <-time.After(10 * time.Second): // つながるまで少し待って試し直す
				}
			}
		}
	}()
	if d.Engine.OnWarn == nil {
		d.Engine.OnWarn = d.OnError
	}
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	first := true
	for {
		var r Received
		select {
		case <-ctx.Done():
			return nil
		case <-d.Done:
			return nil
		case r = <-got:
		case <-tick.C:
		}
		if first {
			// 動き出したときは、保管庫の全体と突き合わせる（止まっていた間の変更を取り込む。AC-0002-08）。
			r = Received{Done: true, Keys: r.Keys, Err: r.Err}
			d.Engine.online = false
			first = false
		}
		if err := d.Engine.TickWith(r); err != nil && d.OnError != nil {
			d.OnError(err)
		}
		m := d.Engine.Membership()
		if m.State != domain.Joined && !d.Engine.State().PendingLeave {
			return nil // やめた PC の常駐は、やめたことを書き終えたら終わる（INV-0122）
		}
	}
}
