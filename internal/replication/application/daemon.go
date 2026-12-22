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
	// Stay は、加わっていない・やめた・外された後も残って、加わるのを待つかです（トレイを兼ねる Windows の常駐。POL-0108）。
	Stay bool
}

// Run は、ctx が終わるまで常駐します。
func (d *Daemon) Run(ctx context.Context) error {
	d.Engine.endWith(ctx)
	defer d.Engine.endWith(nil)
	got := make(chan Received, 16)
	go func() {
		poll, last := LongPollWait, ""
		for ctx.Err() == nil {
			n, q := d.Engine.receiver()
			if q == "" {
				select {
				case <-ctx.Done():
					return
				case <-time.After(2 * time.Second):
				}
				continue
			}
			if q != last {
				poll, last = 0, q // キューができた直後：待たずに受け取り、すぐに同期を始める（加わった人を画面の前で待たせない）
			}
			keys, err := n.Receive(q, poll)
			poll = LongPollWait
			if err != nil {
				poll = 0 // つながり直したことに早く気づくよう、次は待たずに受け取る（POL-0106 の 1 分以内）
			}
			select {
			case got <- Received{Done: true, Keys: keys, Err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				wait := 3 * time.Second // キューが無い・権限が無いなどの誤りで、休みなく呼び続けない
				if errors.Is(err, domain.ErrOffline) {
					wait = 10 * time.Second // つながるまで少し待って試し直す
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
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
	last := time.Now()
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
			d.Engine.disconnected()
			first = false
		}
		now := time.Now()
		if slept(last, now) {
			d.Engine.disconnected() // スリープから戻った：つながり直したとして、送る前に印を確かめる（POL-0142）
		}
		last = now
		if err := d.Engine.TickWith(r); err != nil && d.OnError != nil && ctx.Err() == nil {
			d.OnError(err)
		}
		if !d.Stay && d.Engine.finished() {
			return nil // やめた PC の常駐は、やめたことを書き終えたら終わる（INV-0122）
		}
	}
}

// endWith は、常駐の終わりの合図を覚えます。長引くやり取りを、終わるときに打ち切るためです。
func (e *Engine) endWith(ctx context.Context) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ending = ctx
}

// slept は、前の見回りから今までに PC がスリープしていたかを返します。
// Go の経過時間はスリープのあいだ進まないので、時計の進みとの差で見分けます。
func slept(last, now time.Time) bool {
	return sleptFor(now.Round(0).Sub(last.Round(0)), now.Sub(last))
}

// sleptFor は、時計の進み（wall）が、経過時間（elapsed）より 5 秒を超えて大きいかです。
func sleptFor(wall, elapsed time.Duration) bool { return wall-elapsed > 5*time.Second }

// disconnected は、つながりが切れたものとして扱わせます。次に受け取れたときに、つながり直したことになります。
func (e *Engine) disconnected() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.online = false
}

// finished は、やめたことを書き終えて、常駐することがもう無いかを返します。
func (e *Engine) finished() bool {
	done, err := e.begin()
	if err != nil {
		return false
	}
	defer done()
	return e.st.Membership.State != domain.Joined && !e.st.PendingLeave
}
