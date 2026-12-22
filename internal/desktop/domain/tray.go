package domain

import "fmt"

// TrayState は、トレイの状態です。
type TrayState string

// トレイの状態の種類。
const (
	Starting TrayState = "starting"
	Running  TrayState = "running"
	Exited   TrayState = "exited"
)

// Tray は、1 台の PC に 1 つだけ出すトレイです（INV-0303〜0305）。
type Tray struct {
	state  TrayState
	health SyncHealth
}

// NewTray は、これから始めるトレイを作ります。
func NewTray() *Tray { return &Tray{state: Starting} }

// State は今の状態です。
func (t *Tray) State() TrayState { return t.state }

// Icon は、今出しているアイコンです。
func (t *Tray) Icon() TrayIcon { return t.health.Icon() }

// Health は、いちばん新しい同期の様子です。
func (t *Tray) Health() SyncHealth { return t.health }

func (t *Tray) move(command string, from, to TrayState) error {
	if t.state != from {
		return fmt.Errorf("トレイの状態 %s では %s できません", t.state, command)
	}
	t.state = to
	return nil
}

// Start は、常駐のロックが取れたので、今の同期の様子でアイコンを出し始めます（INV-0303・INV-0304）。
func (t *Tray) Start(h SyncHealth) error {
	if err := t.move("start", Starting, Running); err != nil {
		return err
	}
	t.health = h
	return nil
}

// ExitForOtherDaemon は、常駐がもう動いているので、アイコンを出さずに終わります。
func (t *Tray) ExitForOtherDaemon() error {
	return t.move("exit_for_other_daemon", Starting, Exited)
}

// Observe は、変わった同期の様子を受け、アイコンを決め直します。動いていなければ何もしません。
func (t *Tray) Observe(h SyncHealth) (changed bool) {
	if t.state != Running {
		return false
	}
	changed = h.Icon() != t.health.Icon() || h.Title() != t.health.Title() // 同じアイコンでも、吹き出しの文が変われば出し直す
	t.health = h
	return changed
}

// Quit は、同期が止まったので終わります。
func (t *Tray) Quit() error { return t.move("quit", Running, Exited) }
