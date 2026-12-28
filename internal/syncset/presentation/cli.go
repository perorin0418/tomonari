// Package presentation は、同期の一覧（syncset）の端末のコマンドです（tomonari item ...）。
package presentation

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/perorin0418/tomonari/internal/syncset/application"
	"github.com/perorin0418/tomonari/internal/syncset/domain"
)

// CLI は、同期の一覧のコマンドです。
type CLI struct {
	Service *application.Service
	Out     io.Writer
	// Compare は、置き場所を指定した後に、共有の中身と比べて違えば選ばせる部品です（写しが受け持つ。無ければ何もしない）。
	Compare func(items ...string) error
	Hooks   Hooks
	// PreviewDelete と DeleteFile は、写しの確かめの口と消す口です（組み立てで関数として渡す。POL-0009）。
	// 断るかどうかと文の中身は写しが決め、ここではそのまま出します。
	// paths は、フォルダーの項目の中のパスです（無ければ中のすべて。ファイルの項目に書いたときに断るのも写し）。
	PreviewDelete func(name string, paths []string) DeleteCheck
	DeleteFile    func(name, token string, paths []string) DeleteReply
	// Input は、確かめの答えを読む部品です（NoInput は、標準入力が端末でないこと）。
	Input
}

// DeleteCheck は、写しの確かめの口の答えです。
type DeleteCheck struct {
	Text    string // 確かめの文。断った・消すファイルが無いときは、その理由か文
	Token   string // 消す口へそのまま渡す、版の識別
	Refused bool   // 確かめの口が断った
	Ask     bool   // 確かめて消す口を呼ぶ（false なら、Text を出して終える）
}

// DeleteReply は、写しの消す口の答えです。
type DeleteReply struct {
	Text    string
	Refused bool
	Partial bool // フォルダーの項目で、一部の中のファイルを消せなかった（終了コード 1）
}

// ErrNotTerminal は、端末から実行しておらず --yes も無いので、確かめられないことを表します。
var ErrNotTerminal = errors.New("端末から実行していないので、消してよいかを確かめられません。消すときは --yes を付けてください（何も変えていません）")

func (c *CLI) compare(name string) error {
	if c.Compare == nil {
		return nil
	}
	return c.Compare(name)
}

// Add は項目を足します。
func (c *CLI) Add(name string, locations []string) error {
	ev, err := c.Service.Add(name)
	if err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "項目 %s を一覧に足しました（状態: %s）。ほかの PC にも 1 分以内に届きます。\n", ev.ItemName, label(string(ev.State)))
	return c.locate(name, locations)
}

// locate は、足した項目の置き場所を指定し、共有の中身と違えば選ばせます。
func (c *CLI) locate(name string, locations []string) error {
	for _, l := range locations {
		if _, err := c.setLocation(name, l); err != nil {
			return err
		}
	}
	if len(locations) > 0 {
		return c.compare(name)
	}
	fmt.Fprintf(c.Out, "この PC で写すには、tomonari item set-location %s <絶対パス> で置き場所を指定してください。\n", name)
	return nil
}

// Remove は項目を一覧から外します（各 PC のファイルは残ります）。
func (c *CLI) Remove(name string) error {
	if _, err := c.Service.Remove(name); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "項目 %s を一覧から外しました。各 PC のファイルはそのまま残り、保管庫からは消えます。\n", name)
	return nil
}

// SetLocation は、この PC での置き場所を指定し、共有の中身と違えば選ばせます。
func (c *CLI) SetLocation(name, path string) error {
	listed, err := c.setLocation(name, path)
	if err != nil || !listed {
		return err
	}
	return c.compare(name)
}

func (c *CLI) setLocation(name, path string) (listed bool, err error) {
	ev, err := c.Service.SetLocation(name, path)
	if err != nil {
		return false, err
	}
	fmt.Fprintf(c.Out, "項目 %s の、この PC での置き場所に %s を指定しました（ほかの PC へは写しません）。\n", name, path)
	if ev.State == domain.Removed {
		folder := ""
		if ev.Kind == domain.FolderItem {
			folder = "--folder "
		}
		fmt.Fprintf(c.Out, "項目 %s は一覧から外されているので、tomonari item add %s%s でもう一度足すまで同期しません。\n", name, folder, name)
		return false, nil
	}
	return true, nil
}

// UnsetLocation は、この PC での置き場所の指定を外します。
func (c *CLI) UnsetLocation(name, path string) error {
	if _, err := c.Service.UnsetLocation(name, path); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "項目 %s から置き場所 %s を外しました。ファイルはそのまま残ります。\n", name, path)
	return nil
}

// Delete は、項目の設定ファイルを全 PC から消します（tomonari item delete <名前> [<中のパス>...] [--yes]。POL-0009）。
// 断ったときと、一部を消せなかったときだけ誤りを返します（終了コード 1）。
func (c *CLI) Delete(name string, paths []string, yes bool) error {
	if c.PreviewDelete == nil || c.DeleteFile == nil {
		return errors.New("この PC では、まだ消す操作を使えません")
	}
	check := c.PreviewDelete(name, paths)
	if check.Refused {
		return errors.New(check.Text)
	}
	fmt.Fprintln(c.Out, check.Text)
	if !check.Ask {
		return nil // 消すファイルが無い：聞かずに終える
	}
	if !yes {
		if c.NoInput || c.In == nil {
			return ErrNotTerminal
		}
		fmt.Fprint(c.Out, "消しますか [y/N]: ")
		line, _ := c.In.ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			fmt.Fprintln(c.Out, "消していません。")
			return nil
		}
	}
	fmt.Fprintln(c.Out, "消しています…")
	reply := c.DeleteFile(name, check.Token, paths)
	if reply.Refused || reply.Partial {
		return errors.New(reply.Text)
	}
	fmt.Fprintln(c.Out, reply.Text)
	return nil
}

// List は一覧を示します。
func (c *CLI) List() error {
	items, problems, err := c.Service.List()
	if err != nil {
		return err
	}
	if len(items) == 0 && len(problems) == 0 {
		fmt.Fprintln(c.Out, "一覧は空です。tomonari item add <名前> で項目を足してください。")
		return nil
	}
	for _, it := range items {
		locs := "（この PC に置き場所なし）"
		if len(it.Locations) > 0 {
			var ss []string
			for _, l := range it.Locations {
				ss = append(ss, string(l))
			}
			locs = strings.Join(ss, "\n    ")
		}
		kind := ""
		if it.Kind == domain.FolderItem {
			kind = "  （フォルダー）"
		}
		fmt.Fprintf(c.Out, "%s%s  [%s]\n    %s\n", it.Name, kind, label(string(it.State)), locs)
		if len(it.Excludes) > 0 {
			fmt.Fprintf(c.Out, "    除外: %s\n", join(it.Excludes))
		}
	}
	return c.printProblems(problems)
}

// Status は、記載の誤りを示します（状態を見るコマンドの一部。E2E-0012）。
func (c *CLI) Status() error {
	items, problems, err := c.Service.List()
	if err != nil {
		return err
	}
	for _, it := range items {
		for _, n := range application.KindNotes(it) {
			fmt.Fprintf(c.Out, "種類の違い: %s：%s\n", it.Name, n)
		}
	}
	return c.printProblems(problems)
}

func (c *CLI) printProblems(problems []application.Problem) error {
	for _, p := range problems {
		name := p.FileName
		if p.Item != "" {
			name = string(p.Item)
		}
		head := "記載の誤り"
		if p.Kind == application.NotRewritten {
			head = "記載を書き直せません"
		}
		fmt.Fprintf(c.Out, "%s: %s：%s（この項目は写していません。%s）\n", head, name, p.Reason, application.Remedy(p, false))
	}
	return nil
}

func label(state string) string {
	switch state {
	case "listed":
		return "同期する"
	case "removed":
		return "外した"
	case "invalid":
		return "記載の誤りで止めている"
	}
	return state
}
