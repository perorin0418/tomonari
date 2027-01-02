package domain

import (
	"errors"
	"time"
)

// QuitRequestLife は、終了の頼みに常駐が従う長さです。超えた頼みは捨てます。
const QuitRequestLife = 30 * time.Second

// ErrDaemonNotRunning は、常駐が動いていないことを表します。
var ErrDaemonNotRunning = errors.New("常駐が動いていません")

// QuitRequestState は、終了の頼みの状態です。
type QuitRequestState string

// 終了の頼みの状態です。
const (
	QuitAbsent    QuitRequestState = "absent"
	QuitRequested QuitRequestState = "requested"
)

// QuitRequest は、常駐でないプロセスから常駐への、終了の頼みです（At がゼロなら頼みは無い）。
type QuitRequest struct {
	At time.Time `json:"at"`
}

// State は、頼みの状態です。
func (q QuitRequest) State() QuitRequestState {
	if q.At.IsZero() {
		return QuitAbsent
	}
	return QuitRequested
}

// Request は、頼みを残せる形にします。常駐が動いていなければ、残しません（INV-0XFAMDYP）。
func (q *QuitRequest) Request(daemonRunning bool, now time.Time) error {
	if !daemonRunning {
		return ErrDaemonNotRunning
	}
	q.At = now
	return nil
}

// Stale は、従わずに捨てる古い頼みかを返します。
func (q QuitRequest) Stale(now time.Time) bool { return now.Sub(q.At) > QuitRequestLife }

// Take は、頼みに従うために受け取ります。
func (q *QuitRequest) Take() { q.At = time.Time{} }

// Discard は、古い頼みを捨てます。
func (q *QuitRequest) Discard() { q.At = time.Time{} }

// QuitRequestStore は、終了の頼みを PC の中に残す場所です。
type QuitRequestStore interface {
	Load() (QuitRequest, error)
	Save(QuitRequest) error
	Remove() error
}
