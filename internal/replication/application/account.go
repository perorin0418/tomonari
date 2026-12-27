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

// accountRetryInterval は、AWS アカウントを確かめられなかったときに、もう一度確かめるまでの間隔です。
const accountRetryInterval = time.Minute

// settingsUnread は、保管庫の設定のファイルを読めなかったことです。
type settingsUnread struct{ error }

func (s settingsUnread) Unwrap() error { return s.error }

// blocked は、AWS の部品を作れなかったときの保管庫と知らせです。いつも、つながらない誤りに理由を添えて返します。
type blocked struct{ err error }

func newBlocked(why error) blocked {
	return blocked{fmt.Errorf("%w：%w", domain.ErrOffline, notReady{why})}
}

// IsBlocked は、AWS の部品を作れなかった誤りかを返します。常駐は、この誤りでも動き続けて、やり直します。
func IsBlocked(err error) bool {
	var why notReady
	return errors.Is(err, domain.ErrOffline) && errors.As(err, &why)
}

func (b blocked) Get(string) (domain.VaultObject, error) { return domain.VaultObject{}, b.err }
func (b blocked) Put(string, []byte, domain.PutOptions) (string, error) {
	return "", b.err
}
func (b blocked) Delete(string) error                             { return b.err }
func (b blocked) List(string) ([]string, error)                   { return nil, b.err }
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
	return Received{Done: true, Keys: keys, Err: err, seq: seq}
}

func (e *Engine) checkAccount(n domain.Notices, q string, seq uint64) error {
	now := e.Clock.Now()
	e.mu.Lock()
	known := e.acctKnown && e.acctSeq == seq
	recent := !e.acctTry.IsZero() && e.acctTrySeq == seq && now.Sub(e.acctTry) < accountRetryInterval
	e.mu.Unlock()
	if known || recent {
		return nil
	}
	same, err := n.SameAccount(q)
	if err == nil && !same {
		return newBlocked(errors.New("AWS の認証情報が、この PC のキューとは" + ErrOtherAccount.Error() + "のものです。保管庫の設定で、正しい AWS のプロファイル名を指定してください")).err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err == nil {
		e.acctKnown, e.acctSeq = true, seq
	} else {
		e.acctTry, e.acctTrySeq = now, seq // 確かめられないだけ：違うとはみなさない
	}
	return nil
}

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
		return fmt.Errorf("この PC のキューとは%wの認証情報です", ErrOtherAccount)
	}
	return nil
}

// polling は、受け取りを始めることを覚え、接続が替わったら終わる合図を返します。もう替わっていれば、すぐに終わる合図です。
func (e *Engine) polling(ctx context.Context, seq uint64) (context.Context, context.CancelFunc) {
	ctx, stop := context.WithCancel(ctx)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.connSeq != seq {
		stop()
	}
	e.stopPoll = stop
	return ctx, stop
}
