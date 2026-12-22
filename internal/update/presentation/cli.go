// Package presentation は、自動アップデート（update）の端末の表示です（tomonari status の「自動アップデート」の欄）。
package presentation

import (
	"fmt"
	"io"

	"github.com/perorin0418/tomonari/internal/update/application"
)

// CLI は、自動アップデートの表示です。
type CLI struct {
	Store   application.MemoryStore
	Alive   func() bool // 常駐が動いているか
	Version string      // このコマンド自身の版
	Out     io.Writer
}

// Status は、今の版・求める版の印・進み具合と、止めているならその理由を示します（REQ-0007-13）。
func (c *CLI) Status() error {
	m, err := c.Store.Load()
	if err != nil {
		return err
	}
	s := m.Status
	fmt.Fprintln(c.Out, "自動アップデート:")
	if s.Version == "" {
		fmt.Fprintf(c.Out, "  今の版: %s\n  進み具合: 常駐がまだ動いていない\n", c.Version)
		return nil
	}
	fmt.Fprintf(c.Out, "  今の版: %s\n", s.Version)
	fmt.Fprintf(c.Out, "  求める版の印: %s\n", s.Mark)
	if !c.Alive() {
		fmt.Fprintf(c.Out, "  進み具合: 常駐が動いていない（最後の様子：%s、%s）\n", s.Progress, s.At.Local().Format("2006-01-02 15:04"))
	} else {
		fmt.Fprintf(c.Out, "  進み具合: %s\n", s.Progress)
	}
	if s.Failed != "" {
		fmt.Fprintf(c.Out, "  入れ替えに失敗した版: %s\n", s.Failed)
	}
	if s.Reason != "" {
		fmt.Fprintf(c.Out, "  止めている理由: %s\n", s.Reason)
	}
	if s.Note != "" {
		fmt.Fprintf(c.Out, "  注意: %s\n", s.Note)
	}
	return nil
}
