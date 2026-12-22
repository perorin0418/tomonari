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
	Keys     *application.KeyService
	Out      io.Writer
	In       *bufio.Reader
	Hostname func() (string, error)
	// ReadSecret は、合言葉を、画面に出さずに読みます。
	ReadSecret func(prompt string) (string, error)
}

// Setup は、合言葉を入れて、保管庫を初期化するか確かめます（REQ-0005）。
func (c *CLI) Setup() error {
	pass, err := c.ReadSecret("合言葉: ")
	if err != nil {
		return err
	}
	if strings.TrimSpace(pass) == "" {
		return errors.New("合言葉が空です。ほかの PC でも同じ合言葉を入れるので、覚えられるものにしてください")
	}
	if _, err := c.Keys.Vault.Get(application.CheckKey); errors.Is(err, domain.ErrNotFound) {
		again, err := c.ReadSecret("確かめのため、もう一度: ")
		if err != nil {
			return err
		}
		if again != pass {
			return errors.New("2 回の合言葉が違います。もう一度 tomonari setup を打ってください")
		}
	}
	cipher, err := c.Keys.Setup(domain.Passphrase(pass))
	if err != nil {
		return err
	}
	c.Engine.Cipher = cipher
	fmt.Fprintln(c.Out, "合言葉を確かめ、この PC に鍵を保管しました（合言葉は保管庫にも PC にも置いていません）。")
	fmt.Fprintln(c.Out, "続けて tomonari join で、この PC を同期に加えてください。")
	return nil
}

// Join は、この PC を同期に加えます。名前を指定しなければホスト名を使います（AC-0006-16）。
func (c *CLI) Join(name string) error {
	if name == "" {
		name = c.Engine.Membership().Name // 加え直すときは前と同じ名前（AC-0006-19）
	}
	if name == "" {
		h, err := c.Hostname()
		if err != nil {
			return fmt.Errorf("ホスト名を読めません。--name で PC の名前を指定してください：%w", err)
		}
		name = h
	}
	if err := c.Engine.Join(name); err != nil {
		if errors.Is(err, domain.ErrNotVerified) {
			return errors.New("合言葉がまだ確かめられていません。先に tomonari setup を打ってください")
		}
		return err
	}
	fmt.Fprintf(c.Out, "この PC を「%s」として同期に加えました。常駐を起動しました（次からは、ログイン時に自動で起動します）。\n", name)
	return nil
}

// Leave は、この PC の参加をやめます。送れない送り待ちがあれば、続けるかを確かめます（AC-0006-10）。
func (c *CLI) Leave(yes bool) error {
	err := c.Engine.Leave(yes)
	var pq application.ErrPendingQueue
	if errors.As(err, &pq) {
		fmt.Fprintf(c.Out, "保管庫につながらないので、まだ送っていない変更が %d 件あります。\n", pq.Count)
		fmt.Fprint(c.Out, "やめると、この変更はほかの PC に届きません（この PC のファイルは残ります）。続けますか？ [y/N]: ")
		line, _ := c.In.ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			fmt.Fprintln(c.Out, "やめませんでした。参加はそのままです。")
			return nil
		}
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
	fmt.Fprintf(c.Out, "%-24s %s\n", "PC の名前", "保管庫の全体といちばん新しく突き合わせた時刻")
	for _, d := range devs {
		at := "（まだ）"
		if !d.LastFull.IsZero() {
			at = d.LastFull.Local().Format("2006-01-02 15:04")
		}
		self := ""
		if d.Self {
			self = "  ← この PC"
		}
		fmt.Fprintf(c.Out, "%-24s %s%s\n", d.Name, at, self)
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

// Restore は、消したファイルを戻します（REQ-0004）。
func (c *CLI) Restore(item string) error {
	if err := c.Engine.Restore(item); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "%s を消す前の版に戻しました。ほかの PC にも 1 分以内に届きます。\n", item)
	return nil
}

// Status は、写しの状態を示します（ほかの PC から外されたことを含む。AC-0006-08）。
func (c *CLI) Status() error {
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
	if n := c.Engine.QueueLength(); n > 0 {
		fmt.Fprintf(c.Out, "送り待ち: %d 件（保管庫につながると送ります）\n", n)
	}
	if n := len(c.Engine.Conflicts()); n > 0 {
		fmt.Fprintf(c.Out, "ぶつかり: %d 件で止めています（tomonari conflicts で差分を見て選んでください）\n", n)
	}
	if t := c.Engine.State().LastFull; !t.IsZero() {
		fmt.Fprintf(c.Out, "保管庫の全体と突き合わせた時刻: %s\n", t.Local().Format(time.DateTime))
	}
	return nil
}
