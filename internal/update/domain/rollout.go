package domain

import "fmt"

// RolloutState は、入れ替えの進み具合の状態です。
type RolloutState string

// 入れ替えの進み具合の状態。
const (
	Confirming RolloutState = "confirming" // 求める版の印を確かめている
	Running    RolloutState = "running"    // 同期している
	Held       RolloutState = "held"       // 入れ替え待ちで止めている
	Disabled   RolloutState = "disabled"   // 自動アップデートを止めて動いている
	Restarting RolloutState = "restarting" // 実行ファイルを置き換えて起動し直している
	Restarted  RolloutState = "restarted"  // 起動し直しを頼み終えた
)

// HoldCause は、held にしている理由の区分です。
type HoldCause string

// held にしている理由の区分。
const (
	CauseOlder      HoldCause = "older"      // 求める版の印より古い（INV-0502）
	CauseFailed     HoldCause = "failed"     // 入れ替えに失敗した（INV-0508）
	CauseUnreadable HoldCause = "unreadable" // 印の形が知らない新しいもの（INV-0509）
)

// ReplacementFailed は、入れ替えに失敗したイベントです。
type ReplacementFailed struct {
	Version AppVersion // 入れ替えようとした版。「印の版以上のリリースが無い」のときは印の版
	Reason  error
}

// Rollout は、常駐が 1 回動いている間の、自動アップデートの進み具合です。
type Rollout struct {
	state   RolloutState
	cause   HoldCause
	waiting string // confirming で待っている理由
}

// NewRollout は、動き出したときの進み具合（confirming）を作ります。
func NewRollout() *Rollout { return &Rollout{state: Confirming} }

// State は今の状態です。
func (r *Rollout) State() RolloutState { return r.state }

// Cause は、held にしている理由の区分です。
func (r *Rollout) Cause() HoldCause { return r.cause }

// Waiting は、confirming で待っている理由です。
func (r *Rollout) Waiting() string { return r.waiting }

func (r *Rollout) move(command string, to RolloutState, from ...RolloutState) error {
	for _, f := range from {
		if r.state == f {
			r.state = to
			r.waiting = ""
			if to != Held {
				r.cause = ""
			}
			return nil
		}
	}
	return fmt.Errorf("自動アップデートの状態 %s では %s できません", r.state, command)
}

// StartRunning は、比べ終えて同期を始めます。
func (r *Rollout) StartRunning() error { return r.move("start_running", Running, Confirming) }

// KeepConfirming は、理由を添えて確かめを続けます。
func (r *Rollout) KeepConfirming(why string) error {
	if err := r.move("keep_confirming", Confirming, Confirming); err != nil {
		return err
	}
	r.waiting = why
	return nil
}

// StartHeld は、動き出したときの確かめから、止めます。
func (r *Rollout) StartHeld(c HoldCause) error { return r.toHeld("start_held", c, Confirming) }

// StartDisabled は、自動アップデートを止めて動きます（INV-0506）。
func (r *Rollout) StartDisabled() error { return r.move("start_disabled", Disabled, Confirming) }

// Reconfirm は、同期を止めて、印を確かめ直します（INV-0503）。
func (r *Rollout) Reconfirm() error { return r.move("reconfirm", Confirming, Running) }

// CheckRelease は、同期を続けたままリリースの見回りをします。
func (r *Rollout) CheckRelease() error { return r.move("check_release", Running, Running) }

// HoldForMark は、印と比べて止めます。入れ替えの失敗ではありません。
func (r *Rollout) HoldForMark(c HoldCause) error { return r.toHeld("hold_for_mark", c, Running) }

func (r *Rollout) toHeld(command string, c HoldCause, from ...RolloutState) error {
	if err := r.move(command, Held, from...); err != nil {
		return err
	}
	r.cause = c
	return nil
}

// Fail は、入れ替えの失敗を受けて止めます（hold・retry_replace・restart_failed。INV-0508）。
// 「印の版以上のリリースが無い」は、入れ替えようとした版が無いので、印より古いことによる停止のままです。
func (r *Rollout) Fail(v AppVersion, reason error) (ReplacementFailed, error) {
	c := CauseFailed
	if reason == ErrNoRelease {
		c = r.cause
	}
	command := map[RolloutState]string{Held: "retry_replace", Restarting: "restart_failed"}[r.state]
	if command == "" {
		command = "hold"
	}
	if err := r.toHeld(command, c, Running, Held, Restarting); err != nil {
		return ReplacementFailed{}, err
	}
	return ReplacementFailed{Version: v, Reason: reason}, nil
}

// ChangeCause は、held のまま、理由の区分だけを変えます（印が読めるようになって、古いと分かったときなど）。
func (r *Rollout) ChangeCause(c HoldCause) error { return r.toHeld("change_cause", c, Held) }

// Replace は、確かめ終えた実行ファイルに置き換え始めます（INV-0504）。
func (r *Rollout) Replace() error { return r.move("replace", Restarting, Running, Held) }

// ExitForRestart は、起動し直しを頼み終えて、常駐を終えます。
func (r *Rollout) ExitForRestart() error { return r.move("exit_for_restart", Restarted, Restarting) }

// StopsSync は、この状態のあいだ同期を止めるかを返します（INV-0510）。
func (r *Rollout) StopsSync() bool {
	switch r.state {
	case Confirming, Held, Restarting, Restarted:
		return true
	}
	return false
}

// RefuseReason は、利用者のコマンドを断るときに示す理由の文です。
func (r *Rollout) RefuseReason() string {
	if r.state == Confirming {
		if r.waiting == ErrCorruptMark.Error() {
			return r.waiting
		}
		if r.waiting != "" {
			return "求める版の印を確かめている（" + r.waiting + "）"
		}
		return "求める版の印を確かめている"
	}
	if r.state == Held && r.cause == CauseUnreadable {
		return ErrUnknownMarkFormat.Error()
	}
	return "新しい版への入れ替えを待っている"
}

// HoldState は、入れ替え待ちの停止の状態です。
type HoldState string

// 入れ替え待ちの停止の状態。
const (
	HoldHeld     HoldState = "held"
	HoldReleased HoldState = "released"
)

// UpdateHold は、写しへ頼む入れ替え待ちの停止です。Rollout に従います（INV-0510）。
type UpdateHold struct {
	state  HoldState
	reason string // 写しに渡した理由の文
}

// NewUpdateHold は、停止で始めます。
func NewUpdateHold() *UpdateHold { return &UpdateHold{state: HoldHeld} }

// State は今の状態です。
func (h *UpdateHold) State() HoldState { return h.state }

// MarkUnsent は、頼みを写しに伝えられなかったときに、もう一度頼めるようにします。
func (h *UpdateHold) MarkUnsent() {
	h.state = HoldHeld
	h.reason = ""
}

// ObserveSelfHold は、写しが自分で入った停止にそろえます。渡した理由が失われているかもしれないので、もう一度渡させます。
func (h *UpdateHold) ObserveSelfHold() {
	h.state = HoldHeld
	h.reason = ""
}

// RequestHold は、停止を頼む必要があるかを返します。held のまま理由の文だけが変わるときも、頼み直します。
func (h *UpdateHold) RequestHold(reason string) bool {
	if h.state == HoldHeld && h.reason == reason {
		return false
	}
	h.state, h.reason = HoldHeld, reason
	return true
}

// RequestRelease は、停止を解くよう頼む必要があるかを返します。
func (h *UpdateHold) RequestRelease() bool {
	if h.state == HoldReleased {
		return false
	}
	h.state, h.reason = HoldReleased, ""
	return true
}
