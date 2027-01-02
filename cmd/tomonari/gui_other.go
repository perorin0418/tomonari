//go:build !windows

package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"net"
	"os"
	"os/signal"
	"syscall"

	dapp "github.com/perorin0418/tomonari/internal/desktop/application"
	dinfra "github.com/perorin0418/tomonari/internal/desktop/infrastructure"
	dpres "github.com/perorin0418/tomonari/internal/desktop/presentation"
	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	uapp "github.com/perorin0418/tomonari/internal/update/application"
	uinfra "github.com/perorin0418/tomonari/internal/update/infrastructure"
)

// logLines は、ブラウザーの画面に見せる、ログの末尾の行数です。
const logLines = 1000

// guiServe は、ブラウザーの画面を一時的に配ります（REQ-0XFB3YT0-01）。常駐のロックは取らず、自動起動にも触れません。
func guiServe(args []string) error {
	port, err := dpres.ParsePort(args)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) { // nohup で動かしたときは、端末を閉じても終わらない
		signals = append(signals, syscall.SIGHUP)
	}
	ctx, stop := signal.NotifyContext(context.Background(), signals...)
	defer stop()
	return serveGUI(ctx, port, os.Stdout)
}

// serveGUI は、部品を組み立てて、ctx が終わるか実行ファイルが入れ替わるまで、画面を配ります。
func serveGUI(ctx context.Context, port int, out io.Writer) error {
	a, err := build()
	if err != nil {
		return err
	}
	return a.serveGUI(ctx, port, out)
}

func (a *app) serveGUI(ctx context.Context, port int, out io.Writer) error {
	// 実行ファイルの中身と場所は、置き換わる前の今、求めておく。
	const self = "/proc/self/exe"
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	hostname, err := os.Hostname()
	if err != nil {
		return err
	}
	console := dapp.NewConsole(a.browserDesk(), uinfra.NewExecutable(self, uinfra.LaunchPath(os.Args[0], self, exe)), out)
	return dpres.Server{Port: port, Hostname: hostname, Addresses: lanAddresses()}.Serve(ctx, console, out)
}

// browserDesk は、ブラウザーの画面の操作の口を組み立てます。状態と一覧は、何も書かない読み取りの口で読みます。
func (a *app) browserDesk() *dapp.Desk {
	return &dapp.Desk{
		Engine: a.engine, Vault: a.vault, Items: a.list, Hostname: os.Hostname, LogPath: a.paths.Log(),
		Update: func() uapp.Status {
			s, err := uapp.ReadStatus(uinfra.MemoryFile{Path: a.paths.Update()}, a.lock.Alive, version)
			if err != nil {
				return uapp.Status{Version: version, Reason: "自動アップデートの状態を読めません：" + err.Error()}
			}
			return s
		},
		Browser: &dapp.Browser{
			Observe: a.engine.NewObserver(rapp.ObserverConfig{
				Store: &rinfra.StateFile{Path: a.paths.State()}, Link: rinfra.LinkFile{Path: a.paths.Link()},
				Alive: a.lock.Alive, Items: a.list.PeekSync, BadEntries: a.list.PeekHasBadEntry,
			}),
			Quit: (&rapp.Quitter{Store: rinfra.QuitFile{Path: a.paths.Quit()}, Alive: a.lock.Alive}).Request,
			Log:  func() (string, error) { return dinfra.Tail(a.paths.Log(), logLines) },
		},
	}
}

// lanAddresses は、この PC の LAN の IPv4 アドレスです。
func lanAddresses() []string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var out []string
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsGlobalUnicast() {
			out = append(out, n.IP.String())
		}
	}
	return out
}
