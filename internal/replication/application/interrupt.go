package application

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// errInterrupted は、長引くやり取りを、求める版の印を確かめるために打ち切ったことを表します（REQ-0007-17）。
var errInterrupted = errors.New("求める版の印を確かめるために、長引くやり取りを打ち切りました")

// guardInterval は、やり取りの間に、印を読む時刻が来ていないかを見る間隔です。
const guardInterval = time.Second

// cutCause は、やり取りを打ち切った理由です。
type cutCause int

const (
	notCut      cutCause = iota
	cutChanged           // 印が変わった
	cutUnread            // 読み出せない誤りが続いた
	cutNoAnswer          // 読み取りの応答が無いまま続いた
)

// markGuard は、保管庫とのやり取りをしている間、別の流れで求める版の印を見張り、要るときにやり取りを打ち切ります（POL-0140・POL-0141）。
// 見回りとコマンドはロックを取ったまま送り終わるのを待つので、見張りが無いと、長い送りの間は印の変化に気づけません。
type markGuard struct {
	vault   domain.InterruptibleVault // 見張りの読み取りと、終わった後に戻す元の保管庫
	read    func(context.Context) (domain.VersionMark, error)
	now     func() time.Time
	last    domain.VersionMark
	daemon  bool
	passed  bool      // 読み出せないことでの停止を解かれた後：次に読み出せるまで、失敗では打ち切らない
	lastTry time.Time // 前の読み取りを始めた時刻
	since   time.Time // 続いている失敗の、はじめの読み取りを始めた時刻
	gotMark bool      // 見張りの間に 1 回は読み出せた
	cause   cutCause

	cut  context.CancelFunc // やり取りを打ち切る
	stop context.CancelFunc // 見張りを終える
	done chan struct{}
}

// guard は、見張りを始めます。ロックを取っている間に呼び、begin の done が unguard で終えます。
func (e *Engine) guard(daemon bool) {
	iv, ok := e.Vault.(domain.InterruptibleVault)
	if !ok || !e.HoldForUpdate || e.Cipher == nil || e.watching != nil {
		return
	}
	call, cut := context.WithCancel(context.Background())
	watch, stop := context.WithCancel(context.Background())
	g := &markGuard{
		vault: iv, now: e.Clock.Now, last: e.st.Mark, daemon: daemon, cut: cut, stop: stop, done: make(chan struct{}),
		passed: daemon && e.markPending != "", lastTry: e.lastMarkRead, since: e.markFailSince,
	}
	key, cipher := e.markKey(), e.Cipher
	g.read = func(ctx context.Context) (domain.VersionMark, error) { return readMark(ctx, iv, cipher, key) }
	if !daemon {
		g.lastTry = g.now() // コマンドは、いま印を読んだところ
	}
	every := e.Every
	if every == nil {
		every = func(d time.Duration) (<-chan time.Time, func()) { t := time.NewTicker(d); return t.C, t.Stop }
	}
	tick, stopTick := every(guardInterval)
	e.watching = g
	e.Vault = interruptedVault{Vault: iv.WithContext(call), ctx: call}
	go func() {
		defer close(g.done)
		defer stopTick()
		g.watch(watch, tick)
	}()
}

// unguard は、見張りを終え、分かったことを次の見回りに引き継ぎます。
func (e *Engine) unguard() {
	g := e.watching
	if g == nil {
		return
	}
	g.stop()
	<-g.done
	g.cut()
	e.watching, e.Vault = nil, g.vault
	if !g.daemon {
		return // コマンドは停止に入らない（解くのは常駐なので）。常駐が自分で気づく
	}
	e.lastMarkRead, e.markFailSince = g.lastTry, g.since
	if g.gotMark {
		e.markRetryAt = time.Time{} // 読み出せた：次の見回りですぐに読み、イベントを出す
	}
	switch g.cause {
	case cutChanged:
		e.resumeAfterCut()
		e.lastMarkRead = time.Time{}
	case cutUnread:
		e.resumeAfterCut()
		e.holdUnreadable()
		e.warn(fmt.Errorf("%w（印を読み出せません）", errInterrupted))
	case cutNoAnswer:
		e.online = false // つながり直したときに停止に入り、印と比べ終えるまで送らない
		e.warn(fmt.Errorf("%w（印の読み取りに応答がありません。回線が遅いと、大きなファイルが届かないことがあります）", errInterrupted))
	}
}

// resumeAfterCut は、打ち切ったことを、つながりが切れたとは数えず、打ち切った変更を突き合わせで拾わせます。
func (e *Engine) resumeAfterCut() {
	e.online = true
	e.needFull, e.lastFullTry, e.lastLocalPoll = true, time.Time{}, time.Time{}
}

// interrupted は、この回のやり取りが打ち切られたかを返します。残りの写し（同じ PC の中を含む）をやめるために見ます。
func (e *Engine) interrupted() bool {
	v, ok := e.Vault.(interruptedVault)
	return ok && v.ctx.Err() != nil
}

func (g *markGuard) watch(ctx context.Context, tick <-chan time.Time) {
	failed := cutUnread
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
		}
		now := g.now()
		if !g.passed && !g.since.IsZero() && now.Sub(g.since) >= MarkFailLimit {
			g.cause = failed
			g.cut()
			return
		}
		wait := MarkRecheckInterval
		if g.passed || !g.since.IsZero() {
			wait = markRetryInterval
		}
		if now.Sub(g.lastTry) < wait {
			continue
		}
		m, err := g.read(ctx)
		if ctx.Err() != nil {
			return // やり取りが終わった：この読み取りは数えない
		}
		g.lastTry = now
		switch {
		case errors.Is(err, domain.ErrOffline):
			failed = cutNoAnswer
		case err != nil:
			failed = cutUnread
		case !m.SameAs(g.last):
			g.cause = cutChanged
			g.cut()
			return
		default:
			g.since, g.passed, g.gotMark = time.Time{}, false, true
			continue
		}
		if g.since.IsZero() {
			g.since = now
		}
	}
}

// interruptedVault は、打ち切った後の呼び出しを、つながらないときと同じ誤りにします（送り待ちを残し、突き合わせで送り直すため）。
type interruptedVault struct {
	domain.Vault
	ctx context.Context
}

func (v interruptedVault) check(err error) error {
	if err == nil || v.ctx.Err() == nil || errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrPrecondition) {
		return err
	}
	return fmt.Errorf("%w：%w", domain.ErrOffline, errInterrupted)
}

func (v interruptedVault) Get(key string) (domain.VaultObject, error) {
	if err := v.check(v.ctx.Err()); err != nil {
		return domain.VaultObject{}, err
	}
	o, err := v.Vault.Get(key)
	return o, v.check(err)
}

func (v interruptedVault) Put(key string, data []byte, opt domain.PutOptions) (string, error) {
	if err := v.check(v.ctx.Err()); err != nil {
		return "", err
	}
	ver, err := v.Vault.Put(key, data, opt)
	return ver, v.check(err)
}

func (v interruptedVault) Delete(key string) error {
	if err := v.check(v.ctx.Err()); err != nil {
		return err
	}
	return v.check(v.Vault.Delete(key))
}

func (v interruptedVault) List(prefix string) ([]string, error) {
	if err := v.check(v.ctx.Err()); err != nil {
		return nil, err
	}
	keys, err := v.Vault.List(prefix)
	return keys, v.check(err)
}

func (v interruptedVault) EnsureExpiryRules(rules map[string]int) error {
	if err := v.check(v.ctx.Err()); err != nil {
		return err
	}
	return v.check(v.Vault.EnsureExpiryRules(rules))
}
