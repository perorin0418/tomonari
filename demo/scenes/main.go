// demo/scenes は、デモの場面の出力を作るための小さなプログラムです。
// 2 台の PC での同期を、試験の場（差し替えた S3・SNS・SQS と、進められる時計）の上で、製品のコードをそのまま動かして見せます。
package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"strings"
	"time"

	capp "github.com/perorin0418/tomonari/internal/conflict/application"
	cpres "github.com/perorin0418/tomonari/internal/conflict/presentation"
	cinfra "github.com/perorin0418/tomonari/internal/conflict/infrastructure"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	rpres "github.com/perorin0418/tomonari/internal/replication/presentation"
	sspres "github.com/perorin0418/tomonari/internal/syncset/presentation"
)

type pc struct {
	*rinfra.Device
	svc *capp.Service
}

func wire(d *rinfra.Device) *pc {
	svc := &capp.Service{Host: cinfra.EngineHost{Engine: d.Engine}, Notifier: d.BadNotes, Store: &capp.MemoryReviews{}}
	d.Events.Forward = svc
	return &pc{Device: d, svc: svc}
}

var out strings.Builder

func say(format string, a ...any) { fmt.Fprintf(&out, format+"\n", a...) }

func run(prompt string, f func(w *bytes.Buffer) error) {
	var b bytes.Buffer
	err := f(&b)
	say("%s", prompt)
	s := strings.TrimRight(b.String(), "\n")
	if s != "" {
		say("%s", s)
	}
	if err != nil {
		say("tomonari: %v", err)
	}
}

func section(name string) { say("=== %s", name) }

func main() {
	const md = "/home/u/.claude/CLAUDE.md"
	const win = "/mnt/c/Users/u/.claude/CLAUDE.md"
	w := rinfra.NewWorld()
	desk := wire(w.AddDevice("desk", "my-passphrase"))
	laptop := wire(w.AddDevice("laptop", "my-passphrase"))
	ls := func(d *pc) *sspres.CLI { return &sspres.CLI{Service: d.List, Out: nil} }
	_ = ls

	section("add")
	desk.Write(md, "# 共通の指示\n- 回答は日本語\n")
	run("[desk] $ tomonari item add claude-md "+md, func(b *bytes.Buffer) error {
		return (&sspres.CLI{Service: desk.List, Out: b}).Add("claude-md", []string{md})
	})
	w.Settle()
	run("[laptop] $ tomonari item set-location claude-md "+md, func(b *bytes.Buffer) error {
		return (&sspres.CLI{Service: laptop.List, Out: b}).SetLocation("claude-md", md)
	})
	took, _ := w.Until(time.Minute, func() bool { return laptop.Has(md, "# 共通の指示\n- 回答は日本語\n") })
	say("（%s 後）laptop の %s：", took, md)
	c, _ := laptop.Read(md)
	say("%s", strings.TrimRight(c, "\n"))

	section("propagate")
	desk.Write(md, "# 共通の指示\n- 回答は日本語\n- 3 行で要約する\n")
	say("[desk] CLAUDE.md に「- 3 行で要約する」を書き足して保存")
	took, _ = w.Until(time.Minute, func() bool { return laptop.Has(md, "# 共通の指示\n- 回答は日本語\n- 3 行で要約する\n") })
	c, _ = laptop.Read(md)
	say("（%s 後）laptop の CLAUDE.md：", took)
	say("%s", strings.TrimRight(c, "\n"))

	section("local")
	run("[desk] $ tomonari item set-location claude-md "+win, func(b *bytes.Buffer) error {
		return (&sspres.CLI{Service: desk.List, Out: b}).SetLocation("claude-md", win)
	})
	w.Settle()
	desk.Offline()
	desk.Write(win, "# 共通の指示\n- 回答は日本語\n- 3 行で要約する\n- 図は HTML で作る\n")
	say("[desk]（ネットが切れている）Windows 側の CLAUDE.md に「- 図は HTML で作る」を書き足して保存")
	took, _ = w.Until(5*time.Second, func() bool { return desk.Has(md, "# 共通の指示\n- 回答は日本語\n- 3 行で要約する\n- 図は HTML で作る\n") })
	say("（%s 後）WSL 側 %s にも同じ中身が写った。送り待ち %d 件", took, md, desk.Engine.QueueLength())
	desk.Online()
	took, _ = w.Until(time.Minute, func() bool { return laptop.Has(md, "# 共通の指示\n- 回答は日本語\n- 3 行で要約する\n- 図は HTML で作る\n") })
	say("ネットがつながってから %s 後、laptop にも届いた", took)

	section("conflict")
	desk.Offline()
	laptop.Offline()
	desk.Write(md, "# 共通の指示\n- 回答は日本語\n- 3 行で要約する\n- 図は HTML で作る\n- 敬語で書く\n")
	laptop.Write(md, "# 共通の指示\n- 回答は日本語\n- 3 行で要約する\n- 図は HTML で作る\n- 箇条書きを使う\n")
	say("desk と laptop が、それぞれネットの切れた間に、同じ CLAUDE.md の最後の行を別々に書き足した")
	w.Settle()
	desk.Online()
	w.Settle()
	laptop.Online()
	w.Settle()
	say("laptop で頼まれたデスクトップ通知：%s", laptop.BadNotes.Bodies[len(laptop.BadNotes.Bodies)-1])
	run("[laptop] $ tomonari conflicts", func(b *bytes.Buffer) error {
		return (&cpres.CLI{Service: laptop.svc, Out: b}).Conflicts("")
	})
	cf, _ := laptop.svc.Find("claude-md")
	merged := "# 共通の指示\n- 回答は日本語\n- 3 行で要約する\n- 図は HTML で作る\n- 敬語で書く\n- 箇条書きを使う\n"
	_ = os.WriteFile("/tmp/merged.md", []byte(merged), 0o600)
	run("[laptop] $ tomonari resolve claude-md --seen <見た版の印> --merged merged.md", func(b *bytes.Buffer) error {
		return (&cpres.CLI{Service: laptop.svc, Out: b}).Resolve("claude-md", capp.SeenToken(cf), "", "/tmp/merged.md", false)
	})
	took, _ = w.Until(time.Minute, func() bool { return desk.Has(md, merged) })
	c, _ = desk.Read(md)
	say("（%s 後）desk の CLAUDE.md：", took)
	say("%s", strings.TrimRight(c, "\n"))

	section("restore")
	desk.Remove(md)
	desk.Remove(win)
	say("[desk] CLAUDE.md を消した")
	w.Until(time.Minute, func() bool { return laptop.Missing(md) })
	say("laptop の CLAUDE.md も無くなった")
	w.Step(10 * 24 * time.Hour)
	say("（10 日後）")
	run("[laptop] $ tomonari restore claude-md", func(b *bytes.Buffer) error {
		return (&rpres.CLI{Engine: laptop.Engine, Out: b}).Restore("claude-md")
	})
	took, _ = w.Until(time.Minute, func() bool { return desk.Has(md, merged) && laptop.Has(md, merged) })
	say("（%s 後）desk と laptop の CLAUDE.md が、消す前の中身に戻った", took)

	section("vault")
	n := 0
	for k := range w.Cloud.Objects() {
		if n < 4 && (strings.HasPrefix(k, "f/") || strings.HasPrefix(k, "e/")) {
			o := w.Cloud.Objects()[k]
			say("%s  （%d バイト、先頭 %x…）", k, len(o.Data), o.Data[:12])
			n++
		}
	}
	for _, s := range []string{"claude-md", "回答は日本語", md} {
		say("保管庫を平文で探す「%s」→ 見つかった=%v", s, w.VaultHasPlain(s))
	}

	section("devices")
	laptop.Stopped = true
	run("[desk] $ tomonari remove-device laptop", func(b *bytes.Buffer) error {
		return (&rpres.CLI{Engine: desk.Engine, Out: b}).RemoveDevice("laptop")
	})
	run("[desk] $ tomonari devices", func(b *bytes.Buffer) error {
		return (&rpres.CLI{Engine: desk.Engine, Out: b}).Devices()
	})
	laptop.Stopped = false
	w.Settle()
	run("[laptop] $ tomonari status", func(b *bytes.Buffer) error {
		return (&rpres.CLI{Engine: laptop.Engine, Out: b, In: bufio.NewReader(strings.NewReader(""))}).Status()
	})

	fmt.Print(out.String())
}
