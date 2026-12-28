package presentation

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// ここは、フォルダーの項目の様子と、まとめて選ぶ操作の、端末での見せ方です（FEAT-0013・FEAT-0014）。

// errNoAnswer は、答えを読めない端末で、確かめの要る操作を断る誤りです。
var errNoAnswer = errors.New("答えを読めないので、何も変えていません。よければ --yes を付けて、もう一度行ってください")

func (c *CLI) folders(all bool) error {
	fs, err := c.Engine.Folders()
	if err != nil {
		return err
	}
	for _, f := range fs {
		short := f.Lines(false, false)
		lines := short
		if all {
			lines = f.Lines(true, false)
		}
		if len(lines) == 0 {
			continue
		}
		fmt.Fprintf(c.Out, "フォルダー %s:\n", f.Name)
		for _, l := range lines {
			fmt.Fprintf(c.Out, "  %s\n", l)
		}
		if full := f.Lines(true, false); !all && len(full) > len(short) {
			fmt.Fprintln(c.Out, "  すべてを見るには tomonari status --all")
		}
	}
	return nil
}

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
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "y" || a == "yes", nil
}

// StartNow は、最初の分を待たずに始めます（REQ-0014-08・REQ-0014-11）。
func (c *CLI) StartNow(item, root string, yes bool) error {
	fmt.Fprintln(c.Out, application.StartNowText)
	ok, err := c.confirm(yes)
	if err != nil {
		return err
	}
	if !ok {
		fmt.Fprintln(c.Out, "始めませんでした。このまま待ちます。")
		return nil
	}
	if err := c.Engine.StartNow(domain.ItemName(item), root); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "%s の %s は、待たずに、いま届いている分と比べ始めます。\n", item, root)
	return nil
}

// showFolder は、フォルダーの項目の選び待ちを、違うファイルと、無くなっていたファイルに分けて見せます。
func (c *CLI) showFolder(it application.PendingItem) {
	p := it.Folder
	fmt.Fprintf(c.Out, "\n■ %s（フォルダー）\n", it.Name)
	if len(p.Differs) > 0 && !p.Differed {
		fmt.Fprintf(c.Out, "  中身の違うファイル %d 個。まとめて 1 回で選びます:\n", len(p.Differs))
		for i, l := range p.Locations {
			fmt.Fprintf(c.Out, "  [%d] この PC の %s\n", i+1, l)
		}
		if p.NoShared {
			fmt.Fprintln(c.Out, "  （共有のものはまだないので、選べません）")
		} else {
			fmt.Fprintln(c.Out, "  [s] 共有の中身")
		}
		for _, d := range p.Differs {
			var where []string
			for _, l := range d.Locals {
				where = append(where, l.Location+"（"+l.State()+"）")
			}
			if !p.NoShared {
				where = append(where, "共有（"+d.Shared.State()+"）")
			}
			fmt.Fprintf(c.Out, "    %s  %s\n", d.Path, strings.Join(where, " / "))
		}
	}
	if len(p.Missing) > 0 && !p.Decided {
		fmt.Fprintf(c.Out, "  この PC から無くなっていたファイル %d 個:\n", len(p.Missing))
		for _, m := range p.Missing {
			fmt.Fprintf(c.Out, "    %s\n", m)
		}
	}
}

// askFolder は、違うファイルと、無くなっていたファイルを、1 回ずつ尋ねます。
func (c *CLI) askFolder(it application.PendingItem) error {
	for try := 0; try < 5; try++ {
		p := it.Folder
		choice := application.Choice{Token: it.Token}
		switch {
		case len(p.Differs) > 0 && !p.Differed:
			var keys []string
			for i := range p.Locations {
				keys = append(keys, strconv.Itoa(i+1))
			}
			if !p.NoShared {
				keys = append(keys, "s")
			}
			a, end := c.answer(fmt.Sprintf("%s の中身の違うファイルは、どれを使いますか？ [%s / 後で選ぶなら Enter]: ", it.Name, strings.Join(keys, " / ")))
			if end {
				return c.later(it)
			}
			if n, err := strconv.Atoi(a); err == nil && n >= 1 && n <= len(p.Locations) {
				choice.Location = p.Locations[n-1]
			} else if a == "s" && !p.NoShared {
				choice.Shared = true
			}
		case len(p.Missing) > 0 && !p.Decided:
			a, end := c.answer(fmt.Sprintf("%s の無くなっていたファイルを、この PC に戻しますか、ほかの PC からも消しますか？ [r 戻す / d 消す / 後で選ぶなら Enter]: ", it.Name))
			if end {
				return c.later(it)
			}
			choice.Missing = map[string]string{"r": application.MissingRestore, "d": application.MissingDelete}[a]
		default:
			return nil
		}
		if choice.Location == "" && !choice.Shared && choice.Missing == "" {
			fmt.Fprintln(c.Out, "その選び方はありません。")
			continue
		}
		done, err := c.choose(&it, choice)
		if err != nil {
			return err
		}
		if !done {
			continue // 見せ直した
		}
		rep, err := c.Engine.PendingChoices()
		if err != nil {
			return err
		}
		if rep = rep.Of(it.Name); len(rep.Items) == 0 {
			return nil
		}
		it = rep.Items[0]
	}
	return c.later(it)
}

func (c *CLI) answer(prompt string) (a string, end bool) {
	fmt.Fprint(c.Out, "\n"+prompt)
	line, _ := c.In.ReadString('\n')
	a = strings.ToLower(strings.TrimSpace(line))
	return a, a == ""
}

func (c *CLI) later(it application.PendingItem) error {
	fmt.Fprintf(c.Out, "%s は選び待ちのまま残しました。後で tomonari pending と tomonari choose で選べます。\n", it.Name)
	return nil
}

// FolderVersions は、フォルダーの項目の、戻せる版の一覧を示します（REQ-0016-01）。
func (c *CLI) FolderVersions(item, path string) error {
	vs, err := c.Engine.VersionsIn(domain.ItemName(item), path)
	if err != nil {
		return err
	}
	if len(vs) == 0 {
		fmt.Fprintf(c.Out, "%s に、戻せる版はありません（残すのは、消したか上書きされてから 30 日です）。\n", strings.TrimSuffix(item+"/"+path, "/"))
		return nil
	}
	fmt.Fprintln(c.Out, column("版", 10), column("種類", 18), column("時刻", 17), column("戻せる期限", 17), column("作った PC", 14), column("消した PC", 14), "パス")
	for _, v := range vs {
		fmt.Fprintln(c.Out, column(v.ID, 10), column(v.KindText(), 18), column(when(v.At), 17), column(when(v.Expires), 17), column(v.Maker, 14), column(v.By, 14), v.Path)
	}
	fmt.Fprintf(c.Out, "1 つ戻すには:                       tomonari restore %s --version <版>\n", item)
	fmt.Fprintf(c.Out, "一緒に消したものもまとめて戻すには: tomonari restore %s --version <版> --together\n", item)
	return nil
}

// RestoreFolder は、フォルダーの項目の版を、1 つか、一緒に消したものとまとめて戻します（REQ-0016-02・REQ-0016-03）。
func (c *CLI) RestoreFolder(item, version string, together, yes bool) error {
	name := domain.ItemName(item)
	if version == "" {
		return fmt.Errorf("%w。tomonari versions %s で一覧を見て、tomonari restore %s --version <版> で戻せます", application.ErrChooseMember, item, item)
	}
	if !together {
		if err := c.Engine.RestoreMember(name, version); err != nil {
			return err
		}
		fmt.Fprintf(c.Out, "%s のファイルを 1 つ、前の版に戻しました。ほかの PC にも 1 分以内に届きます。\n", item)
		return nil
	}
	plan, err := c.Engine.PlanRestore(name, version)
	if err != nil {
		return err
	}
	fmt.Fprintln(c.Out, plan.Text())
	ok, err := c.confirm(yes)
	if err != nil {
		return err
	}
	if !ok {
		fmt.Fprintln(c.Out, "何も変えていません。")
		return nil
	}
	n, err := c.Engine.RestoreTogether(name, version)
	if err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "%s のファイルを %d 個、消す前の中身に戻しました。ほかの PC にも届きます。\n", item, n)
	return nil
}
