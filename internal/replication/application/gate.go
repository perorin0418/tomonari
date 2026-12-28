package application

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// MarkRecheckInterval は、知らせが届かなくても求める版の印を読み直す間隔です（POL-0140）。
const MarkRecheckInterval = 30 * time.Second

// RemovedCheckInterval は、知らせが届かなくても、ほかの PC から外されていないかを確かめる間隔です（INV-0121）。
const RemovedCheckInterval = 30 * time.Second

// MarkFailLimit は、印を読み出せない誤りがこれだけ続いたら、停止に入る長さです（POL-0140・REQ-0007-15）。
const MarkFailLimit = 20 * time.Second

// markStaleLimit は、読み出せない誤りが出ているとき、最後に読み出せてからこれだけたっていたら停止に入る長さです。
// 長いコマンドを待っていた間の失敗は見回りから見えないので、誤りの続いた長さだけでは 1 分に収まりません。
const markStaleLimit = MarkRecheckInterval + MarkFailLimit

const (
	markRetryInterval = 10 * time.Second // 読み出せないあいだに読み直す間隔
	markReadTimeout   = 5 * time.Second  // 印の 1 回の読み取りを打ち切る長さ
	markWriteTimeout  = 10 * time.Second // 印を書く間は見回りが待つので、短く打ち切る
)

// prefixUpdate は、求める版の印の置き場所です。設定ファイル（f/）と項目の記載（e/）の外に置きます（INV-0146）。
const prefixUpdate = "u/"

// 自動アップデート（下流）が使う公開の口の型です（REL-0006）。
type (
	// VersionMark は domain.VersionMark です。
	VersionMark = domain.VersionMark
	// SyncHealth・Passphrase・ItemName は、desktop が受け取り、渡す値です（REL-0005）。
	SyncHealth = domain.SyncHealth
	Passphrase = domain.Passphrase
	ItemName   = domain.ItemName
	// SyncHealthChanged は、同期の様子の印のどれかが変わったことを知らせる公開のイベントです。
	SyncHealthChanged = domain.SyncHealthChanged
	// RequiredVersionChanged は domain.RequiredVersionChanged です。
	RequiredVersionChanged = domain.RequiredVersionChanged
)

// MarkChanged は domain.MarkChanged です。
const MarkChanged = domain.MarkChanged

// ErrOffline は domain.ErrOffline です。
var ErrOffline = domain.ErrOffline

// heldError は、入れ替え待ちの停止のあいだにコマンドを断る誤りです。1 行目に理由、2 行目に見方を示します。
type heldError struct{ reason, hint string }

func (e heldError) Error() string {
	if e.hint != "" {
		return e.reason + "\n" + e.hint
	}
	return e.reason + "\ntomonari status で、詳しい様子を見られます"
}
func (e heldError) Unwrap() error { return domain.ErrHeld }

// RefuseIfHeld は、PC の中の状態を見て、入れ替え待ちの停止のあいだなら理由を付けて断ります（POL-0141）。
// 保管庫の設定がまだ無くても使える、項目の足し外しのコマンドのための口です。
func RefuseIfHeld(store StateStore) error {
	st, err := store.Load()
	if err != nil {
		return err
	}
	return st.refuse()
}

func (s *State) refuse() error {
	if s.Membership.State == domain.Joined && s.Gate.Held {
		return heldError{reason: s.Gate.Why()}
	}
	return nil
}

// holdHint は、求める版の印を確かめ終えていないときに、断る理由に添える見方です。
const holdHint = "常駐（tomonari daemon）が確かめ終えて同期を始めると使えます。常駐の様子は tomonari status で見られます"

// refuse は、保管庫や置き場所へ書くコマンドを、停止のあいだ断ります（POL-0141）。
// 常駐がつながり直しにまだ気づいていない・動いていない間に、古い版のまま書かないよう、印が最後に読んだものから
// 変わっていないかも確かめます。停止には入りません（解くのは常駐なので）。つながらなければ、保管庫へは書けないので断りません。
// つながるのに読み出せない・応答が無いときは、古い版のまま書くほうだけが通ることがあるので、断ります（REQ-0007-16）。
func (e *Engine) refuse() error {
	if err := e.st.refuse(); err != nil {
		return err
	}
	if e.Cipher == nil {
		return domain.ErrNotVerified
	}
	if !e.HoldForUpdate {
		return nil
	}
	if e.st.MarkUnsettled {
		return heldError{domain.DefaultHoldReason, holdHint} // 常駐が新しい印を読んで、まだ比べ終えていない
	}
	m, err := e.fetchMark()
	switch {
	case errors.Is(err, domain.ErrNoAnswer):
		return errors.New("求める版の印の読み取りに、保管庫の応答が無いので、何も変えずにやめました。少し待ってから、もう一度打ってください")
	case errors.Is(err, domain.ErrOffline):
		e.goOffline()
		return nil
	case err != nil:
		return fmt.Errorf("求める版の印を保管庫から読み出せないので、何も変えずにやめました：%w", err)
	case !m.SameAs(e.st.Mark):
		return heldError{domain.DefaultHoldReason, holdHint}
	}
	e.guard(false) // 書き終えるまでの間に印が変わったら、打ち切る（REQ-0007-17）
	return nil
}

// cutShort は、コマンドの途中で、版の確かめのためにやり取りを打ち切ったときに断る誤りです。
func cutShort() error {
	return heldError{domain.DefaultHoldReason, "途中で保管庫とのやり取りをやめました。送っていない変更は残っています。常駐（tomonari daemon）が確かめ終えてから、もう一度打ってください"}
}

// Gate は、今の停止の様子です（試験で見る）。
func (e *Engine) Gate() domain.SyncGate {
	if done, err := e.begin(); err == nil {
		defer done()
	} else if e.st == nil {
		e.st = NewState()
	}
	return e.st.Gate
}

// Mark は、最後に読んだ求める版の印です（試験で見る。update にはイベントで渡す）。
func (e *Engine) Mark() domain.VersionMark {
	if done, err := e.begin(); err == nil {
		defer done()
	} else if e.st == nil {
		e.st = NewState()
	}
	return e.st.Mark
}

// RequestHold は、入れ替え待ちの停止を頼みます。reason は、利用者のコマンドを断る理由の文です（REL-0006 の公開の口）。
func (e *Engine) RequestHold(reason string) error {
	done, err := e.begin()
	if err != nil {
		return err
	}
	e.st.Gate.Hold(reason)
	done()
	e.waitWork()
	return nil
}

// workWaitLimit は、打ち切った中のファイルの送り受けが済むのを待つ長さの上限です。
const workWaitLimit = 30 * time.Second

// waitWork は、打ち切った中のファイルの送り受けが済むのを待ちます。済んでから、止まったと返すためです（POL-0155）。
func (e *Engine) waitWork() {
	for end := time.Now().Add(workWaitLimit); e.working.Load() && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	if e.WorkLock == nil {
		return
	}
	free := make(chan struct{})
	go func() { // 別のプロセス（常駐か端末）の送り受けは、状態を読み直したときに打ち切られる
		defer close(free)
		if unlock, err := e.WorkLock(); err == nil {
			unlock()
		}
	}()
	select {
	case <-free:
	case <-time.After(workWaitLimit):
	}
}

// RequestRelease は、停止を解くよう頼みます。number は、最後に受けた RequiredVersionChanged の番号です（REL-0006 の公開の口）。
func (e *Engine) RequestRelease(number uint64) error {
	done, err := e.begin()
	if err != nil {
		return err
	}
	defer done()
	wasHeld := e.st.Gate.Held
	if e.st.Gate.Release(number) && wasHeld {
		// 止めている間の変更と知らせは、突き合わせで拾う（POL-0141）。
		e.needFull, e.lastFullTry = true, time.Time{}
		e.lastLocalPoll = time.Time{}
	}
	return nil
}

func (e *Engine) markKey() string {
	return prefixUpdate + e.objectName("update", "required-version")
}

func (e *Engine) fetchMark() (domain.VersionMark, error) {
	return readMark(context.Background(), e.Vault, e.Cipher, e.markKey())
}

// readMark は、印を読みます。長く待たないよう、5 秒で打ち切ります。
func readMark(ctx context.Context, v domain.Vault, c domain.Cipher, key string) (domain.VersionMark, error) {
	if iv, ok := v.(domain.InterruptibleVault); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, markReadTimeout)
		defer cancel()
		v = iv.WithContext(ctx)
	}
	obj, err := v.Get(key)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.VersionMark{Known: true}, nil
	}
	if err != nil {
		return domain.VersionMark{}, err
	}
	m := domain.VersionMark{Known: true, Present: true, Version: obj.Version}
	if b, err := c.Open(obj.Data); err == nil {
		m.Data = b
	}
	return m, nil
}

// WriteMark は、最後に読んだ印が base のままなら、求める版の印を書きます（INV-0145）。
// 変わっていたら書かずに、読み直した印を written=false で返します。中身は見ません。
func (e *Engine) WriteMark(data []byte, base domain.VersionMark) (now domain.VersionMark, written bool, err error) {
	done, err := e.begin()
	if err != nil {
		return base, false, err
	}
	defer done()
	if e.st.Membership.State != domain.Joined {
		return base, false, ErrNotJoined
	}
	if e.Cipher == nil {
		return base, false, domain.ErrNotVerified // 鍵を確かめるまで何も書かない（POL-0104）
	}
	defer func() {
		if errors.Is(err, domain.ErrOffline) {
			e.wentOffline(err) // つながり直したときに、もう一度確かめられるようにする
		}
	}()
	if iv, ok := e.Vault.(domain.InterruptibleVault); ok {
		ctx, cancel := context.WithTimeout(context.Background(), markWriteTimeout)
		defer cancel()
		e.Vault = iv.WithContext(ctx)
		defer func() { e.Vault = iv }()
	}
	e.removedCheck = false
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return base, false, err
	}
	opt, err := base.WriteCondition()
	if err != nil {
		return base, false, err
	}
	sealed, err := e.Cipher.Seal(data)
	if err != nil {
		return base, false, err
	}
	ver, err := e.Vault.Put(e.markKey(), sealed, opt)
	if errors.Is(err, domain.ErrPrecondition) {
		m, ferr := e.fetchMark()
		if ferr != nil {
			return base, false, ferr
		}
		// 返した印が、行き違いのイベントで捨てられても気づけるよう、次の見回りでもう一度イベントを出す。
		e.st.Mark, e.markAgain = m, true
		e.st.MarkUnsettled = e.OnMark != nil // 比べ終えるまでのコマンドは断る。次の見回りのイベントの後に下ろす
		return m, false, nil
	}
	if err != nil {
		return base, false, err
	}
	e.st.Mark = domain.VersionMark{Known: true, Present: true, Data: append([]byte(nil), data...), Version: ver}
	return e.st.Mark, true, nil
}

// watchMark は、見回りの初めに、停止に入るかと求める版の印を見ます（POL-0140・POL-0142）。
// reason が空でなければ、停止に入ってから印を読み、印が同じでもイベントを返します。
func (e *Engine) watchMark(reason domain.MarkReason, noticed bool) (*domain.RequiredVersionChanged, error) {
	now := e.Clock.Now()
	if reason != "" {
		e.st.Gate.SelfHold()
		e.markPending, e.markFailSince = reason, time.Time{}
		_ = e.save()
	}
	pending := e.markPending
	if pending != "" && reason == "" && now.Before(e.markRetryAt) {
		return nil, nil // 読み出せない誤り（権限が無いなど）が続くときは、少し待って読み直す
	}
	if pending == "" && e.markFound == nil && (!e.online || !noticed && !e.markAgain && now.Sub(e.lastMarkRead) < e.markWait()) {
		return nil, nil
	}
	m, err := e.fetchMark()
	last, found := e.st.Mark, e.markFound
	if found != nil {
		last = *found
	}
	if err != nil && found != nil && pending == "" {
		// 見張りが見つけた、変わった印を読み直せない：見つけた印で比べさせる。
		if errors.Is(err, domain.ErrOffline) {
			e.wentOffline(err)
		}
		m, err = last, nil
	} else if err == nil {
		e.lastMarkOK = now
	}
	if pending == "" && e.cutWork != nil && errors.Is(err, domain.ErrNoAnswer) {
		// 中のファイルの送り受けが回線をふさいでいるときは、1 回応答が無いだけで切れたとみなさない（REQ-0007-17）。
		if e.markFailSince.IsZero() {
			e.markFailSince = now
		}
		if at := e.Clock.Now(); at.Sub(e.markFailSince) < MarkFailLimit && (e.lastMarkOK.IsZero() || at.Sub(e.lastMarkOK) < markStaleLimit) {
			e.lastMarkRead = now
			return nil, nil
		}
	}
	switch {
	case errors.Is(err, domain.ErrOffline) && !(pending != "" && errors.Is(err, domain.ErrNoAnswer)):
		e.wentOffline(err)
		e.markFailSince = time.Time{}
		if pending == "" {
			return nil, nil
		}
		m = last // つながっていなければ、最後に読んだ印と比べる
	case err != nil:
		err = fmt.Errorf("求める版の印を保管庫から読み出せません：%w", err)
		if pending == "" {
			if e.markFailSince.IsZero() {
				e.markFailSince = now
			}
			at := e.Clock.Now()
			if at.Sub(e.markFailSince) < MarkFailLimit && (e.lastMarkOK.IsZero() || at.Sub(e.lastMarkOK) < markStaleLimit) {
				e.lastMarkRead = now
				return nil, err // 一時的な誤りでは止めない
			}
			e.holdUnreadable()
			pending = e.markPending
		}
		e.markRetryAt, e.lastMarkRead = now.Add(markRetryInterval), now
		// 自分で停止しているので、印を読み出せていないことを知らせる（読み出せたら、もう一度イベントを出す）。
		return &domain.RequiredVersionChanged{ReadFailed: true, Reason: pending, HoldNumber: e.st.Gate.Number}, err
	}
	e.lastMarkRead, e.markFailSince = now, time.Time{}
	same := m.SameAs(e.st.Mark)
	e.st.Mark, e.markFound = m, nil
	e.markPending = ""
	if pending == "" {
		if same && !e.markAgain {
			return nil, nil
		}
		pending = domain.MarkChanged
	}
	e.markAgain = false
	return &domain.RequiredVersionChanged{Mark: m, Reason: pending, HoldNumber: e.st.Gate.Number}, nil
}

// markWait は、前の読み取りから次に印を読むまでの間隔です。
func (e *Engine) markWait() time.Duration {
	if e.markFailSince.IsZero() {
		return MarkRecheckInterval
	}
	if !e.lastMarkOK.IsZero() {
		// 直近に読み出せてから markStaleLimit になる時刻には、10 秒を待たずに読み直して、止めるかを決める。
		if left := e.lastMarkOK.Add(markStaleLimit).Sub(e.lastMarkRead); left > 0 && left < markRetryInterval {
			return left
		}
	}
	return markRetryInterval
}

// holdUnreadable は、印を読み出せない誤りが続いたときに、自分で停止に入ります（POL-0142）。
// 次に読み出せるまで markPending が残るので、停止を解かれても（自動アップデートを止めた PC）、入り直しません。
func (e *Engine) holdUnreadable() {
	e.st.Gate.SelfHold()
	e.seenHold = e.st.Gate.Number
	e.markPending, e.markFailSince, e.markRetryAt = domain.MarkUnreadable, time.Time{}, time.Time{}
	_ = e.save()
}

func markNoticed(keys []string) bool {
	for _, k := range keys {
		if strings.HasPrefix(k, prefixUpdate) {
			return true
		}
	}
	return false
}
