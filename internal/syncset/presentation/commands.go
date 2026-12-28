package presentation

import (
	"cmp"
	"errors"
	"fmt"
)

type command struct {
	usage    string
	min, max int // 引数の数（max が負なら上限なし）
	run      func(c *CLI, args []string) error
}

// deleteUsage は、消す操作のコマンドの使い方です。
const deleteUsage = "delete [--yes] [--] <名前> [<中のパス>...]（--yes という名前の項目やパスは -- の後に書く）"

// commands は、同期の一覧の端末のコマンドです（tomonari item <名前> ...）。
// 画面から呼べる操作は、これと照らして確かめます（AC-0010-18）。
var commands = map[string]command{
	"add": {"add [--folder] <名前> [<置き場所>...] [--exclude <指定>]...", 1, -1, func(c *CLI, a []string) error { return c.add(a) }},
	"exclude": {"exclude <名前> <指定>... [--yes]", 2, -1, func(c *CLI, a []string) error {
		p, err := parseArgs(a, "--yes")
		if err != nil || len(p.rest) < 2 {
			return cmp.Or(err, errUsage)
		}
		return c.Exclude(p.rest[0], p.rest[1:], p.yes)
	}},
	"unexclude": {"unexclude <名前> <指定>...", 2, -1, func(c *CLI, a []string) error { return c.Unexclude(a[0], a[1:]) }},
	"discard-exclude": {"discard-exclude <名前> <記載の名前> [--yes]", 2, 3, func(c *CLI, a []string) error {
		p, err := parseArgs(a, "--yes")
		if err != nil || len(p.rest) != 2 {
			return cmp.Or(err, errUsage)
		}
		return c.DiscardExclude(p.rest[0], p.rest[1], p.yes)
	}},
	"remove":         {"remove <名前>", 1, 1, func(c *CLI, a []string) error { return c.Remove(a[0]) }},
	"set-location":   {"set-location <名前> <絶対パス>", 2, 2, func(c *CLI, a []string) error { return c.SetLocation(a[0], a[1]) }},
	"unset-location": {"unset-location <名前> <絶対パス>", 2, 2, func(c *CLI, a []string) error { return c.UnsetLocation(a[0], a[1]) }},
	"list":           {"list", 0, 0, func(c *CLI, a []string) error { return c.List() }},
	"delete":         {deleteUsage, 1, -1, runDelete},
}

// Commands は、同期の一覧の端末のコマンドの名前です。
func Commands() []string {
	var out []string
	for name := range commands {
		out = append(out, name)
	}
	return out
}

// Run は、コマンドを行います。
func (c *CLI) Run(args []string) error {
	if len(args) == 0 {
		return errors.New("使い方が違います。tomonari item add|remove|set-location|unset-location|exclude|unexclude|discard-exclude|list|delete")
	}
	cmd, ok := commands[args[0]]
	if !ok {
		return errors.New("知らない item のコマンドです：" + args[0])
	}
	if n := len(args) - 1; n < cmd.min || cmd.max >= 0 && n > cmd.max {
		return errors.New("使い方が違います。tomonari item " + cmd.usage)
	}
	err := cmd.run(c, args[1:])
	if errors.Is(err, errUsage) {
		return fmt.Errorf("%w。tomonari item %s", err, cmd.usage)
	}
	return err
}

// runDelete は、tomonari item delete <名前> [<中のパス>...] [--yes] の引数を読みます。印として読むのは --yes だけで（どこに書いてもよい）、
// ほかの引数は、最初のものを項目の名前、残りを中のパスとして扱います（-y や -foo も正しい項目の名前。INV-0001）。
// -- より後ろの引数は、--yes も含めて名前かパスとして読みます（tomonari item delete -- --yes で、--yes という名前の項目を消す）。
func runDelete(c *CLI, a []string) error {
	var names []string
	yes, rest := false, false
	for _, s := range a {
		switch {
		case rest:
			names = append(names, s)
		case s == "--":
			rest = true
		case s == "--yes":
			yes = true
		default:
			names = append(names, s)
		}
	}
	if len(names) == 0 {
		return errors.New("使い方が違います。tomonari item " + deleteUsage)
	}
	return c.Delete(names[0], names[1:], yes)
}
