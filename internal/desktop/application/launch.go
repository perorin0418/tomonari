package application

import (
	"errors"

	"github.com/perorin0418/tomonari/internal/desktop/domain"
	rapp "github.com/perorin0418/tomonari/internal/replication/application"
)

// Launch は、実行ファイルが開かれたときに何をするかです。
type Launch string

// 開かれ方。
const (
	LaunchUsage   Launch = "usage"   // 使い方を示す
	LaunchDaemon  Launch = "daemon"  // 常駐とトレイを始める
	LaunchCommand Launch = "command" // 端末のコマンドを行う
)

// LaunchOf は、引数と、自分だけの端末の窓で開かれたか（エクスプローラーから開いた）から、何をするかを決めます
// （AC-0010-05・AC-0010-06）。tray は、トレイを出せる OS（Windows）かです。
func LaunchOf(args []string, ownConsole, tray bool) Launch {
	switch {
	case len(args) > 0 && args[0] == "daemon":
		return LaunchDaemon
	case len(args) > 0:
		return LaunchCommand
	case ownConsole && tray:
		return LaunchDaemon
	}
	return LaunchUsage
}

// Claim は、常駐のロックを取ります。取れなければ、すでに動いていることをデスクトップの知らせと端末に示します（INV-0303）。
// ロックが取れたときだけ、放す部品を返します。ロックのファイルを作れないなど、ほかの理由で始められないときは、その理由を
// 示して誤りを返します（動いていない常駐を、動いていると言わないため）。
func (t *Tray) Claim(hold func() (release func(), err error), print func(string)) (release func(), err error) {
	release, err = hold()
	if err == nil {
		return release, nil
	}
	t.mu.Lock()
	t.report(t.state().ExitForOtherDaemon())
	t.mu.Unlock()
	if errors.Is(err, rapp.ErrDaemonRunning) {
		TellAlready(t.Notify, print)
		return nil, nil
	}
	t.report(err)
	t.report(t.Notify("tomonari を始められません", err.Error()))
	return nil, err
}

// TellAlready は、常駐がすでに動いていることを知らせます。
func TellAlready(notify Notifier, print func(string)) {
	print(AlreadyTitle + "。" + AlreadyBody)
	_ = notify(AlreadyTitle, AlreadyBody)
}

// State は、トレイの状態です。
func (t *Tray) State() domain.TrayState {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state().State()
}
