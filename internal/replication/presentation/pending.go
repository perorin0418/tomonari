package presentation

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// Compare は、参加か置き場所の指定の後に、保管庫と比べ終わるのを待ち、違うファイルがあれば見せて選ばせます（REQ-0009-11）。
// items は、いまの操作に関わる項目です（空なら、この PC に置き場所のあるすべて）。
func (c *CLI) Compare(items ...string) error {
	if c.Engine.Membership().State != domain.Joined {
		return nil // 加わる前に置き場所だけを決めている
	}
	fmt.Fprintln(c.Out, "共有の中身と比べています（長くても 30 秒）...")
	rep, err := c.Engine.AwaitChoices(names(items), c.Sleep)
	if err != nil {
		return err
	}
	if len(rep.Items) == 0 && len(rep.Waiting) == 0 {
		fmt.Fprintln(c.Out, "違うファイルはありません。同期を始めています。")
		return nil
	}
	c.show(rep)
	if len(rep.Items) == 0 || c.NoInput || c.In == nil {
		c.printCommands(rep)
		return nil
	}
	for _, it := range rep.Items {
		if err := c.ask(it); err != nil {
			return err
		}
	}
	return nil
}

func names(items []string) []domain.ItemName {
	var out []domain.ItemName
	for _, n := range items {
		out = append(out, domain.ItemName(n))
	}
	return out
}

// Pending は、選び待ちの一覧と差分を示します。item を指定すると、その項目だけにします。
func (c *CLI) Pending(item string) error {
	rep, err := c.Engine.PendingChoices()
	if err != nil {
		return err
	}
	if item != "" {
		rep = rep.Of(domain.ItemName(item))
	}
	if len(rep.Items) == 0 && len(rep.Waiting) == 0 {
		fmt.Fprintln(c.Out, "選び待ちはありません。")
		return nil
	}
	c.show(rep)
	c.printCommands(rep)
	return nil
}

// Choose は、選び待ちの項目で、使う中身を選びます。
func (c *CLI) Choose(item string, choice application.Choice) error {
	if err := c.Engine.Choose(domain.ItemName(item), choice); err != nil {
		return err
	}
	c.chosen(item, choice)
	return nil
}

func (c *CLI) chosen(item string, choice application.Choice) {
	switch choice.Missing {
	case application.MissingRestore:
		fmt.Fprintf(c.Out, "%s の、無くなっていたファイルを、この PC に戻します。\n", item)
		return
	case application.MissingDelete:
		fmt.Fprintf(c.Out, "%s の、無くなっていたファイルを、ほかの PC からも消します。30 日間 tomonari versions %s で戻せます。\n", item, item)
		return
	}
	if choice.Shared {
		fmt.Fprintf(c.Out, "%s は、共有の中身にそろえました。この PC にあった中身は、30 日間 tomonari versions %s で戻せます。\n", item, item)
		return
	}
	fmt.Fprintf(c.Out, "%s は、この PC の %s を使います。ほかの PC にも 1 分以内に届きます。\n", item, choice.Location)
}

func (c *CLI) show(rep application.PendingReport) {
	var shown []application.Seen
	for _, it := range rep.Items {
		if it.Folder != nil {
			c.showFolder(it)
			shown = append(shown, it.Seen())
			continue
		}
		fmt.Fprintf(c.Out, "\n■ %s：%s\n", it.Name, it.Why())
		for i, l := range it.Locals {
			fmt.Fprintf(c.Out, "  [%d] この PC の %s（%s）\n", i+1, l.Location, l.State())
		}
		fmt.Fprintf(c.Out, "  [s] 共有の中身（%s）\n", it.SharedState())
		for _, l := range it.Locals {
			if it.SharedOK {
				fmt.Fprint(c.Out, application.UnifiedDiff(l.Location, "共有の中身", l, it.Shared))
			}
		}
		shown = append(shown, it.Seen())
	}
	for _, w := range rep.Waiting {
		fmt.Fprintf(c.Out, "\n□ %s：まだ比べられていません（%s）\n", w.Name, w.Reason)
	}
	_ = c.Engine.MarkPendingShown(shown...)
}

func (c *CLI) printCommands(rep application.PendingReport) {
	fmt.Fprintln(c.Out)
	if len(rep.Items) == 0 {
		fmt.Fprintln(c.Out, "比べ終わったら、tomonari pending で違いを見て、tomonari choose <名前> で選べます。")
		return
	}
	fmt.Fprintln(c.Out, "選ぶには（選ぶまで、その項目は写しません）:")
	fmt.Fprintln(c.Out, "  tomonari pending                              違いをもう一度見る")
	fmt.Fprintln(c.Out, "  tomonari choose <名前> --local <置き場所>    この PC の中身を使う")
	fmt.Fprintln(c.Out, "  tomonari choose <名前> --shared               共有の中身を使う")
	if slices.ContainsFunc(rep.Items, func(it application.PendingItem) bool {
		return it.Folder != nil && len(it.Folder.Missing) > 0 && !it.Folder.Decided
	}) {
		fmt.Fprintln(c.Out, "  tomonari choose <名前> --missing restore      無くなっていたファイルを、この PC に戻す")
		fmt.Fprintln(c.Out, "  tomonari choose <名前> --missing delete       無くなっていたファイルを、ほかの PC からも消す")
	}
}

// ask は、その場で 1 つの項目を選ばせます。
func (c *CLI) ask(it application.PendingItem) error {
	if it.Folder != nil {
		return c.askFolder(it)
	}
	numbers := "1"
	if n := len(it.Locals); n > 1 {
		numbers = fmt.Sprintf("1〜%d", n)
	}
	for try := 0; try < 5; try++ {
		fmt.Fprintf(c.Out, "\n%s は、どれを使いますか？ [%s / s / 後で選ぶなら Enter]: ", it.Name, numbers)
		line, err := c.In.ReadString('\n')
		a := strings.ToLower(strings.TrimSpace(line))
		if a == "" {
			fmt.Fprintf(c.Out, "%s は選び待ちのまま残しました。後で tomonari pending と tomonari choose で選べます。\n", it.Name)
			return nil
		}
		choice := application.Choice{Token: it.Token, Shared: a == "s"}
		if n, perr := strconv.Atoi(a); perr == nil && n >= 1 && n <= len(it.Locals) {
			choice.Location = it.Locals[n-1].Location
		} else if !choice.Shared {
			if err != nil {
				return nil
			}
			fmt.Fprintln(c.Out, "その選び方はありません。")
			continue
		}
		done, cerr := c.choose(&it, choice)
		if done || cerr != nil {
			return cerr
		}
	}
	return nil
}

// choose は、選んだものを使います。見せた後に変わっていれば見せ直し、確かめが要れば尋ねます。
func (c *CLI) choose(it *application.PendingItem, choice application.Choice) (done bool, err error) {
	err = c.Engine.Choose(it.Name, choice)
	switch {
	case err == nil:
		c.chosen(string(it.Name), choice)
		return true, nil
	case application.IsNeedsConfirm(err):
		fmt.Fprintf(c.Out, "%v。続けますか？ [y/N]: ", err)
		line, _ := c.In.ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			return false, nil
		}
		choice.Overwrite = true
		return c.choose(it, choice)
	case application.IsStale(err):
		fmt.Fprintln(c.Out, err)
		rep, rerr := c.Engine.PendingChoices()
		if rerr != nil {
			return true, rerr
		}
		rep = rep.Of(it.Name)
		if len(rep.Items) == 0 {
			fmt.Fprintf(c.Out, "%s は、もう選び待ちではありません。\n", it.Name)
			return true, nil
		}
		c.show(rep)
		*it = rep.Items[0]
		return false, nil
	}
	fmt.Fprintln(c.Out, err)
	return true, nil
}
