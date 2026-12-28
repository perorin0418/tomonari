// demo/scenes は、デモの場面の出力を作るための小さなプログラムです。
// 2 台の PC での同期を、試験の場（差し替えた S3・SNS・SQS と、進められる時計）の上で、製品のコードをそのまま動かして見せます。
package main

import (
	"bufio"
	"bytes"
	"fmt"
	"strings"
	"time"

	dapp "github.com/perorin0418/tomonari/internal/desktop/application"
	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rdomain "github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	rpres "github.com/perorin0418/tomonari/internal/replication/presentation"
	sspres "github.com/perorin0418/tomonari/internal/syncset/presentation"
)

var out strings.Builder

func say(format string, a ...any) { fmt.Fprintf(&out, format+"\n", a...) }

func section(name string) { say("=== %s", name) }

type pc struct {
	*rinfra.Device
	w     *rinfra.World
	notes *rinfra.CountingNotifier // デスクトップに出た知らせ
}

func wire(w *rinfra.World, d *rinfra.Device) *pc {
	p := &pc{d, w, &rinfra.CountingNotifier{}}
	d.Engine.Events = rapp.NoticeSender{Notify: p.notes.Notify, OnError: func(err error) { panic(err) }, Tray: true}
	return p
}

// run は、端末で打つのと同じ入口からコマンドを動かし、打った行と出力を残します。keys は、尋ねられたときに打つ文字です。
func (d *pc) run(keys string, args ...string) {
	b := &bytes.Buffer{}
	cli := &rpres.CLI{Engine: d.Engine, Vault: d.Vault, Sleep: d.w.Step, Out: b, In: bufio.NewReader(strings.NewReader(keys)), NoInput: keys == "",
		Hostname: func() (string, error) { return d.Name, nil },
		Describe: func(h rapp.SyncHealth) []string { return dapp.Describe(h, true) }}
	var err error
	if args[0] == "item" {
		e := d.Engine
		err = (&sspres.CLI{Service: d.List, Out: b, Compare: cli.Compare, In: bufio.NewReader(strings.NewReader(keys)), Terminal: keys != "",
			PreviewDelete: func(name string) sspres.DeleteCheck {
				p := e.PreviewDelete(rdomain.ItemName(name))
				return sspres.DeleteCheck{Text: p.Text, Token: p.Token, Refused: p.Refused, Ask: p.Ask}
			},
			DeleteFile: func(name, token string) sspres.DeleteReply {
				ans := e.DeleteFile(rdomain.ItemName(name), token)
				return sspres.DeleteReply{Text: ans.Text, Refused: ans.Refused}
			}}).Run(args[1:])
	} else {
		err = cli.Run(args[0], args[1:])
	}
	say("[%s] $ tomonari %s", d.Name, strings.Join(args, " "))
	if s := strings.TrimRight(b.String(), "\n"); s != "" {
		say("%s", s)
	}
	if err != nil {
		say("tomonari: %v", err)
	}
}

func (d *pc) cat(p string) {
	c, _ := d.Read(p)
	say("%s", strings.TrimRight(c, "\n"))
}

func main() {
	const md = "/home/u/.claude/CLAUDE.md"
	const second = "/home/u/work/CLAUDE.md"
	w := rinfra.NewWorld()
	desk := wire(w, w.AddDevice("desk", "my-passphrase"))
	laptop := wire(w, w.AddDevice("laptop", "my-passphrase"))
	text := "# 共通の指示\n- 回答は日本語\n"

	section("add")
	desk.Write(md, text)
	desk.run("", "item", "add", "claude-md", md)
	w.Settle()
	laptop.run("", "item", "set-location", "claude-md", md)
	took, _ := w.Until(time.Minute, func() bool { return laptop.Has(md, text) })
	say("（%s 後）laptop の %s：", took, md)
	laptop.cat(md)

	section("propagate")
	text += "- 3 行で要約する\n"
	desk.Write(md, text)
	say("[desk] CLAUDE.md に「- 3 行で要約する」を書き足して保存")
	took, _ = w.Until(time.Minute, func() bool { return laptop.Has(md, text) })
	say("（%s 後）laptop の CLAUDE.md：", took)
	laptop.cat(md)

	section("local")
	desk.run("", "item", "set-location", "claude-md", second)
	w.Settle()
	desk.Offline()
	text += "- 図は HTML で作る\n"
	desk.Write(second, text)
	say("[desk]（ネットが切れている）%s に「- 図は HTML で作る」を書き足して保存", second)
	took, _ = w.Until(5*time.Second, func() bool { return desk.Has(md, text) })
	say("（%s 後）%s にも同じ中身が写った。送り待ち %d 件", took, md, desk.Engine.QueueLength())
	desk.Online()
	took, _ = w.Until(time.Minute, func() bool { return laptop.Has(md, text) })
	say("ネットがつながってから %s 後、laptop にも届いた", took)

	section("newest")
	desk.Offline()
	laptop.Offline()
	laptop.Write(md, text+"- 箇条書きを使う\n")
	say("laptop が、ネットの切れた間に「- 箇条書きを使う」を書き足した")
	w.Step(10 * time.Minute)
	text += "- 敬語で書く\n"
	desk.Write(md, text)
	say("10 分後、desk も、ネットの切れた間に「- 敬語で書く」を書き足した")
	desk.Online()
	w.Settle()
	laptop.Online()
	took, _ = w.Until(time.Minute, func() bool { return laptop.Has(md, text) })
	say("つながって %s 後：新しい方（desk の中身）に両方がそろった", took)
	for _, n := range []*pc{desk, laptop} {
		say("%s に出たデスクトップの知らせ：%d 件", n.Name, n.notes.Count())
		for _, b := range n.notes.Bodies {
			say("  %s", b)
		}
	}
	laptop.run("", "versions", "claude-md")

	section("choose")
	third := wire(w, w.NewDevice("tablet"))
	third.Write(md, "# この PC だけの指示\n- 英語で答える\n")
	if err := third.Setup("my-passphrase"); err != nil {
		panic(err)
	}
	third.run("", "join", "--name", "tablet")
	third.run("s\n", "item", "set-location", "claude-md", md)
	took, _ = w.Until(time.Minute, func() bool { return third.Has(md, text) })
	say("（%s 後）tablet の CLAUDE.md が、共有の中身になった", took)

	section("absent")
	desk.Remove(md)
	say("[desk] rm で CLAUDE.md を消した（tomonari の消す操作ではない）")
	took, _ = w.Until(time.Minute, func() bool { return desk.Has(md, text) })
	say("（%s 後）desk の CLAUDE.md が、共有の中身で作り直された。laptop の CLAUDE.md は消えていない=%v", took, laptop.Has(md, text))

	section("rename")
	tmp := md + ".tmp"
	desk.Write(tmp, text)
	desk.Remove(md)
	say("[desk] ほかのプログラムが、CLAUDE.md を消して、別名で書いたファイルを付け替えようとしている（この瞬間 CLAUDE.md は無い）")
	w.Step(time.Second)
	desk.Write(md, text)
	desk.Remove(tmp)
	say("（1 秒後）付け替えが終わった")
	w.Settle()
	say("desk の CLAUDE.md は付け替えたとおり=%v、laptop の CLAUDE.md は消えていない=%v", desk.Has(md, text), laptop.Has(md, text))

	section("restore")
	desk.run("y\n", "item", "delete", "claude-md")
	w.Until(time.Minute, func() bool { return laptop.Missing(md) })
	say("laptop の CLAUDE.md も無くなった")
	desk.run("", "item", "list")
	w.Step(10 * 24 * time.Hour)
	say("（10 日後）")
	laptop.run("", "restore", "claude-md")
	took, _ = w.Until(time.Minute, func() bool { return desk.Has(md, text) && laptop.Has(md, text) })
	say("（%s 後）desk と laptop の CLAUDE.md が、消す前の中身に戻った", took)

	section("refuse")
	desk.Offline()
	desk.run("", "item", "delete", "claude-md", "--yes")
	desk.Online()
	say("laptop の CLAUDE.md は残っている=%v", laptop.Has(md, text))

	section("vault")
	n := 0
	for k, o := range w.Cloud.Objects() {
		if n < 4 && (strings.HasPrefix(k, "f/") || strings.HasPrefix(k, "e/")) {
			say("%s  （%d バイト、先頭 %x…）", k, len(o.Data), o.Data[:12])
			n++
		}
	}
	for _, s := range []string{"claude-md", "回答は日本語", md} {
		say("保管庫を平文で探す「%s」→ 見つかった=%v", s, w.VaultHasPlain(s))
	}

	section("devices")
	laptop.Stopped = true
	desk.run("", "remove-device", "laptop")
	desk.run("", "devices")
	laptop.Stopped = false
	w.Settle()
	laptop.run("", "status")

	section("list")
	const git = "/home/u/.gitconfig"
	desk.Write(git, "[user]\n\tname = u\n")
	desk.run("", "item", "add", "gitconfig", git)
	w.Settle()
	desk.run("", "item", "list")

	section("later")
	third.Write(git, "[user]\n\tname = tablet\n")
	third.run("\n", "item", "set-location", "gitconfig", git)
	third.run("", "pending")
	third.run("", "choose", "gitconfig", "--shared")
	took, _ = w.Until(time.Minute, func() bool { return third.Has(git, "[user]\n\tname = u\n") })
	say("（%s 後）tablet の .gitconfig が、共有の中身になった", took)

	section("unset")
	desk.run("", "item", "unset-location", "claude-md", second)
	desk.Write(second, text+"- ここだけの指示\n")
	w.Step(time.Minute)
	say("[desk] %s に「- ここだけの指示」を書き足して保存（1 分後）", second)
	say("%s にも書かれた=%v、tablet にも書かれた=%v", md, !desk.Has(md, text), !third.Has(md, text))

	section("remove")
	desk.run("", "item", "remove", "gitconfig")
	w.Step(time.Minute)
	say("（1 分後）.gitconfig が残っている：desk=%v、tablet=%v", !desk.Missing(git), !third.Missing(git))
	desk.run("", "item", "list")

	section("leave")
	third.run("", "leave")
	say("tablet の CLAUDE.md が残っている=%v", !third.Missing(md))
	desk.run("", "devices")
	desk.Settings.Saved, desk.Settings.Set = rapp.Settings{Bucket: "my-tomonari-bucket", Region: "ap-northeast-1"}, true
	desk.run("", "status")

	section("first")
	w2 := rinfra.NewWorld()
	first := wire(w2, w2.NewDevice("desk"))
	cli := &rpres.CLI{Engine: first.Engine, Vault: first.Vault, Sleep: w2.Step, Out: &out, NoInput: true, Hostname: func() (string, error) { return "desk", nil },
		ReadSecret: func(p string) (string, error) { say("%s", p); return "my-passphrase", nil }}
	say("[desk] $ tomonari setup --bucket my-tomonari-bucket --region ap-northeast-1")
	if err := cli.Run("setup", []string{"--bucket", "my-tomonari-bucket", "--region", "ap-northeast-1"}); err != nil {
		say("tomonari: %v", err)
	}
	first.run("", "join")

	section("profile")
	w3 := rinfra.NewWorld()
	home := wire(w3, w3.NewDevice("desk"))
	home.Settings.Profiles = map[string]*rinfra.FakeProfile{"": {}, "work": {}, "private": {OtherAccount: true}}
	home.Vault.Engine, home.Engine.Reconnect, home.Tolerant = home.Engine, home.Vault.Connect, true
	setup := func(args ...string) {
		shown := make([]string, len(args))
		for i, a := range args {
			if shown[i] = a; a == "" {
				shown[i] = `""`
			}
		}
		say("[desk] $ tomonari setup %s", strings.Join(shown, " "))
		c := &rpres.CLI{Engine: home.Engine, Vault: home.Vault, Out: &out, NoInput: true, ReadSecret: func(p string) (string, error) { say("%s", p); return "my-passphrase", nil }}
		if err := c.Run("setup", args); err != nil {
			say("tomonari: %v", err)
		}
	}
	setup("--bucket", "my-tomonari-bucket", "--region", "ap-northeast-1", "--profile", "work")
	home.run("", "join")
	w3.Settle()
	home.run("", "status")
	setup("--profile", "wrok")
	setup("--profile", "private")
	home.run("", "status")

	section("mount")
	w4 := rinfra.NewWorld()
	surface := wire(w4, w4.AddDevice("surface", "my-passphrase"))
	tower := wire(w4, w4.AddDevice("tower", "my-passphrase"))
	const pooled = "/mnt/pool/configs/.claude/settings.json"
	surface.FS.Mount("/mnt/pool", "fuse.mergerfs")
	surface.Write(pooled, "{\"theme\": \"dark\"}\n")
	surface.run("", "item", "add", "claude-setting", pooled)
	w4.Settle()
	tower.run("", "item", "set-location", "claude-setting", "/home/u/.claude/settings.json")
	w4.Settle()
	surface.Tolerant = true // 見回りの誤り（マウントが外れている）を、試験の場で止めずに続ける
	surface.FS.Unmount("/mnt/pool")
	say("[surface] /mnt/pool のマウントが外れた")
	w4.Step(70 * time.Second)
	surface.run("", "status")
	say("tower の settings.json は残っている=%v", !tower.Missing("/home/u/.claude/settings.json"))
	surface.FS.Mount("/mnt/pool", "fuse.mergerfs")
	w4.Settle()
	surface.run("", "status")

	fmt.Print(out.String())
}
