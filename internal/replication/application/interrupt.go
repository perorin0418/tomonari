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
	read    func(context.Context) (domain.VersionMark, error)
	now     func() time.Time
	last    domain.VersionMark
	daemon  bool
	passed  bool                // 読み出せないことでの停止を解かれた後：次に読み出せるまで、失敗では打ち切らない
	lastTry time.Time           // 前の読み取りを始めた時刻
	since   time.Time           // 続いている失敗の、はじめの読み取りを始めた時刻
	gotMark bool                // 見張りの間に 1 回は読み出せた
	okAt    time.Time           // 最後に読み出せた時刻
	found   *domain.VersionMark // 見つけた、変わった印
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
	base := e.ending
	if base == nil {
		base = context.Background()
	}
	call, cut := context.WithCancel(base) // 常駐を終えるときも打ち切る（送り待ちは残り、次に動き出したときに送る）
	watch, stop := context.WithCancel(context.Background())
	g := &markGuard{
		now: e.Clock.Now, last: e.st.Mark, daemon: daemon, cut: cut, stop: stop, done: make(chan struct{}),
		passed: daemon && e.markPending != "", lastTry: e.lastMarkRead, since: e.markFailSince, okAt: e.lastMarkOK,
	}
	key, cipher := e.markKey(), e.Cipher
	g.read = func(ctx context.Context) (domain.VersionMark, error) { return readMark(ctx, iv, cipher, key) }
	if !daemon {
		g.lastTry = g.now() // コマンドは、いま印を読んだところ
		g.okAt = g.lastTry
	}
	every := e.Every
	if every == nil {
		every = func(d time.Duration) (<-chan time.Time, func()) { t := time.NewTicker(d); return t.C, t.Stop }
	}
	tick, stopTick := every(guardInterval)
	e.watching = g
	e.wrapCalls(call, fmt.Errorf("%w：%w", domain.ErrOffline, errInterrupted))
	go func() {
		defer close(g.done)
		defer stopTick()
		g.watch(watch, tick)
	}()
}

// wrapCalls は、保管庫と知らせの呼び出しを、ctx が終わったら why で断るものに替えます。unwrapCalls で戻します。
func (e *Engine) wrapCalls(ctx context.Context, why error) {
	e.wrapped = e.Vault
	v, n := e.Vault, e.Notices
	if iv, ok := v.(domain.InterruptibleVault); ok {
		v = iv.WithContext(ctx)
	}
	if in, ok := n.(domain.InterruptibleNotices); ok {
		n = in.WithContext(ctx)
	}
	e.Vault = interruptedVault{Vault: v, cutter: cutter{ctx, why}}
	e.callNotices = interruptedNotices{Notices: n, cutter: cutter{ctx, why}}
}

func (e *Engine) unwrapCalls() {
	if e.wrapped != nil {
		e.Vault, e.wrapped, e.callNotices = e.wrapped, nil, nil
	}
}

// notices は、ロックを取っている間に使う知らせです。e.Notices は、受け取りの部品が別の流れで読むので替えません。
func (e *Engine) notices() domain.Notices {
	if e.callNotices != nil {
		return e.callNotices
	}
	return e.Notices
}

// goOffline は、コマンドの残りを、つながらないものとして進めます。印を確かめられなかったので、
// 途中でつながっても、確かめないまま保管庫へ書かないためです（REQ-0007-16）。
func (e *Engine) goOffline() {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e.wrapCalls(ctx, domain.ErrOffline)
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
	e.watching = nil
	e.unwrapCalls()
	if !g.daemon {
		return // コマンドは停止に入らない（解くのは常駐なので）。常駐が自分で気づく
	}
	e.lastMarkRead, e.markFailSince = g.lastTry, g.since
	if g.gotMark {
		e.markRetryAt = time.Time{} // 読み出せた：次の見回りですぐに読み、イベントを出す
		e.lastMarkOK = g.okAt
	}
	if e.ending != nil && e.ending.Err() != nil {
		e.resumeAfterCut() // 終わるところ：つながりが切れたとは数えない
		return
	}
	switch g.cause {
	case cutChanged:
		e.resumeAfterCut()
		e.markFound = g.found // 読み直せなくても、変わったことを忘れない
	case cutUnread:
		e.resumeAfterCut()
		e.holdUnreadable()
		e.warn(fmt.Errorf("%w（印を読み出せません）", errInterrupted))
	case cutNoAnswer:
		e.wentOffline(domain.ErrOffline) // つながり直したときに停止に入り、印と比べ終えるまで送らない
		e.warn(fmt.Errorf("%w（印の読み取りに応答がありません。回線が遅いと、大きなファイルが届かないことがあります）", errInterrupted))
	}
}

// resumeAfterCut は、打ち切ったことを、つながりが切れたとは数えず、打ち切った変更を突き合わせで拾わせます。
func (e *Engine) resumeAfterCut() {
	e.online = true
	e.needFull, e.lastFullTry, e.lastLocalPoll = true, time.Time{}, time.Time{}
}

// stopWork は、停止に入った・参加をやめた・外された・印を読み出せないまま時間がたったときに、進んでいる中のファイルの送り受けを打ち切ります（POL-0155）。
func (e *Engine) stopWork() {
	silent := !e.online && !e.lastMarkOK.IsZero() && e.Clock.Now().Sub(e.lastMarkOK) >= markStaleLimit // 印の読み取りに応答が無い（REQ-0007-17）
	if e.cutWork != nil && (silent || e.st.Gate.Held || e.st.Membership.State != domain.Joined) {
		e.cutWork()
	}
}

// interrupted は、この回のやり取りが打ち切られたかを返します。残りの写し（同じ PC の中を含む）をやめるために見ます。
func (e *Engine) interrupted() bool {
	v, ok := e.Vault.(interruptedVault)
	return ok && e.watching != nil && v.ctx.Err() != nil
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
		if !g.passed && !g.since.IsZero() && (now.Sub(g.since) >= MarkFailLimit || !g.okAt.IsZero() && now.Sub(g.okAt) >= markStaleLimit) {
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
			g.cause, g.found, g.gotMark, g.okAt = cutChanged, &m, true, now
			g.cut()
			return
		default:
			g.since, g.passed, g.gotMark, g.okAt = time.Time{}, false, true, now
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
	cutter
}

type cutter struct {
	ctx context.Context
	why error
}

func (c cutter) check(err error) error {
	if err == nil || c.ctx.Err() == nil || errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrPrecondition) || errors.Is(err, domain.ErrQueueMissing) {
		return err
	}
	return c.why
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

func (v interruptedVault) DeleteIf(key, version string) error {
	if err := v.check(v.ctx.Err()); err != nil {
		return err
	}
	return v.check(v.Vault.DeleteIf(key, version))
}

func (v interruptedVault) List(prefix string) ([]string, error) {
	if err := v.check(v.ctx.Err()); err != nil {
		return nil, err
	}
	keys, err := v.Vault.List(prefix)
	return keys, v.check(err)
}

func (v interruptedVault) ListVersions(prefix string) (map[string]string, error) {
	if err := v.check(v.ctx.Err()); err != nil {
		return nil, err
	}
	m, err := v.Vault.ListVersions(prefix)
	return m, v.check(err)
}

func (v interruptedVault) EnsureExpiryRules(rules map[string]int) error {
	if err := v.check(v.ctx.Err()); err != nil {
		return err
	}
	return v.check(v.Vault.EnsureExpiryRules(rules))
}

// interruptedNotices は、知らせ（SNS・SQS）の呼び出しを、保管庫と同じように打ち切ります。
type interruptedNotices struct {
	domain.Notices
	cutter
}

func (n interruptedNotices) EnsureTopicAndBucketNotification() error {
	if err := n.check(n.ctx.Err()); err != nil {
		return err
	}
	return n.check(n.Notices.EnsureTopicAndBucketNotification())
}

func (n interruptedNotices) CreateQueue(name string) (string, error) {
	if err := n.check(n.ctx.Err()); err != nil {
		return "", err
	}
	q, err := n.Notices.CreateQueue(name)
	return q, n.check(err)
}

func (n interruptedNotices) SameAccount(q string) (bool, error) {
	if err := n.check(n.ctx.Err()); err != nil {
		return false, err
	}
	same, err := n.Notices.SameAccount(q)
	return same, n.check(err)
}

func (n interruptedNotices) DeleteQueue(q string) error {
	if err := n.check(n.ctx.Err()); err != nil {
		return err
	}
	return n.check(n.Notices.DeleteQueue(q))
}

func (n interruptedNotices) Subscribe(q string) (string, error) {
	if err := n.check(n.ctx.Err()); err != nil {
		return "", err
	}
	sub, err := n.Notices.Subscribe(q)
	return sub, n.check(err)
}

func (n interruptedNotices) Unsubscribe(sub string) error {
	if err := n.check(n.ctx.Err()); err != nil {
		return err
	}
	return n.check(n.Notices.Unsubscribe(sub))
}
