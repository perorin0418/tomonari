// tomonari は、Claude Code などの設定ファイルを、同じ PC の中の置き場所どうしと、
// 別の PC との間で同期するコマンドです。各コンテキストの部品を組み立てるだけで、業務の規則は持ちません。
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
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	capp "github.com/perorin0418/tomonari/internal/conflict/application"
	cinfra "github.com/perorin0418/tomonari/internal/conflict/infrastructure"
	cpres "github.com/perorin0418/tomonari/internal/conflict/presentation"
	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rdomain "github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	rpres "github.com/perorin0418/tomonari/internal/replication/presentation"
	ssapp "github.com/perorin0418/tomonari/internal/syncset/application"
	ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"
	ssinfra "github.com/perorin0418/tomonari/internal/syncset/infrastructure"
	sspres "github.com/perorin0418/tomonari/internal/syncset/presentation"
)

const usage = `tomonari — 設定ファイルを、同じ PC の中と、別の PC との間で同期します

最初の設定（PC ごとに 1 回）:
  tomonari setup --bucket <S3 のバケット> --region <リージョン>   合言葉を入れて保管庫を使えるようにする
  tomonari join [--name <PC の名前>]                              この PC を同期に加える（既定はホスト名）

同期の一覧:
  tomonari item add <名前> [<置き場所>...]       項目を足す（名前は英数字と - _ . の 1〜100 文字）
  tomonari item set-location <名前> <絶対パス>   この PC での置き場所を指定する
  tomonari item unset-location <名前> <絶対パス> この PC での置き場所の指定を外す
  tomonari item remove <名前>                    項目を一覧から外す（ファイルは残る）
  tomonari item list                              一覧を見る

ぶつかり・戻す:
  tomonari conflicts [<名前>]                     止めているぶつかりと差分を見る
  tomonari resolve <名前> --seen <印> (--pick <番号> | --merged <ファイル> | --delete)
  tomonari restore <名前>                         消したファイルを戻す（消してから 30 日以内）

PC:
  tomonari status                                 状態を見る
  tomonari devices                                加わっている PC の一覧
  tomonari remove-device <PC の名前>              別の PC の参加をやめさせる
  tomonari leave [--yes]                          この PC の参加をやめる
  tomonari daemon                                 常駐する（join で自動起動に登録されます）

AWS の認証情報は、環境変数か AWS のプロファイルから読みます（tomonari のファイルには書きません）。
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "tomonari:", err)
		os.Exit(1)
	}
}

type app struct {
	paths   rinfra.Paths
	list    *ssapp.Service
	engine  *rapp.Engine
	keys    *rapp.KeyService
	review  *capp.Service
	out     io.Writer
	isWSL   bool
	hasAWS  bool
	notices rdomain.Notices
}

func isWSL() bool {
	b, err := os.ReadFile("/proc/version")
	return err == nil && strings.Contains(strings.ToLower(string(b)), "microsoft")
}

func build(needAWS bool) (*app, error) {
	paths, err := rinfra.DefaultPaths()
	if err != nil {
		return nil, err
	}
	a := &app{paths: paths, out: os.Stdout, isWSL: isWSL()}
	notifier := cinfra.DesktopNotifier{}
	a.list = &ssapp.Service{
		Entries:   ssinfra.EntryDir{Dir: paths.Entries()},
		Locations: ssinfra.LocationFile{Path: paths.Locations()},
		Notifier:  notifier,
		Memory:    ssinfra.NotifiedFile{Path: paths.Notified()},
		RealPath:  ssinfra.RealPath(a.isWSL),
		Platform:  platform(a.isWSL),
	}
	if !needAWS {
		return a, nil
	}
	cfg, ok, err := rinfra.LoadConfig(paths.Config())
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("まだ設定していません。tomonari setup --bucket <バケット> --region <リージョン> を打ってください")
	}
	vault, notices, err := rinfra.NewAWS(context.Background(), cfg.Bucket, cfg.Region)
	if err != nil {
		return nil, err
	}
	a.notices = notices
	factory := rinfra.DefaultArgon2()
	var ring rinfra.KeyringAPI = rinfra.SystemKeyring{}
	if a.isWSL {
		ring = nil // WSL には OS の資格情報の保管の仕組みが無いので、利用者だけが読めるファイルに置く
	}
	a.keys = &rapp.KeyService{Vault: vault, Notices: notices, Factory: factory,
		Store: rinfra.KeyStore{Keyring: ring, Service: "tomonari", User: cfg.Bucket, FilePath: paths.Key()}}
	exe, _ := os.Executable()
	var auto rdomain.Autostart
	if runtime.GOOS == "windows" {
		auto = rinfra.TaskAutostart{Exe: exe, Run: rinfra.ExecRunner}
	} else {
		home, _ := os.UserHomeDir()
		auto = rinfra.SystemdAutostart{UnitDir: filepath.Join(home, ".config", "systemd", "user"), Exe: exe, Run: rinfra.ExecRunner}
	}
	a.engine = &rapp.Engine{
		Vault: vault, Notices: notices, FS: rinfra.OSFS{WSL: a.isWSL}, Clock: realClock{},
		Store: &rinfra.StateFile{Path: paths.State()}, Lock: rinfra.FileLock(paths.Lock()),
		EntryDir: filepath.ToSlash(paths.Entries()), Autostart: auto,
		Items: func() ([]rdomain.SyncItem, error) {
			items, _, err := a.list.Reload()
			return items, err
		},
	}
	a.review = &capp.Service{Host: cinfra.EngineHost{Engine: a.engine}, Notifier: notifier, Store: cinfra.ReviewFile{Path: paths.Reviews()}}
	a.review.OnError = func(err error) { fmt.Fprintln(os.Stderr, "tomonari:", err) }
	a.engine.Events = a.review
	if c, err := a.keys.Load(); err == nil {
		a.engine.Cipher = c
	}
	return a, nil
}

func platform(wsl bool) ssdomain.Platform {
	switch {
	case runtime.GOOS == "windows":
		return ssdomain.Windows
	case wsl:
		return ssdomain.WSL
	}
	return ssdomain.Linux
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func needCipher(a *app) error {
	if a.engine.Cipher == nil {
		return errors.New("合言葉がまだ確かめられていません。tomonari setup を打ってください")
	}
	return nil
}

func readSecret(prompt string) (string, error) {
	if p := os.Getenv("TOMONARI_PASSPHRASE"); p != "" {
		return p, nil
	}
	fmt.Fprint(os.Stderr, prompt)
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	return string(b), err
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Print(usage)
		return nil
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "item":
		return runItem(rest)
	case "setup":
		fs := flag.NewFlagSet("setup", flag.ContinueOnError)
		bucket := fs.String("bucket", "", "S3 のバケット")
		region := fs.String("region", "", "AWS のリージョン")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		paths, err := rinfra.DefaultPaths()
		if err != nil {
			return err
		}
		if *bucket != "" || *region != "" {
			if *bucket == "" || *region == "" {
				return errors.New("--bucket と --region の両方を指定してください")
			}
			if err := rinfra.SaveConfig(paths.Config(), rinfra.Config{Bucket: *bucket, Region: *region}); err != nil {
				return err
			}
		}
		a, err := build(true)
		if err != nil {
			return err
		}
		return a.replCLI().Setup()
	}
	a, err := build(true)
	if err != nil {
		if cmd == "status" {
			fmt.Println("参加: まだ設定していません。tomonari setup --bucket <バケット> --region <リージョン> を打ってください。")
			if b, berr := build(false); berr == nil {
				return (&sspres.CLI{Service: b.list, Out: os.Stdout}).Status()
			}
		}
		return err
	}
	switch cmd {
	case "join":
		fs := flag.NewFlagSet("join", flag.ContinueOnError)
		name := fs.String("name", "", "PC の名前（既定はホスト名）")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if err := needCipher(a); err != nil {
			return err
		}
		return a.replCLI().Join(*name)
	case "leave":
		fs := flag.NewFlagSet("leave", flag.ContinueOnError)
		yes := fs.Bool("yes", false, "送れない送り待ちがあっても確かめずにやめる")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if err := needCipher(a); err != nil {
			return err
		}
		return a.replCLI().Leave(*yes)
	case "devices":
		if err := needCipher(a); err != nil {
			return err
		}
		return a.replCLI().Devices()
	case "remove-device":
		if len(rest) != 1 {
			return errors.New("tomonari remove-device <PC の名前>")
		}
		if err := needCipher(a); err != nil {
			return err
		}
		return a.replCLI().RemoveDevice(rest[0])
	case "restore":
		if len(rest) != 1 {
			return errors.New("tomonari restore <項目の名前>")
		}
		if err := needCipher(a); err != nil {
			return err
		}
		return a.replCLI().Restore(rest[0])
	case "status":
		if err := a.replCLI().Status(); err != nil {
			return err
		}
		unlock, err := rinfra.FileLock(a.paths.Lock())()
		if err != nil {
			return err
		}
		defer unlock()
		return (&sspres.CLI{Service: a.list, Out: a.out}).Status()
	case "conflicts":
		item := ""
		if len(rest) > 0 {
			item = rest[0]
		}
		return (&cpres.CLI{Service: a.review, Out: a.out}).Conflicts(item)
	case "resolve":
		if len(rest) < 1 {
			return errors.New("tomonari resolve <名前> --seen <印> (--pick <番号> | --merged <ファイル> | --delete)")
		}
		fs := flag.NewFlagSet("resolve", flag.ContinueOnError)
		seen := fs.String("seen", "", "tomonari conflicts が示した見た版の印")
		pick := fs.String("pick", "", "選ぶ版の番号")
		merged := fs.String("merged", "", "手で合わせた中身のファイル")
		del := fs.Bool("delete", false, "消す")
		if err := fs.Parse(rest[1:]); err != nil {
			return err
		}
		if err := needCipher(a); err != nil {
			return err
		}
		return (&cpres.CLI{Service: a.review, Out: a.out}).Resolve(rest[0], *seen, *pick, *merged, *del)
	case "daemon":
		if err := needCipher(a); err != nil {
			return err
		}
		return a.daemon()
	}
	return fmt.Errorf("知らないコマンドです：%s（tomonari help で一覧を見られます）", cmd)
}

func (a *app) replCLI() *rpres.CLI {
	return &rpres.CLI{Engine: a.engine, Keys: a.keys, Out: a.out, In: bufio.NewReader(os.Stdin), Hostname: os.Hostname, ReadSecret: readSecret}
}

func runItem(rest []string) error {
	a, err := build(false)
	if err != nil {
		return err
	}
	// 常駐と同時に記載・通知の覚えを書き換えないよう、PC の中のロックを取る。
	unlock, err := rinfra.FileLock(a.paths.Lock())()
	if err != nil {
		return err
	}
	defer unlock()
	c := &sspres.CLI{Service: a.list, Out: a.out}
	if len(rest) == 0 {
		return errors.New("tomonari item add|remove|set-location|unset-location|list")
	}
	switch rest[0] {
	case "add":
		if len(rest) < 2 {
			return errors.New("tomonari item add <名前> [<置き場所>...]")
		}
		return c.Add(rest[1], rest[2:])
	case "remove":
		if len(rest) != 2 {
			return errors.New("tomonari item remove <名前>")
		}
		return c.Remove(rest[1])
	case "set-location":
		if len(rest) != 3 {
			return errors.New("tomonari item set-location <名前> <絶対パス>")
		}
		return c.SetLocation(rest[1], rest[2])
	case "unset-location":
		if len(rest) != 3 {
			return errors.New("tomonari item unset-location <名前> <絶対パス>")
		}
		return c.UnsetLocation(rest[1], rest[2])
	case "list":
		return c.List()
	}
	return fmt.Errorf("知らない item のコマンドです：%s", rest[0])
}

func (a *app) daemon() error {
	f, err := os.OpenFile(a.paths.Log(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err == nil {
		defer f.Close()
	}
	logger := log.New(io.MultiWriter(os.Stderr, orDiscard(f)), "tomonari: ", log.LstdFlags)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger.Println("常駐を始めます")
	d := &rapp.Daemon{Engine: a.engine, OnError: func(err error) { logger.Println(err) }}
	err = d.Run(ctx)
	logger.Println("常駐を終えます")
	return err
}

func orDiscard(f *os.File) io.Writer {
	if f == nil {
		return io.Discard
	}
	return f
}
