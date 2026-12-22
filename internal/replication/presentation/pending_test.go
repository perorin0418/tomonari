package presentation_test

import (
	"bufio"
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	"github.com/perorin0418/tomonari/internal/replication/presentation"
)

const loc = "/home/u/.claude/CLAUDE.md"

// terminal は、PC B で打つ端末のコマンドです。常駐は試験の場の中で動き、待つ間に時計が進みます。
func terminal(w *rinfra.World, d *rinfra.Device, input string) (*presentation.CLI, *bytes.Buffer) {
	out := &bytes.Buffer{}
	return &presentation.CLI{Engine: d.Engine, Vault: d.Vault, Sleep: w.Step, Out: out, In: bufio.NewReader(strings.NewReader(input)),
		Hostname: func() (string, error) { return d.Name, nil }, NoInput: input == ""}, out
}

func differing() (w *rinfra.World, a, b *rinfra.Device) {
	w = rinfra.NewWorld()
	a, b = w.AddDevice("desk", "P1"), w.AddDevice("laptop", "P1")
	a.Write(loc, "title\nshared-line\n")
	a.AddItem("a", loc)
	w.Settle()
	w.Step(time.Hour)
	b.Write(loc, "title\nlocal-line\n")
	return w, a, b
}

// AC-0009-39-TERMINAL-CHOOSE
func TestAC_0009_39_TerminalChoose(t *testing.T) {
	w, a, b := differing()
	c, out := terminal(w, b, "1\n")
	start := w.Clock.Now()
	if err := b.SetLocation("a", loc); err != nil {
		t.Fatal(err)
	}
	err := c.Compare("a")
	waited := w.Clock.Now().Sub(start)
	took, ok := w.Until(time.Minute, func() bool { return a.Has(loc, "title\nlocal-line\n") })
	s := out.String()
	t.Logf("実際: 誤り=%v、示すまで=%s、PC A に届くまで=%s（%v）、表示=\n%s", err, waited, took, ok, s)
	if err != nil || waited > 30*time.Second || !ok {
		t.Fatal("30 秒以内に示されないか、選んだ中身が PC A に届きません")
	}
	for _, want := range []string{"-local-line", "+shared-line", "更新 2026-01-05", "desk で作った中身"} {
		if !strings.Contains(s, want) {
			t.Errorf("差分と時刻に %q がありません", want)
		}
	}
}

// AC-0009-40-TERMINAL-TIMEOUT
func TestAC_0009_40_TerminalTimeout(t *testing.T) {
	w, _, b := differing()
	b.Offline()
	w.Settle()
	c, out := terminal(w, b, "1\n")
	start := w.Clock.Now()
	if err := b.SetLocation("a", loc); err != nil {
		t.Fatal(err)
	}
	err := c.Compare("a")
	waited := w.Clock.Now().Sub(start)
	items, _, _ := b.List.List()
	s := out.String()
	t.Logf("実際: 誤り=%v、待った長さ=%s、置き場所=%v、表示=\n%s", err, waited, items[0].Locations, s)
	if err != nil || waited != 30*time.Second || len(items[0].Locations) != 1 {
		t.Fatal("30 秒で終わらないか、置き場所の指定が残っていません")
	}
	for _, want := range []string{"保管庫につながっていない", "tomonari pending", "tomonari choose"} {
		if !strings.Contains(s, want) {
			t.Errorf("表示に %q がありません", want)
		}
	}
}

// AC-0009-46-NO-INPUT
func TestAC_0009_46_NoInput(t *testing.T) {
	w, a, b := differing()
	c, out := terminal(w, b, "")
	if err := b.SetLocation("a", loc); err != nil {
		t.Fatal(err)
	}
	err := c.Compare("a")
	w.Settle()
	s := out.String()
	t.Logf("実際: 誤り=%v、選び待ち=%v、A=%v、表示=\n%s", err, b.IsPending("a"), a.Has(loc, "title\nshared-line\n"), s)
	if err != nil || !b.IsPending("a") || !b.Has(loc, "title\nlocal-line\n") {
		t.Fatal("選び待ちのまま残っていません")
	}
	for _, want := range []string{"■ a", loc, "tomonari choose <名前> --local", "tomonari choose <名前> --shared"} {
		if !strings.Contains(s, want) {
			t.Errorf("表示に %q がありません", want)
		}
	}
	if strings.Contains(s, "どれを使いますか") {
		t.Error("答えられない端末で問い返しました")
	}
}

// 後で選ぶ：pending で見て、choose で共有を選び、versions で見て、restore --version で戻す（端末のコマンドの通し）。
func TestLaterCommands(t *testing.T) {
	w, _, b := differing()
	_ = b.SetLocation("a", loc)
	w.Settle()
	c, out := terminal(w, b, "")
	if err := c.Run("pending", nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Run("choose", []string{"a", "--shared"}); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	if !b.Has(loc, "title\nshared-line\n") {
		t.Fatal("共有の中身になりません")
	}
	vs, err := b.Engine.Versions("a")
	if err != nil || len(vs) != 1 {
		t.Fatalf("選ばなかった中身が残っていません：%v %v", vs, err)
	}
	if err := c.Run("versions", []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if err := c.Run("restore", []string{"a"}); err == nil || !strings.Contains(out.String(), vs[0].ID) {
		t.Fatalf("版を選ぶよう示されません：%v", err)
	}
	if err := c.Run("restore", []string{"a", "--version", vs[0].ID}); err != nil {
		t.Fatal(err)
	}
	t.Logf("実際: 戻した後=%v、表示=\n%s", b.Has(loc, "title\nlocal-line\n"), out.String())
	if !b.Has(loc, "title\nlocal-line\n") {
		t.Fatal("版に戻りません")
	}
	for _, args := range [][]string{{"choose", "a"}, {"choose", "a", "--shared", "--local", loc}, {"versions"}, {"restore"}, {"pending", "a", "b"}} {
		if err := c.Run(args[0], args[1:]); err == nil || !strings.Contains(err.Error(), "使い方が違います") {
			t.Errorf("%v が受け付けられました：%v", args, err)
		}
	}
}

// 設定の決まりは、端末と画面で同じ口が確かめる：空の合言葉、初めての保管庫の 2 回目の確かめ、2 回の食い違い。
func TestSetupRules(t *testing.T) {
	w := rinfra.NewWorld()
	d := w.NewDevice("desk")
	ask := func(answers ...string) error {
		c, _ := terminal(w, d, "")
		c.ReadSecret = func(string) (string, error) {
			if len(answers) == 0 {
				return "", os.ErrClosed
			}
			a := answers[0]
			answers = answers[1:]
			return a, nil
		}
		return c.Run("setup", []string{"--bucket", "tomonari-test", "--region", "ap-northeast-1"})
	}
	empty, differ, before := ask(" "), ask("P1", "P2"), d.Settings.Set
	ok := ask("P1", "P1")
	again := w.NewDevice("laptop")
	d = again
	second, wrong := ask("P1"), ask("P9")
	t.Logf("実際: 空=%v、食い違い=%v、そのとき設定を残した=%v、2 回同じ=%v、2 台目=%v、違う合言葉=%v", empty, differ, before, ok, second, wrong)
	if empty == nil || differ == nil || before || ok != nil || second != nil || wrong == nil || errors.Is(wrong, os.ErrClosed) {
		t.Fatal("合言葉の確かめ方が違います")
	}
}
