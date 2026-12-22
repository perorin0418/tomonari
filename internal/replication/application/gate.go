package application

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// MarkRecheckInterval は、知らせが届かなくても求める版の印を読み直す間隔です（POL-0140）。
const MarkRecheckInterval = 30 * time.Second

// prefixUpdate は、求める版の印の置き場所です。設定ファイル（f/）と項目の記載（e/）の外に置きます（POL-0144）。
const prefixUpdate = "u/"

// 自動アップデート（下流）が使う公開の口の型です（REL-0006）。
type (
	// VersionMark は domain.VersionMark です。
	VersionMark = domain.VersionMark
	// RequiredVersionChanged は domain.RequiredVersionChanged です。
	RequiredVersionChanged = domain.RequiredVersionChanged
)

// MarkChanged は domain.MarkChanged です。
const MarkChanged = domain.MarkChanged

// ErrOffline は domain.ErrOffline です。
var ErrOffline = domain.ErrOffline

// heldError は、入れ替え待ちの停止のあいだにコマンドを断る誤りです。1 行目に理由、2 行目に見方を示します。
type heldError struct{ reason string }

func (e heldError) Error() string {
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

// refuse は、保管庫や置き場所へ書くコマンドを、停止のあいだ断ります（POL-0141）。
// 常駐がつながり直しにまだ気づいていない・動いていない間に、古い版のまま書かないよう、印が最後に読んだものから
// 変わっていないかも確かめます。停止には入りません（解くのは常駐なので）。つながらなければ、保管庫へは書けないので断りません。
func (e *Engine) refuse() error {
	if err := e.st.refuse(); err != nil {
		return err
	}
	if !e.HoldForUpdate || e.Cipher == nil {
		return nil
	}
	m, err := e.fetchMark()
	if errors.Is(err, domain.ErrOffline) {
		return nil
	}
	if err != nil {
		return err
	}
	if !m.SameAs(e.st.Mark) {
		return heldError{domain.DefaultHoldReason}
	}
	return nil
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
	defer done()
	e.st.Gate.Hold(reason)
	return nil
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
	return prefixUpdate + e.Cipher.ObjectName("update", "required-version")
}

func (e *Engine) fetchMark() (domain.VersionMark, error) {
	obj, err := e.Vault.Get(e.markKey())
	if errors.Is(err, domain.ErrNotFound) {
		return domain.VersionMark{Known: true}, nil
	}
	if err != nil {
		return domain.VersionMark{}, err
	}
	m := domain.VersionMark{Known: true, Present: true, Version: obj.Version}
	if b, err := e.Cipher.Open(obj.Data); err == nil {
		m.Data = b
	}
	return m, nil
}

// WriteMark は、最後に読んだ印が base のままなら、求める版の印を書きます（POL-0143）。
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
			e.online = false // つながり直したときに、もう一度確かめられるようにする
		}
	}()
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
		e.markPending = reason
		_ = e.save()
	}
	pending := e.markPending
	if pending != "" && reason == "" && now.Before(e.markRetryAt) {
		return nil, nil // 読めない誤り（権限が無いなど）が続くときは、止めたまま少し待って読み直す
	}
	if pending == "" && (!e.online || !noticed && !e.markAgain && now.Sub(e.lastMarkRead) < MarkRecheckInterval) {
		return nil, nil
	}
	m, err := e.fetchMark()
	switch {
	case errors.Is(err, domain.ErrOffline):
		e.online = false
		if pending == "" {
			return nil, nil
		}
		m = e.st.Mark // つながっていなければ、最後に読んだ印と比べる
	case err != nil:
		e.markRetryAt, e.lastMarkRead = now.Add(10*time.Second), now
		err = fmt.Errorf("求める版の印を読めません：%w", err)
		if pending == "" {
			return nil, err
		}
		// 自分で停止しているので、印を読めていないことを知らせる（読めたら、もう一度イベントを出す）。
		return &domain.RequiredVersionChanged{Reason: pending, HoldNumber: e.st.Gate.Number}, err
	}
	e.lastMarkRead = now
	same := m.SameAs(e.st.Mark)
	e.st.Mark = m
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

func markNoticed(keys []string) bool {
	for _, k := range keys {
		if strings.HasPrefix(k, prefixUpdate) {
			return true
		}
	}
	return false
}
