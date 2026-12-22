// Package presentation は、ぶつかりの解決（conflict）の端末のコマンドです（tomonari conflicts・resolve）。
package presentation

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/perorin0418/tomonari/internal/conflict/application"
	"github.com/perorin0418/tomonari/internal/conflict/domain"
	"github.com/perorin0418/tomonari/internal/conflict/infrastructure"
)

// CLI は、ぶつかりの解決のコマンドです。
type CLI struct {
	Service *application.Service
	Out     io.Writer
}

// Conflicts は、止めているぶつかりの一覧と、置き場所ごとの版の差分を示します（AC-0003-06）。
func (c *CLI) Conflicts(item string) error {
	all, err := c.Service.List()
	if err != nil {
		return err
	}
	list := all
	if item != "" {
		one, err := c.Service.Find(item)
		if err != nil {
			return err
		}
		list = []domain.Conflict{one}
	}
	if len(list) == 0 {
		fmt.Fprintln(c.Out, "止めているぶつかりはありません。")
		return nil
	}
	count := map[domain.ItemName]int{}
	for _, cf := range all {
		count[cf.Item]++
	}
	for _, cf := range list {
		fmt.Fprintln(c.Out, infrastructure.Show(cf))
		fmt.Fprintf(c.Out, "  見た版の印: %s\n", application.SeenToken(cf))
		key := string(cf.Item)
		if count[cf.Item] > 1 {
			key = "'" + string(cf.ID) + "'" // 同じ項目のぶつかりが 2 つ（設定ファイルと記載）あるときは識別で指す
		}
		fmt.Fprintf(c.Out, "  選ぶには: tomonari resolve %s --seen <見た版の印> と、--pick <番号>", key)
		if !domain.IsEntry(cf) {
			fmt.Fprint(c.Out, "・--merged <手で合わせたファイル>・--delete")
		}
		fmt.Fprintln(c.Out, " のどれか")
		fmt.Fprintln(c.Out)
	}
	return nil
}

// Resolve は、選んだ結果を渡します。拒まれたら、新しい版を見せ直します（AC-0003-10）。
func (c *CLI) Resolve(item, seen, pick, mergedFile string, del bool) error {
	cf, err := c.Service.Find(item)
	if err != nil {
		return err
	}
	if seen == "" {
		return errors.New("--seen に、tomonari conflicts が示した「見た版の印」を指定してください（見ている間に版が変わっていないかを確かめるため）")
	}
	ch := application.Choice{Seen: strings.Split(seen, ",")}
	n := 0
	for _, on := range []bool{pick != "", mergedFile != "", del} {
		if on {
			n++
		}
	}
	if n > 1 {
		return errors.New("--pick・--merged・--delete は、どれか 1 つだけで選んでください")
	}
	switch {
	case pick != "":
		n, err := strconv.Atoi(pick)
		if err != nil || n < 1 || n > len(ch.Seen) {
			return fmt.Errorf("--pick には 1〜%d の番号を指定してください", len(ch.Seen))
		}
		// 番号は、利用者が見た並びで読む（見た版の印は、表示と同じ順に並ぶ）。今の並びで読むと、見ている間に
		// 置き場所の中身が入れ替わったとき、見たものと違う版を選んでしまう。
		ch.Kind, ch.VersionID = domain.ChooseVersion, ch.Seen[n-1]
	case mergedFile != "":
		b, err := os.ReadFile(mergedFile)
		if err != nil {
			return err
		}
		ch.Kind, ch.Merged = domain.ChooseMerged, b
	case del:
		ch.Kind = domain.ChooseDelete
	default:
		return errors.New("--pick・--merged・--delete のどれかで選んでください")
	}
	err = c.Service.Choose(cf, ch)
	if errors.Is(err, domain.ErrResolvedLocalWrite) {
		fmt.Fprintf(c.Out, "%s のぶつかりを解き、選んだ結果をほかの PC へ届けています。ただし、この PC の置き場所に書けませんでした：%v\n", item, err)
		return err
	}
	if errors.Is(err, domain.ErrAlreadyResolved) {
		fmt.Fprintf(c.Out, "%s のぶつかりは、選ぶ前に解けていたので、選んだ結果は使いませんでした（ほかの PC で選ばれたか、すべての版が同じ中身になりました）。\n", item)
		return nil
	}
	if errors.Is(err, domain.ErrResolutionRejected) {
		fmt.Fprintf(c.Out, "選んだ結果を受け付けられませんでした：%v\n", err)
		if again, ferr := c.Service.Find(item); ferr == nil {
			fmt.Fprintln(c.Out, "今の版を見せ直します。")
			fmt.Fprintln(c.Out, infrastructure.Show(again))
			fmt.Fprintf(c.Out, "  見た版の印: %s\n", application.SeenToken(again))
		}
		return err
	}
	if err != nil {
		return err // 入れ替え待ちの停止・つながらないなど。版は変わっていないので、見せ直さない
	}
	fmt.Fprintf(c.Out, "%s のぶつかりを解きました。選んだ結果は、すべての置き場所に 1 分以内に届きます。\n", item)
	return nil
}
