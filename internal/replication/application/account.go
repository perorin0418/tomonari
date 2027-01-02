package application

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// ErrOtherAccount は、認証情報が、この PC のキューとは別の AWS アカウントのものであることを表します（REQ-0006-15）。
var ErrOtherAccount = errors.New("別の AWS アカウント")

// errOtherAccount は、常駐の認証情報が別の AWS アカウントのものだったときの、状態に示す理由です。
var errOtherAccount = fmt.Errorf("AWS の認証情報が、この PC のキューとは%wのものです。保管庫の設定で、正しい AWS のプロファイル名を指定してください", ErrOtherAccount)

// errOtherUnsure は、別のアカウントだと分かった後、まだ同じだと確かめられていないときの、状態に示す理由です。
var errOtherUnsure = fmt.Errorf("前に%wの認証情報だと分かり、まだ確かめ直せていません。ネットのつながりと、保管庫の設定の AWS のプロファイル名を確かめてください", ErrOtherAccount)

// accountRetryInterval は、AWS アカウントを確かめられなかったときに、もう一度確かめるまでの間隔です。
const accountRetryInterval = time.Minute

// settingsUnread は、保管庫の設定のファイルを読めなかったことです。
type settingsUnread struct{ error }

func (s settingsUnread) Unwrap() error { return s.error }

// blocked は、保管庫を使う準備ができない（AWS の部品を作れない・別の AWS アカウントの認証情報だった）ときの保管庫と知らせです。
// いつも、つながらない誤りに理由を添えて返します。
type blocked struct{ err error }

func newBlocked(why error) blocked {
	return blocked{fmt.Errorf("%w：%w", domain.ErrOffline, notReady{why})}
}

// IsBlocked は、保管庫を使う準備ができない誤りかを返します。常駐は、この誤りでも動き続けて、やり直します。
func IsBlocked(err error) bool {
	var why notReady
	return errors.Is(err, domain.ErrOffline) && errors.As(err, &why)
}

func (b blocked) Get(string) (domain.VaultObject, error) { return domain.VaultObject{}, b.err }
func (b blocked) Put(string, []byte, domain.PutOptions) (string, error) {
	return "", b.err
}
func (b blocked) Delete(string) error                             { return b.err }
func (b blocked) DeleteIf(string, string) error                   { return b.err }
func (b blocked) List(string) ([]string, error)                   { return nil, b.err }
func (b blocked) ListVersions(string) (map[string]string, error)  { return nil, b.err }
func (b blocked) EnsureExpiryRules(map[string]int) error          { return b.err }
func (b blocked) EnsureTopicAndBucketNotification() error         { return b.err }
func (b blocked) CreateQueue(string) (string, error)              { return "", b.err }
func (b blocked) DeleteQueue(string) error                        { return b.err }
func (b blocked) Subscribe(string) (string, error)                { return "", b.err }
func (b blocked) Unsubscribe(string) error                        { return b.err }
func (b blocked) Receive(string, time.Duration) ([]string, error) { return nil, b.err }
func (b blocked) QueueExists(string) (bool, error)                { return false, b.err }
func (b blocked) SameAccount(string) (bool, error)                { return false, b.err }

// receive は、AWS アカウントを確かめてから、知らせを受け取ります。別のアカウントなら、つながらないとして扱い、
// 保管庫へ送らず、キューも作り直しません。確かめられないだけなら、受け取りを続けます（REQ-0006-15）。
func (e *Engine) receive(n domain.Notices, q string, seq uint64, wait time.Duration) Received {
	if err := e.checkAccount(n, q, seq); err != nil {
		return Received{Done: true, Err: err, seq: seq}
	}
	keys, err := n.Receive(q, wait)
	if err != nil {
		// 受け取れないのは、ネットが切れていたか、別のアカウントだからかもしれない：次の受け取りの前に、間を置かずに確かめ直す。
		if e.tryLock() {
			e.acctTry = time.Time{}
			e.mu.Unlock()
		}
	}
	return Received{Done: true, Keys: keys, Err: err, seq: seq}
}

func (e *Engine) checkAccount(n domain.Notices, q string, seq uint64) error {
	now := e.Clock.Now()
	if !e.tryLock() {
		if e.verified.Load() == seq+1 {
			return nil // 長い送りの間：確かめ済みの部品なら、受け取りを続ける
		}
		e.mu.Lock()
	}
	known := e.acctKnown && e.acctSeq == seq
	recent := !e.acctTry.IsZero() && e.acctTrySeq == seq && now.Sub(e.acctTry) < accountRetryInterval
	e.mu.Unlock()
	if known || recent {
		return nil
	}
	same, err := n.SameAccount(q)
	if err == nil && !same {
		return newBlocked(errOtherAccount).err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err == nil {
		e.acctKnown, e.acctSeq = true, seq
		e.verified.Store(seq + 1)
	} else {
		e.acctTry, e.acctTrySeq = now, seq // 確かめられないだけ：違うとはみなさない
	}
	return nil
}

// block は、今の部品を、いつもつながらない部品に替えます。別の AWS アカウントの認証情報で、保管庫を読み書きしないためです。
// 同じ PC の中の写しは続けます（REQ-0006-15・POL-0102）。
func (e *Engine) block(why error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	b := blocked{why}
	e.Vault, e.Notices, e.wrapped, e.callNotices = b, b, nil, nil
	e.otherID = e.connID
}

// checkNew は、作り直した部品を使い始める前に、AWS アカウントを確かめます。違えば、つながらない部品に替えます。
// 前に別のアカウントだと分かった設定（wasOther）では、確かめられないときも替えます（同じだと確かめられるまで、読み書きしない）。
// known は同じだと確かめられたか、err は確かめられなかった理由です。
func (c *Connection) checkNew(queue string, wasOther bool) (known bool, err error) {
	if queue == "" || c.Blocked != nil || c.Notices == nil {
		return false, nil
	}
	same, err := c.Notices.SameAccount(queue)
	if err == nil && !same || err != nil && wasOther {
		why := errOtherAccount
		if err != nil {
			why = errOtherUnsure
		}
		b := newBlocked(why)
		c.Vault, c.Notices, c.Blocked = b, b, b.err
	}
	return err == nil && same, err
}

// recheckLimit は、別のアカウントだと分かった後、同じ部品で確かめ直す回数です。認証情報の用意に時間がかかっても確かめ終えられる
// よう、しばらくは作り直しません。過ぎたら、AWS の設定ファイルを読み直すために作り直します。
const recheckLimit = 5

// mayCreate は、キューやトピックを作ってよいかを、AWS アカウントを確かめて返します。確かめられなければ作りません。
func (e *Engine) mayCreate() error {
	q := e.st.Membership.QueueRef
	if q == "" {
		return nil
	}
	same, err := e.notices().SameAccount(q)
	if err != nil {
		return fmt.Errorf("AWS アカウントを確かめられません：%w", err)
	}
	if !same {
		e.acctKnown, e.acctTry = false, time.Time{} // 次の受け取りの前に確かめ直して、つながらない部品に替える
		e.verified.Store(0)
		return fmt.Errorf("この PC のキューとは%wの認証情報です", ErrOtherAccount)
	}
	return nil
}

// polling は、受け取りを始めることを覚え、接続が替わったら終わる合図を返します。もう替わっていれば、すぐに終わる合図です。
func (e *Engine) polling(ctx context.Context, seq uint64) (context.Context, context.CancelFunc) {
	ctx, stop := context.WithCancel(ctx)
	if !e.tryLock() {
		return ctx, stop // 長い送りの間は部品が替わらない
	}
	defer e.mu.Unlock()
	if e.connSeq != seq {
		stop()
	}
	e.stopPoll = stop
	return ctx, stop
}
