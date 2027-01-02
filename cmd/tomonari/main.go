// tomonari は、Claude Code などの設定ファイルを、同じ PC の中の置き場所どうしと、別の PC との間で同期するコマンドです。
// Windows では、常駐がタスクトレイのアイコンと画面を兼ねます。
// 各コンテキストの部品を組み立てるだけで、業務の規則は持ちません。
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"golang.org/x/term"

	dapp "github.com/perorin0418/tomonari/internal/desktop/application"
	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rdomain "github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	rpres "github.com/perorin0418/tomonari/internal/replication/presentation"
	ssapp "github.com/perorin0418/tomonari/internal/syncset/application"
	ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"
	ssinfra "github.com/perorin0418/tomonari/internal/syncset/infrastructure"
	sspres "github.com/perorin0418/tomonari/internal/syncset/presentation"
	uapp "github.com/perorin0418/tomonari/internal/update/application"
	udomain "github.com/perorin0418/tomonari/internal/update/domain"
	uinfra "github.com/perorin0418/tomonari/internal/update/infrastructure"
	upres "github.com/perorin0418/tomonari/internal/update/presentation"
)

// version は、この実行ファイルの版です。リリースを作る仕組みが -ldflags "-X main.version=v1.2.3" で埋め込みます。
// 埋め込まずに作った版は、タグの無い開発用の版（どのリリースよりも古い）として扱います。
var version = "dev"

const usage = `tomonari — 設定ファイルを、同じ PC の中と、別の PC との間で同期します

Windows では、tomonari.exe を開くとタスクトレイにアイコンが出て、下の操作をすべて画面からできます。

最初の設定（PC ごとに 1 回）:
  tomonari setup --bucket <S3 のバケット> --region <リージョン> [--profile <AWS のプロファイル名>]
                                                 合言葉を入れて保管庫を使えるようにする
  tomonari join [--name <PC の名前>]                              この PC を同期に加える（既定はホスト名）

同期の一覧:
  tomonari item add <名前> [<置き場所>...]       項目を足す（名前は英数字と - _ . の 1〜100 文字）
  tomonari item add --folder <名前> [<置き場所>...] [--exclude <指定>]...
                                                 フォルダーを丸ごと同期する項目を足す（--exclude は同期しないファイル）
  tomonari item set-location <名前> <絶対パス>   この PC での置き場所を指定する
  tomonari item unset-location <名前> <絶対パス> この PC での置き場所の指定を外す
  tomonari item remove <名前>                    項目を一覧から外す（ファイルは残る）
  tomonari item list                              一覧を見る
  tomonari item delete [--yes] [--] <名前> [<中のパス>...]
                                                  項目の設定ファイルを全 PC から消す（確かめてから。項目は一覧に残る）
                                                  フォルダーの項目は、中のパスを書けばそのファイル（サブフォルダーなら
                                                  その下のすべて）を、書かなければ中のすべてを消す（フォルダーは残る）

同期しないファイル（除外。フォルダーの項目だけ。すべての PC で共通）:
  tomonari item exclude <名前> <指定>... [--yes]  除外を足す（同期をやめるファイルの数を確かめてから）
  tomonari item unexclude <名前> <指定>...        除外を外す
  tomonari item discard-exclude <名前> <記載の名前> [--yes]
                                                  読めなくなった除外の記載を捨てる（名前は tomonari status に出る）
      '*.log'        名前が .log で終わるもの（どの深さでも）
      'projects/'    projects という名前のフォルダーの中すべて（どの深さでも）
      'projects/**'  いちばん上の projects の中だけ

どちらの中身を使うか選ぶ（この PC のファイルが、共有の中身と違うとき）:
  tomonari pending [<名前>]                       選ぶのを待っている項目と違いを見る
  tomonari choose <名前> --local <置き場所>       この PC の中身を使う
  tomonari choose <名前> --shared                 共有の中身を使う
  tomonari start-now <名前> <置き場所> [--yes]    ほかの PC が最初に送り終えるのを待たずに、比べ始める

戻す（消したか上書きされてから 30 日以内の中身）:
  tomonari versions <名前> [--path <中のパス>]    戻せる版の一覧を見る（--path はフォルダーの項目だけ）
  tomonari restore <名前> [--version <版>]        戻す（ファイルの項目で消したものは、版を選ばなくても戻せる）
  tomonari restore <名前> --version <版> --together [--yes]
                                                  フォルダーの項目で、一緒に消したものもまとめて戻す

PC:
  tomonari status [--all]                         状態を見る（--all は、対象外のファイルをすべて出す）
  tomonari devices                                加わっている PC の一覧
  tomonari remove-device <PC の名前>              別の PC の参加をやめさせる
  tomonari leave [--yes]                          この PC の参加をやめる
  tomonari daemon [--no-auto-update]              常駐する（Windows ではトレイも出る。join で自動起動に登録されます）
                                                  --no-auto-update は、自動アップデートだけを止めます（同期は続けます）
  tomonari gui-serve [--port <番号>]              ブラウザーで操作する画面を一時的に配る（Linux だけ。Ctrl+C で終了）
  tomonari version                                この実行ファイルの版を見る

AWS の認証情報は、環境変数か AWS のプロファイルから読みます（tomonari のファイルには書きません）。
`

func main() {
	if err := start(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "tomonari:", err)
		os.Exit(1)
	}
}

func start(args []string) error {
	if dapp.LaunchOf(args, ownConsole(), trayAvailable) == dapp.LaunchDaemon && len(args) == 0 {
		a, err := build() // エクスプローラーから開いた
		if err != nil {
			return err
		}
		_ = a.vault.Attach() // できない理由は、常駐が「つながっていない」に出す
		return a.daemon(false, openWait)
	}
	return run(args)
}

type app struct {
	paths   rinfra.Paths
	list    *ssapp.Service
	engine  *rapp.Engine
	vault   *rapp.VaultSetup
	lock    rinfra.DaemonLock
	blocked bool // AWS の部品を作れなかった
}

func build() (*app, error) {
	paths, err := rinfra.DefaultPaths()
	if err != nil {
		return nil, err
	}
	a := &app{paths: paths, lock: rinfra.DaemonLock{Path: paths.DaemonLock()}}
	onError := func(err error) { fmt.Fprintln(os.Stderr, "tomonari:", err) }
	a.list = &ssapp.Service{
		Entries:   ssinfra.EntryDir{Dir: paths.Entries()},
		Locations: ssinfra.LocationFile{Path: paths.Locations(), Folders: paths.Folders()},
		Notifier:  rinfra.DesktopNotifier{},
		Memory:    ssinfra.NotifiedFile{Path: paths.Notified()},
		Excludes:  ssinfra.ExcludeDirs(paths.Excludes()),
		Kinds:     ssinfra.KindFile{Path: paths.Kinds()},
		IsFile:    ssinfra.IsFile,
		Own:       []string{paths.Dir},
		RealPath:  ssinfra.RealPath,
		Platform:  platform(),
		Tray:      trayAvailable,
		Lock:      rinfra.FileLock(paths.Lock()),
		Refuse:    func() error { return rapp.RefuseIfHeld(&rinfra.StateFile{Path: paths.State()}) },
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	a.engine = &rapp.Engine{
		FS: rinfra.OSFS{Home: paths.Dir}, Clock: realClock{},
		Store: &rinfra.StateFile{Path: paths.State()}, Lock: rinfra.FileLock(paths.Lock()), WorkLock: rinfra.FileLock(paths.WorkLock()),
		EntryDir: filepath.ToSlash(paths.Entries()), ExcludeDir: filepath.ToSlash(paths.Excludes()), Autostart: autostart(exe),
		HoldForUpdate: true, // 加えた直後は、常駐が求める版の印を確かめるまで停止して始める
		DaemonRunning: a.lock.Alive,
		Events:        rapp.NoticeSender{Notify: rinfra.DesktopNotifier{}.Notify, OnError: onError, Tray: trayAvailable},
		Items: func() ([]rdomain.SyncItem, error) {
			items, _, err := a.list.Reload()
			return items, err
		},
		BadEntries: a.list.HasBadEntry,
		Screen:     trayAvailable,
	}
	a.list.TellUnset(func(name string) error { return a.engine.PlacesChanged(rdomain.ItemName(name)) })
	a.vault = &rapp.VaultSetup{Engine: a.engine, Opener: rinfra.SettingsFile{Paths: paths, Ring: rinfra.SystemKeyring{}}}
	return a, nil
}

func autostart(exe string) rdomain.Autostart {
	if runtime.GOOS == "windows" {
		name := ""
		if u, err := user.Current(); err == nil {
			name = u.Username
		}
		return rinfra.TaskAutostart{Exe: exe, User: name, Run: rinfra.ExecRunner}
	}
	home, _ := os.UserHomeDir()
	return rinfra.SystemdAutostart{UnitDir: filepath.Join(home, ".config", "systemd", "user"), Exe: exe, Run: rinfra.ExecRunner}
}

func platform() ssdomain.Platform {
	if runtime.GOOS == "windows" {
		return ssdomain.Windows
	}
	return ssdomain.Linux
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func readSecret(prompt string) (string, error) {
	if p := os.Getenv("TOMONARI_PASSPHRASE"); p != "" {
		return p, nil
	}
	fmt.Fprint(os.Stderr, prompt)
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	return string(b), err
}

// runsWithout は、保管庫の部品を用意できなくても、コマンドを動かすかです。常駐は、AWS の部品を作れないだけなら、
// 動き続けて、直ったらつなぎます（REQ-0006-12）。参加をやめることも、つながらないときと同じにできます（REQ-0006-02）。
func runsWithout(cmd string, err error, tray bool) bool {
	return cmd == "status" || cmd == "item" || cmd == "daemon" && tray || (cmd == "daemon" || cmd == "leave") && rapp.IsBlocked(err)
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Print(usage)
		return nil
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "version", "--version":
		fmt.Println(version)
		return nil
	case "conflicts":
		return errors.New("conflicts は無くなりました。ぶつかったら、いつも新しい方を使います（古い方は 30 日戻せます）。選ぶのを待っている項目は tomonari pending で、戻せる版は tomonari versions <名前> で見られます")
	case "resolve":
		return errors.New("resolve は無くなりました。選ぶのを待っている項目は tomonari choose <名前> (--local <置き場所> | --shared) で選びます")
	}
	if cmd == "gui-serve" {
		return guiServe(rest) // 保管庫の部品を用意できなくても動かし、理由は画面に出す
	}
	a, err := build()
	if err != nil {
		return err
	}
	if cmd != "setup" {
		err := a.vault.Attach()
		a.blocked = rapp.IsBlocked(err)
		if err != nil && !runsWithout(cmd, err, trayAvailable) {
			return err
		}
	}
	switch {
	case cmd == "daemon":
		fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
		noUpdate := fs.Bool("no-auto-update", false, "自動アップデートを止めて動かす（同期は続ける）")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		return a.daemon(*noUpdate, claimWait)
	case cmd == "item":
		r := a.replCLI()
		return itemCLI(a.list, a.engine, r.Compare, r.In, os.Stdout, !r.NoInput).Run(rest)
	case cmd == "status":
		if err := a.replCLI().Run(cmd, rest); err != nil {
			return err
		}
		if err := (&upres.CLI{Store: uinfra.MemoryFile{Path: a.paths.Update()}, Alive: a.lock.Alive, Version: version, Out: os.Stdout}).Status(); err != nil {
			return err
		}
		return (&sspres.CLI{Service: a.list, Out: os.Stdout}).Status()
	case rpres.Has(cmd):
		return a.replCLI().Run(cmd, rest)
	}
	return fmt.Errorf("知らないコマンドです：%s（tomonari help で一覧を見られます）", cmd)
}

// itemCLI は、同期の一覧の端末のコマンドに、写しが受け持つ部分（比べる口・除外の数え方・確かめの口・消す口）を
// 関数として渡して組み立てます（同期の一覧は写しに依存しない。REL-0001・POL-0009）。
func itemCLI(list *ssapp.Service, e *rapp.Engine, compare func(...string) error, in *bufio.Reader, out io.Writer, terminal bool) *sspres.CLI {
	return &sspres.CLI{
		Service: list, Out: out, Compare: compare, Input: sspres.Input{In: in, NoInput: !terminal},
		Hooks: sspres.Hooks{
			Count: func(item string, patterns []string) (string, error) {
				return e.ExcludeCountText(rdomain.ItemName(item), patterns)
			},
			DiscardSealed: func(item, file string) error { return e.DiscardSealed(rdomain.ItemName(item), file) },
		},
		PreviewDelete: func(name string, paths []string) sspres.DeleteCheck {
			p := e.PreviewDelete(rdomain.ItemName(name), paths...)
			return sspres.DeleteCheck{
				Text: p.Text, Token: p.Token, Refused: p.Refused, Ask: p.Ask, // 写しが決めたものを写すだけ
			}
		},
		DeleteFile: func(name, token string, paths []string) sspres.DeleteReply {
			ans := e.DeleteFile(rdomain.ItemName(name), token, paths...)
			return sspres.DeleteReply{Text: ans.Text, Refused: ans.Refused, Partial: ans.Partial}
		},
	}
}

func (a *app) replCLI() *rpres.CLI {
	return &rpres.CLI{
		Engine: a.engine, Vault: a.vault, Out: os.Stdout, In: bufio.NewReader(os.Stdin), Hostname: os.Hostname, ReadSecret: readSecret,
		NoInput:  !term.IsTerminal(int(os.Stdin.Fd())),
		Describe: func(h rapp.SyncHealth) []string { return dapp.Describe(h, a.lock.Alive()) },
	}
}

// service は、常駐の本体（写しの見回りと自動アップデート）です。
type service struct {
	up  *uapp.Updater
	run func(context.Context) error
	log *log.Logger
}

// openLog は、常駐のログを開きます。端末の窓が無くても書けるように、ファイルを先に書きます。
func (a *app) openLog() (*log.Logger, func()) {
	_ = os.MkdirAll(filepath.Dir(a.paths.Log()), 0o700)
	f, err := os.OpenFile(a.paths.Log(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return log.New(os.Stderr, "tomonari: ", log.LstdFlags), func() {}
	}
	return log.New(io.MultiWriter(f, quiet{os.Stderr}), "tomonari: ", log.LstdFlags), func() { _ = f.Close() }
}

// quiet は、書けなくても誤りにしません（端末の窓を持たない常駐の標準エラー）。
type quiet struct{ w io.Writer }

func (q quiet) Write(b []byte) (int, error) { _, _ = q.w.Write(b); return len(b), nil }

// service は、常駐のロックを取った後に、常駐の本体を組み立てます。stay は、加わっていなくても残るか（トレイを兼ねるか）です。
func (a *app) service(ctx context.Context, noUpdate, stay bool, logger *log.Logger) (*service, error) {
	onError := func(err error) { logger.Println(err) }
	a.engine.DaemonRunning = func() bool { return true }
	a.engine.Events = rapp.NoticeSender{Notify: rinfra.DesktopNotifier{}.Notify, OnError: onError, Tray: trayAvailable}
	a.engine.Reconnect = a.vault.Connect
	// 常駐でないプロセス（ブラウザーの画面）は、つながりの様子と終了の頼みを、ファイルでやり取りする。
	a.engine.LinkReport = rinfra.LinkFile{Path: a.paths.Link()}
	// 実行ファイルの場所は、置き換える前の今、求めておく。
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return nil, err
	}
	ask := uinfra.PlatformRestart(ctx, rinfra.SystemdUnitName, rinfra.WindowsTaskName, exe)
	up, err := uapp.New(uapp.Config{
		Version: udomain.ParseVersion(version), Asset: udomain.AssetName(runtime.GOOS, runtime.GOARCH), Disabled: noUpdate,
		Host: uinfra.EngineHost{Engine: a.engine}, Active: a.engine.Joined, Releases: uinfra.NewGitHub(),
		Install:  &uinfra.Installer{Exe: exe, Ask: ask},
		Notifier: uinfra.DesktopNotifier{}, Store: uinfra.MemoryFile{Path: a.paths.Update()},
		Now: time.Now, OnError: onError, Tray: trayAvailable,
	})
	if err != nil {
		return nil, err
	}
	uinfra.Connect(a.engine, up)
	d := &rapp.Daemon{Engine: a.engine, OnError: onError, Done: up.Done(), Stay: stay,
		Quit: rinfra.QuitFile{Path: a.paths.Quit()}, OnQuit: up.Quit}
	return &service{up: up, log: logger, run: func(ctx context.Context) error {
		logger.Printf("常駐を始めます（版 %s）", version)
		defer logger.Println("常駐を終えます")
		return up.Run(ctx, d.Run)
	}}, nil
}

// headless は、トレイの無い常駐（Linux の systemd のユーザーサービス）です。
func (a *app) headless(noUpdate bool, wait time.Duration) error {
	if a.engine.Cipher == nil && !a.blocked { // AWS の部品を作れないだけなら、動き続けてやり直す（REQ-0006-12）
		return rdomain.ErrNotVerified
	}
	logger, closeLog := a.openLog()
	defer closeLog()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	release, err := a.lock.Hold(wait)
	if err != nil {
		return err
	}
	defer release()
	s, err := a.service(ctx, noUpdate, false, logger)
	if err != nil {
		return err
	}
	return s.run(ctx)
}

// claimWait は、入れ替えの起動し直しで、前の常駐が終わるのを待つ長さです（POL-0108）。
const claimWait = 10 * time.Second

// openWait は、エクスプローラーから開いたときに待つ長さです。もう動いていれば、すぐに知らせます。
const openWait = time.Second
