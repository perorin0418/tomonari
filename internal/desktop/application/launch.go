package application

import "github.com/perorin0418/tomonari/internal/desktop/domain"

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
// ロックが取れたときだけ、放す部品を返します。
func (t *Tray) Claim(hold func() (release func(), err error), print func(string)) (release func(), ok bool) {
	release, err := hold()
	if err == nil {
		return release, true
	}
	t.mu.Lock()
	t.report(t.state().ExitForOtherDaemon())
	t.mu.Unlock()
	TellAlready(t.Notify, print)
	return nil, false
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
