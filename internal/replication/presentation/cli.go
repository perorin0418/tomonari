// Package presentation は、写し（replication）の端末のコマンドです。
// setup・join・leave・devices・remove-device・restore・status の表示と、利用者への問い返しを受け持ちます。
package presentation

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// CLI は、写しのコマンドです。
type CLI struct {
	Engine   *application.Engine
	Vault    *application.VaultSetup
	Out      io.Writer
	In       *bufio.Reader
	Hostname func() (string, error)
	// ReadSecret は、合言葉を、画面に出さずに読みます。
	ReadSecret func(prompt string) (string, error)
	// NoInput は、答えを読めない端末（スクリプトなど）かです。選ばせずに、一覧とコマンドだけを示します（REQ-0009-11）。
	NoInput bool
	// Sleep は、比べ終わるのを待つ部品です（試験で差し替える。無ければ本物の時計）。
	Sleep func(time.Duration)
	// Describe は、同期の様子の印を、トレイのメニューと同じ文にします（無ければ出さない）。
	Describe func(application.SyncHealth) []string
}

func (c *CLI) describe() []string {
	if c.Describe == nil {
		return nil
	}
	return append(c.Describe(c.Engine.Health()), c.Engine.Troubles()...)
}

// Setup は、合言葉を入れて、保管庫を初期化するか確かめます（REQ-0005）。set を空にすると、前の設定を使います。
func (c *CLI) Setup(set application.Settings) error {
	pass, err := c.ReadSecret("合言葉: ")
	if err != nil {
		return err
	}
	before, had, _ := c.Vault.Current()
	err = c.Vault.Setup(set, domain.Passphrase(pass), "")
	if errors.Is(err, application.ErrConfirmPassphrase) {
		again, rerr := c.ReadSecret("確かめのため、もう一度: ")
		if rerr != nil {
			return rerr
		}
		if again == "" {
			return application.ErrPassphraseDiffers
		}
		err = c.Vault.Setup(set, domain.Passphrase(pass), domain.Passphrase(again))
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(c.Out, "合言葉を確かめ、この PC に鍵を保管しました（合言葉は保管庫にも PC にも置いていません）。")
	fmt.Fprintf(c.Out, "AWS のプロファイル: %s\n", profileText(set.Profile))
	if had && before.Profile != "" && set.Profile == "" {
		fmt.Fprintln(c.Out, "指定を取り消しました。この端末の環境変数で確かめましたが、自動で起動する常駐には端末の環境変数が渡らないので、別の認証情報が使われることがあります。tomonari status で様子を確かめてください。")
	}
	if c.Engine.Membership().State == domain.Joined {
		fmt.Fprintln(c.Out, "この PC はもう同期に加わっています。動いている常駐は、10 秒ほどで新しい設定に切り替わります。")
		return nil
	}
	fmt.Fprintln(c.Out, "続けて tomonari join で、この PC を同期に加えてください。")
	return nil
}

func profileText(name string) string {
	if name == "" {
		return "指定なし（環境変数か default を使います）"
	}
	return name
}

// Join は、この PC を同期に加えます。名前を指定しなければホスト名を使います（AC-0006-16）。
func (c *CLI) Join(name string) error {
	name, err := c.Engine.DeviceName(name, c.Hostname)
	if err != nil {
		return err
	}
	if err := c.Engine.Join(name); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "この PC を「%s」として同期に加えました。常駐は、ログイン時に自動で起動するよう登録しました。\n", name)
	return c.Compare()
}

// Leave は、この PC の参加をやめます。送れない送り待ちがあれば、続けるかを確かめます（AC-0006-10）。
func (c *CLI) Leave(yes bool) error {
	err := c.Engine.Leave(yes)
	var pq application.ErrPendingQueue
	if errors.As(err, &pq) {
		fmt.Fprintf(c.Out, "%sので、まだ送っていない変更が %d 件あります。\n", pq.Why(), pq.Count)
		fmt.Fprint(c.Out, "やめると、この変更はほかの PC に届きません（この PC のファイルは残ります）。続けますか？ [y/N]: ")
		line, _ := c.In.ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			fmt.Fprintln(c.Out, "やめませんでした。参加はそのままです。")
			return nil
		}
		err = c.Engine.Leave(true)
	} else if errors.Is(err, application.ErrLeaveOffline) {
		// 失うものは無いので、尋ねずにやめる
		err = c.Engine.Leave(true)
	}
	if err != nil {
		return err
	}
	if c.Engine.State().PendingLeave {
		fmt.Fprintln(c.Out, "参加をやめました。保管庫へのやめたことの書き込みは、つながったときに行います（それまで自動起動の登録は残ります）。")
	} else {
		fmt.Fprintln(c.Out, "参加をやめました。この PC のファイルはそのまま残っています。")
	}
	return nil
}

// Devices は、加わっている PC の一覧を示します（AC-0006-09）。
func (c *CLI) Devices() error {
	devs, err := c.Engine.Devices()
	if err != nil {
		return err
	}
	if len(devs) == 0 {
		fmt.Fprintln(c.Out, "加わっている PC はありません。")
		return nil
	}
	fmt.Fprintln(c.Out, column("PC の名前", 24), "保管庫の全体といちばん新しく突き合わせた時刻")
	for _, d := range devs {
		at := "（まだ）"
		if !d.LastFull.IsZero() {
			at = d.LastFull.Local().Format("2006-01-02 15:04")
		}
		self := ""
		if d.Self {
			self = "  ← この PC"
		}
		fmt.Fprintf(c.Out, "%s %s%s\n", column(d.Name, 24), at, self)
	}
	return nil
}

// RemoveDevice は、別の PC の参加をやめさせます（REQ-0006-07）。
func (c *CLI) RemoveDevice(name string) error {
	if err := c.Engine.RemoveOther(name); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "PC「%s」の参加をやめさせました。その PC が動き出しても、加え直すまで同期しません。\n", name)
	return nil
}

// Versions は、戻せる版の一覧を示します（REQ-0004-05）。
func (c *CLI) Versions(item string) error {
	vs, err := c.Engine.Versions(domain.ItemName(item))
	if err != nil {
		return err
	}
	if len(vs) == 0 {
		fmt.Fprintf(c.Out, "%s に、戻せる版はありません（残すのは、消したか上書きされてから 30 日です）。\n", item)
		return nil
	}
	c.printVersions(vs)
	fmt.Fprintf(c.Out, "戻すには: tomonari restore %s --version <版>\n", item)
	return nil
}

func (c *CLI) printVersions(vs []application.BackupView) {
	fmt.Fprintln(c.Out, column("版", 10), column("種類", 18), column("時刻", 17), column("戻せる期限", 17), column("大きさ", 9), "作った PC")
	for _, v := range vs {
		fmt.Fprintln(c.Out, column(v.ID, 10), column(v.KindText(), 18), column(when(v.At), 17), column(when(v.Expires), 17), column(fmt.Sprint(v.Size), 9), v.Maker)
	}
}

func when(t time.Time) string {
	if t.IsZero() {
		return "時刻は分からない"
	}
	return t.Local().Format("2006-01-02 15:04")
}

// Restore は、消したか上書きされた版を戻します（REQ-0004-01）。version を選ばずに戻せないときは、一覧を示します。
func (c *CLI) Restore(item, version string) error {
	err := c.Engine.Restore(domain.ItemName(item), version)
	var choose application.ErrChooseVersion
	if errors.As(err, &choose) {
		c.printVersions(choose.Versions)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "%s を前の版に戻しました。ほかの PC にも 1 分以内に届きます。\n", item)
	return nil
}

// Status は、写しの状態を示します（ほかの PC から外されたことを含む。AC-0006-08）。
func (c *CLI) Status(all bool) error {
	m := c.Engine.Membership()
	switch {
	case m.State == domain.Joined:
		fmt.Fprintf(c.Out, "参加: 加わっています（PC の名前: %s）\n", m.Name)
	case m.RemovedBy:
		fmt.Fprintln(c.Out, "参加: ほかの PC から外されました。同期を止めています。もう一度使うには tomonari join を打ってください。")
	case m.DeviceID != "":
		fmt.Fprintln(c.Out, "参加: やめています。もう一度使うには tomonari join を打ってください。")
	default:
		fmt.Fprintln(c.Out, "参加: まだ加わっていません。tomonari setup と tomonari join を打ってください。")
	}
	if c.Vault != nil {
		if set, ok, err := c.Vault.Current(); err == nil && ok {
			fmt.Fprintf(c.Out, "AWS のプロファイル: %s\n", profileText(set.Profile))
		}
	}
	for _, line := range c.describe() {
		fmt.Fprintf(c.Out, "様子: %s\n", line)
	}
	if h := c.Engine.Health(); len(h.UncopyablePlaces) > 0 {
		// 同期できない場所（POL-0161）：replication が作った欄をそのまま出す。
		fmt.Fprintln(c.Out, "同期できない場所（1 分より長く続いています）:")
		for _, r := range h.UncopyablePlaces {
			fmt.Fprintf(c.Out, "  項目: %s　置き場所: %s　理由: %s　直し方: %s\n", r.Item, r.Path, r.Reason, r.Fix)
		}
	}
	if err := c.folders(all); err != nil {
		return err
	}
	if n := c.Engine.QueueLength(); n > 0 {
		fmt.Fprintf(c.Out, "送り待ち: %d 件（保管庫につながると送ります）\n", n)
	}
	if t := c.Engine.State().LastFull; !t.IsZero() {
		fmt.Fprintf(c.Out, "保管庫の全体と突き合わせた時刻: %s\n", t.Local().Format(time.DateTime))
	}
	return nil
}

// column は、全角の文字を 2 桁と数えて、width 桁に右を空白で埋めます。
func column(s string, width int) string {
	n := 0
	for _, r := range s {
		n++
		if r >= 0x1100 {
			n++
		}
	}
	return s + strings.Repeat(" ", max(0, width-n))
}
