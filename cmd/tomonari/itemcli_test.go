package main

import (
	"bufio"
	"strings"
	"testing"
	"time"

	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// AC-0017-20-PREVIEW-REFUSED・AC-0017-01-COMMAND-YES（入口の組み立て：itemCLI が、写しの確かめの口・消す口の答えを、
// 答えの種類ごとにそのまま写すこと。窓・問いを出すかと、断ったかは、写しが決めたものを使う）
func TestAC_0017_20_ItemCLIAssembly(t *testing.T) {
	const l1 = "/home/u/.claude/CLAUDE.md"
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.AddDevice("laptop", "P1")
	a.Write(l1, "v1")
	a.AddItem("a", l1)
	w.Settle()
	_ = b.SetLocation("a", l1)
	w.Until(time.Minute, func() bool { return b.Has(l1, "v1") })
	var out strings.Builder
	c := itemCLI(a.List, a.Engine, nil, bufio.NewReader(strings.NewReader("")), &out, true)

	all := c.PreviewDelete("a", nil)
	want := a.PreviewDelete("a")
	a.Offline()
	refused := c.PreviewDelete("a", nil)
	refusedDel := c.DeleteFile("a", all.Token, nil)
	a.Online()
	done := c.DeleteFile("a", all.Token, nil)
	w.Settle()
	nothing := c.PreviewDelete("a", nil)
	t.Logf("実際: 消す=%+v、断る=%+v（消す口=%+v）、消した=%+v、消すファイルが無い=%+v", all, refused, refusedDel, done, nothing)
	if all.Text != want.Text || all.Token != want.Token || !all.Ask || all.Refused {
		t.Error("「消す」の答えを、そのまま写していません")
	}
	if !refused.Refused || refused.Ask || !refusedDel.Refused {
		t.Error("「断る」の答えを、そのまま写していません")
	}
	if done.Refused || !strings.Contains(done.Text, "消しました") {
		t.Error("「消した」の答えを、そのまま写していません")
	}
	if nothing.Refused || nothing.Ask || !strings.Contains(nothing.Text, "すでに消えているか") {
		t.Error("「消すファイルが無い」の答えを、そのまま写していません")
	}
}
