package presentation

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
)

type command struct {
	usage string
	run   func(c *CLI, args []string) error
}

// commands は、写しの端末のコマンドです。画面から呼べる操作は、これと照らして確かめます（AC-0010-18）。
var commands = map[string]command{
	"setup": {"setup --bucket <バケット> --region <リージョン> [--profile <AWS のプロファイル名>]", func(c *CLI, args []string) error {
		fs := flags("setup")
		bucket := fs.String("bucket", "", "S3 のバケット")
		region := fs.String("region", "", "AWS のリージョン")
		profile := fs.String("profile", "", "AWS のプロファイル名（空を指定すると取り消す）")
		if err := parse(fs, args, 0); err != nil {
			return err
		}
		var name *string // 省いたら、今の指定を保つ（REQ-0006-14）
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "profile" {
				name = profile
			}
		})
		set, err := c.Vault.Fill(*bucket, *region, name)
		if err != nil {
			return err
		}
		return c.Setup(set)
	}},
	"join": {"join [--name <PC の名前>]", func(c *CLI, args []string) error {
		fs := flags("join")
		name := fs.String("name", "", "PC の名前（既定はホスト名）")
		if err := parse(fs, args, 0); err != nil {
			return err
		}
		return c.Join(*name)
	}},
	"leave": {"leave [--yes]", func(c *CLI, args []string) error {
		fs := flags("leave")
		yes := fs.Bool("yes", false, "送れない送り待ちがあっても確かめずにやめる")
		if err := parse(fs, args, 0); err != nil {
			return err
		}
		return c.Leave(*yes)
	}},
	"devices": {"devices", func(c *CLI, args []string) error {
		if len(args) != 0 {
			return errUsage
		}
		return c.Devices()
	}},
	"remove-device": {"remove-device <PC の名前>", func(c *CLI, args []string) error {
		if len(args) != 1 {
			return errUsage
		}
		return c.RemoveDevice(args[0])
	}},
	"pending": {"pending [<項目の名前>]", func(c *CLI, args []string) error {
		switch len(args) {
		case 0:
			return c.Pending("")
		case 1:
			return c.Pending(args[0])
		}
		return errUsage
	}},
	"choose": {"choose <項目の名前> (--local <置き場所> | --shared | --missing restore|delete) [--overwrite]", func(c *CLI, args []string) error {
		if len(args) < 1 {
			return errUsage
		}
		fs := flags("choose")
		local := fs.String("local", "", "この PC の、この置き場所の中身を使う")
		shared := fs.Bool("shared", false, "共有の中身を使う")
		over := fs.Bool("overwrite", false, "届いていない共有の中身を置き換えて、戻せなくなってもよい")
		missing := fs.String("missing", "", "フォルダーの項目で、無くなっていたファイルを戻す（restore）か、全 PC から消す（delete）")
		if err := parse(fs, args[1:], 0); err != nil {
			return err
		}
		if *missing != "" {
			if *local != "" || *shared || *missing != application.MissingRestore && *missing != application.MissingDelete {
				return errUsage
			}
			return c.Choose(args[0], application.Choice{Missing: *missing})
		}
		if (*local == "") == !*shared {
			return errUsage
		}
		return c.Choose(args[0], application.Choice{Shared: *shared, Location: *local, Overwrite: *over})
	}},
	"versions": {"versions <項目の名前> [--path <フォルダーの中のパス>]", func(c *CLI, args []string) error {
		if len(args) < 1 {
			return errUsage
		}
		fs := flags("versions")
		path := fs.String("path", "", "フォルダーの項目で、このパスの版だけを見る")
		if err := parse(fs, args[1:], 0); err != nil {
			return err
		}
		if c.Engine.IsFolder(domain.ItemName(args[0])) {
			return c.FolderVersions(args[0], *path)
		}
		if *path != "" {
			return fmt.Errorf("%w：--path は、フォルダーの項目だけで使えます", errUsage)
		}
		return c.Versions(args[0])
	}},
	"restore": {"restore <項目の名前> [--version <版>] [--together [--yes]]", func(c *CLI, args []string) error {
		if len(args) < 1 {
			return errUsage
		}
		fs := flags("restore")
		version := fs.String("version", "", "戻す版（tomonari versions で見る）")
		together := fs.Bool("together", false, "フォルダーの項目で、一緒に消したものもまとめて戻す")
		yes := fs.Bool("yes", false, "確かめずに、まとめて戻す")
		if err := parse(fs, args[1:], 0); err != nil {
			return err
		}
		if c.Engine.IsFolder(domain.ItemName(args[0])) {
			return c.RestoreFolder(args[0], *version, *together, *yes)
		}
		if *together {
			return fmt.Errorf("%w：--together は、フォルダーの項目だけで使えます", errUsage)
		}
		return c.Restore(args[0], *version)
	}},
	"start-now": {"start-now <項目の名前> <置き場所> [--yes]", func(c *CLI, args []string) error {
		if len(args) < 2 {
			return errUsage
		}
		fs := flags("start-now")
		yes := fs.Bool("yes", false, "確かめずに始める")
		if err := parse(fs, args[2:], 0); err != nil {
			return err
		}
		return c.StartNow(args[0], args[1], *yes)
	}},
	"status": {"status [--all]", func(c *CLI, args []string) error {
		fs := flags("status")
		all := fs.Bool("all", false, "同期していないファイルを、すべて見る")
		if err := parse(fs, args, 0); err != nil {
			return err
		}
		return c.Status(*all)
	}},
}

var errUsage = errors.New("使い方が違います")

func flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func parse(fs *flag.FlagSet, args []string, rest int) error {
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w：%v", errUsage, err)
	}
	if fs.NArg() != rest {
		return errUsage
	}
	return nil
}

// Commands は、写しの端末のコマンドの名前です。
func Commands() []string {
	var out []string
	for name := range commands {
		out = append(out, name)
	}
	return out
}

// Has は、写しのコマンドかを返します。
func Has(name string) bool { _, ok := commands[name]; return ok }

// Run は、コマンドを行います。
func (c *CLI) Run(name string, args []string) error {
	cmd := commands[name]
	err := cmd.run(c, args)
	if errors.Is(err, errUsage) {
		return fmt.Errorf("%w。tomonari %s", err, cmd.usage)
	}
	return err
}
