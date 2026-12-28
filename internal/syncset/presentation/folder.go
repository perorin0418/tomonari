package presentation

import (
	"bufio"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/perorin0418/tomonari/internal/syncset/application"
	"github.com/perorin0418/tomonari/internal/syncset/domain"
)

// ここは、フォルダーの項目と除外の、端末のコマンドです（FEAT-0011・FEAT-0012）。

// Hooks は、写しが受け持つ部品です。同期の一覧は写しに依存しないので、組み立てるときに渡します（無ければ何もしない）。
type Hooks struct {
	// Count は、除外に当たって同期をやめるファイルと、戻せなくなる版の数の文を返します。
	Count func(item string, patterns []string) (string, error)
	// DiscardSealed は、復号できない除外の記載を、保管庫から捨てます。
	DiscardSealed func(item, file string) error
	// Unknown は、ドライブが外れたことを見分けられない置き場所の説明です。
	Unknown func(item, location string) []string
}

var (
	errNoAnswer = errors.New("答えを読めないので、何も変えていません。よければ --yes を付けて、もう一度行ってください")
	errUsage    = errors.New("使い方が違います")
)

// parsed は、読み取った引数です。旗はどこに書いてもかまいません。
type parsed struct {
	rest     []string
	folder   bool
	yes      bool
	excludes []string
}

func parseArgs(args []string, allowed ...string) (parsed, error) {
	var p parsed
	for i := 0; i < len(args); i++ {
		a := args[i]
		flag, value, inline := strings.Cut(a, "=")
		if !strings.HasPrefix(a, "--") {
			p.rest = append(p.rest, a)
			continue
		}
		if !slices.Contains(allowed, flag) {
			return p, fmt.Errorf("%w：%s は使えません", errUsage, a)
		}
		switch flag {
		case "--folder":
			p.folder = true
		case "--yes":
			p.yes = true
		case "--exclude":
			if !inline {
				if i++; i >= len(args) {
					return p, fmt.Errorf("%w：--exclude の後に指定がありません", errUsage)
				}
				value = args[i]
			}
			p.excludes = append(p.excludes, value)
		}
	}
	return p, nil
}

// confirm は、続けるかを尋ねます。答えを読めなければ、--yes を案内して断ります。
func (c *CLI) confirm(yes bool) (bool, error) {
	if yes {
		return true, nil
	}
	if c.NoInput || c.In == nil {
		return false, errNoAnswer
	}
	fmt.Fprint(c.Out, "続けますか？ [y/N]: ")
	line, err := c.In.ReadString('\n')
	if err != nil && line == "" {
		return false, errNoAnswer
	}
	if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
		fmt.Fprintln(c.Out, "何も変えていません。")
		return false, nil
	}
	return true, nil
}

func (c *CLI) add(args []string) error {
	p, err := parseArgs(args, "--folder", "--exclude")
	if err != nil {
		return err
	}
	if len(p.rest) == 0 || len(p.excludes) > 0 && !p.folder {
		return errUsage
	}
	if !p.folder {
		return c.Add(p.rest[0], p.rest[1:])
	}
	return c.AddFolder(p.rest[0], p.excludes, p.rest[1:])
}

// AddFolder は、フォルダーの項目を足します。除外は、項目と一緒に決まります。
func (c *CLI) AddFolder(name string, excludes, locations []string) error {
	ev, err := c.Service.AddItem(name, domain.FolderItem, excludes...)
	if err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "フォルダーの項目 %s を一覧に足しました（状態: %s）。ほかの PC にも 1 分以内に届きます。\n", ev.ItemName, label(string(ev.State)))
	if len(ev.Inherited) > 0 {
		fmt.Fprintf(c.Out, "前に使っていた除外を引き継ぎました：%s\n  要らなければ tomonari item unexclude %s '<指定>' で外してください。\n", join(ev.Inherited), name)
	}
	return c.locate(name, locations)
}

func join(ps []domain.ExcludePattern) string {
	var ss []string
	for _, p := range ps {
		ss = append(ss, string(p))
	}
	return strings.Join(ss, "、")
}

// Exclude は、除外を足します。同期をやめるファイルと、戻せなくなる版の数を示して、了承を得ます（REQ-0012-07）。
func (c *CLI) Exclude(name string, patterns []string, yes bool) error {
	more, err := c.Service.CheckExcludes(name, patterns...)
	if err != nil {
		return err
	}
	if len(more) == 0 {
		fmt.Fprintf(c.Out, "項目 %s の除外に、もう指定されています。\n", name)
		return nil
	}
	if c.Hooks.Count != nil {
		text, err := c.Hooks.Count(name, patterns)
		if err != nil {
			return err
		}
		fmt.Fprintln(c.Out, text)
	}
	if ok, err := c.confirm(yes); !ok {
		return err
	}
	if _, err := c.Service.AddExcludes(name, patterns...); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "項目 %s の除外に %s を足しました。ほかの PC にも 1 分以内に届きます。\n", name, join(more))
	return nil
}

// Unexclude は、除外を外します。
func (c *CLI) Unexclude(name string, patterns []string) error {
	if _, err := c.Service.RemoveExcludes(name, patterns...); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "項目 %s の除外から %s を外しました。当たっていたファイルは、また同期します（PC ごとに違うときは、更新時刻の新しい方になります）。\n", name, strings.Join(patterns, "、"))
	return nil
}

// DiscardExclude は、読めない除外の記載を、了承を得て捨てます（REQ-0012-10・REQ-0012-16）。
func (c *CLI) DiscardExclude(name, file string, yes bool) error {
	fmt.Fprintln(c.Out, application.DiscardText)
	if ok, err := c.confirm(yes); !ok {
		return err
	}
	_, err := c.Service.DiscardExclude(name, file)
	if errors.Is(err, application.ErrNoSuchExclude) && c.Hooks.DiscardSealed != nil {
		err = c.Hooks.DiscardSealed(name, file)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "項目 %s の、読めない除外の記載 %s を捨てました。残っている除外は tomonari item list で確かめてください。\n", name, file)
	return nil
}

// Input は、答えを読む部品です。
type Input struct {
	In      *bufio.Reader
	NoInput bool // 答えを読めない端末（スクリプトなど）
}
