package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	dapp "github.com/perorin0418/tomonari/internal/desktop/application"
	dinfra "github.com/perorin0418/tomonari/internal/desktop/infrastructure"
	dpres "github.com/perorin0418/tomonari/internal/desktop/presentation"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	uapp "github.com/perorin0418/tomonari/internal/update/application"
)

// trayAvailable は、トレイを出せる OS かです。
const trayAvailable = true

func ownConsole() bool { return dinfra.OwnConsole() }

// daemon は、タスクトレイのアイコンと画面を付けた常駐です。
func (a *app) daemon(noUpdate bool, wait time.Duration) error {
	if dinfra.OwnConsole() {
		dinfra.FreeConsole() // エクスプローラーかログイン時のタスクから開いた：黒い端末の窓を残さない
	}
	logger, closeLog := a.openLog()
	defer closeLog()
	onError := func(err error) { logger.Println(err) }
	desk := &dapp.Desk{Engine: a.engine, Vault: a.vault, Items: a.list, Hostname: os.Hostname, OpenFile: dinfra.OpenFile, PickFile: dinfra.PickFile, PickFolder: dinfra.PickFolder, LogPath: a.paths.Log()}
	icon := dinfra.NewTrayIcon()
	tray := &dapp.Tray{
		Desk: desk, Icon: icon, OnErr: onError,
		Window: dinfra.NewWindow(a.paths.WebView(), dpres.Serve, desk.Handle, onError),
		Notify: rinfra.DesktopNotifier{}.Notify,
	}
	tell := tray.Notify
	tray.Notify = func(title, body string) error {
		done, err := rinfra.StartNotice(title, body)
		if tray.State() == "exited" {
			<-done // 2 つ目はすぐに終わるので、知らせを出し終えるまで待つ
		}
		return err
	}
	release, err := tray.Claim(func() (func(), error) { return a.lock.Hold(wait) }, func(s string) { fmt.Fprintln(os.Stderr, "tomonari:", s) })
	if release == nil {
		return err // もう動いているときは nil
	}
	defer release()
	tray.Notify = tell

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s, err := a.service(ctx, noUpdate, true, logger)
	if err != nil {
		onError(err)
		return err
	}
	desk.Update = func() uapp.Status { return s.up.Status() }
	a.engine.OnHealth = tray.OnHealth

	ended := make(chan struct{})
	var result error
	icon.Run(tray, func() {
		if err := tray.Start(); err != nil {
			onError(err)
		}
		go func() {
			result = s.run(ctx)
			close(ended)
			tray.Quit(func() {}) // 起動し直すときも、アイコンを消してから終わる
		}()
	}, func() {
		tray.Quit(func() { stop(); <-ended })
	})
	select {
	case <-ended:
	case <-time.After(time.Second):
	}
	return result
}
