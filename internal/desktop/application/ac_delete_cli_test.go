package application_test

import (
	"bufio"
	"fmt"
	"strings"
	"testing"
	"time"

	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rdomain "github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	ssapp "github.com/perorin0418/tomonari/internal/syncset/application"
	sspres "github.com/perorin0418/tomonari/internal/syncset/presentation"
)

// 消す操作の端末のコマンド tomonari item delete（FEAT-0017 の REQ-0017-01・POL-0009）の受入基準。
// 端末から実行したかどうかと標準入力・標準出力を差し替え、終了コードは、main と同じく誤りを返したら 1 とします
// （spec/detail/features.md の「受入基準の検査のしかた」）。

const delL1 = "/home/u/.claude/CLAUDE.md"

// delPair は、PC A と PC B が項目 a を同期している試験の場です。
func delPair(t *testing.T) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.AddDevice("laptop", "P1")
	a.Write(delL1, "v1")
	a.AddItem("a", delL1)
	w.Settle()
	if err := b.SetLocation("a", delL1); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.Until(time.Minute, func() bool { return b.Has(delL1, "v1") }); !ok {
		t.Fatal("前提：PC B に a が届きません")
	}
	return w, a, b
}

// term は、d の端末で tomonari item <args> を打ち、標準出力と終了コードを返します。input は標準入力、terminal は端末かです。
type termRun struct {
	out     string
	code    int
	deletes int // 消す口を呼んだ回数
}

func runItem(d *rinfra.Device, input string, terminal bool, args ...string) termRun {
	var out strings.Builder
	c := deleteCLI(d.List, d.Engine, bufio.NewReader(strings.NewReader(input)), &out, terminal)
	r := termRun{}
	del := c.DeleteFile
	c.DeleteFile = func(name, token string, paths []string) sspres.DeleteReply {
		r.deletes++
		return del(name, token, paths)
	}
	if err := c.Run(args); err != nil {
		fmt.Fprintln(&out, "tomonari:", err) // main は標準エラーに出して、終了コード 1 で終える
		r.code = 1
	}
	r.out = out.String()
	return r
}

// AC-0017-01-COMMAND-YES
func TestAC_0017_01_CommandYes(t *testing.T) {
	for _, answer := range []string{"Y", "y", "yes", "YES"} {
		t.Run(answer, func(t *testing.T) {
			w, a, b := delPair(t)
			confirm := a.PreviewDelete("a").Text
			r := runItem(a, answer+"\n", true, "delete", "a")
			atAnswer := a.Missing(delL1)
			took, ok := w.Until(time.Minute, func() bool { return b.Missing(delL1) })
			t.Logf("実際: 出力=%q、終了コード=%d、答えた時点で A に無い=%v、PC B で無くなるまで=%s（%v）", r.out, r.code, atAnswer, took, ok)
			ci, ai, di := strings.Index(r.out, confirm), strings.Index(r.out, "消しますか [y/N]"), strings.Index(r.out, "a の設定ファイルを消しました")
			if r.code != 0 || ci < 0 || ai < ci || di < ai || !atAnswer || !ok {
				t.Fatal("確かめの文・問い・「消した」の文が順に出ないか、全 PC から消えないか、終了コードが 0 ではありません")
			}
		})
	}
}

// AC-0017-02-COMMAND-NO
func TestAC_0017_02_CommandNo(t *testing.T) {
	for name, input := range map[string]string{"n": "n\n", "空の答え": "\n", "はい": "はい\n", "答えずに入力が終わった": ""} {
		t.Run(name, func(t *testing.T) {
			w, a, b := delPair(t)
			r := runItem(a, input, true, "delete", "a")
			w.Settle()
			t.Logf("実際: 出力=%q、終了コード=%d、消す口の呼び出し=%d、A=%v、B=%v", r.out, r.code, r.deletes, a.Has(delL1, "v1"), b.Has(delL1, "v1"))
			if r.code != 0 || !strings.Contains(r.out, "消していません") || r.deletes != 0 || !a.Has(delL1, "v1") || !b.Has(delL1, "v1") {
				t.Fatal("消えたか、「消していません」と出ないか、終了コードが 0 ではありません")
			}
		})
	}
}

// AC-0017-03-COMMAND-NOT-TERMINAL
func TestAC_0017_03_CommandNotTerminal(t *testing.T) {
	w, a, b := delPair(t)
	first := runItem(a, "y\n", false, "delete", "a")
	w.Settle()
	kept := a.Has(delL1, "v1") && b.Has(delL1, "v1")
	second := runItem(a, "", false, "delete", "a", "--yes")
	_, ok := w.Until(time.Minute, func() bool { return a.Missing(delL1) && b.Missing(delL1) })
	t.Logf("実際: 1 回目=%q（終了コード %d、消えていない=%v）、2 回目=%q（終了コード %d、全 PC から消えた=%v）", first.out, first.code, kept, second.out, second.code, ok)
	if first.code != 1 || !strings.Contains(first.out, "--yes を付けてください") || !kept || first.deletes != 0 {
		t.Fatal("1 回目に理由を示して断らないか、消えました")
	}
	if second.code != 0 || strings.Contains(second.out, "[y/N]") || !ok {
		t.Fatal("2 回目に聞かずに全 PC から消えません")
	}
}

// AC-0017-05-CONFIRM-TEXT（端末の文が、写しの確かめの口の文と同じ）
func TestAC_0017_05_ConfirmTextTerminal(t *testing.T) {
	_, a, _ := delPair(t)
	confirm := a.PreviewDelete("a").Text
	r := runItem(a, "n\n", true, "delete", "a")
	t.Logf("実際: 写しの確かめの文=%q、端末の出力=%q", confirm, r.out)
	if !strings.HasPrefix(r.out, confirm+"\n") || strings.Contains(r.out, "写す") {
		t.Fatal("端末に、写しの確かめの文がそのまま出ていません")
	}
}

// AC-0017-07-REFUSE-STATES（コマンドの終了コード）・AC-0017-17-VAULT-FAIL（コマンドの終了コード）
func TestAC_0017_07_17_RefuseExitCode(t *testing.T) {
	cases := map[string]func(w *rinfra.World, a *rinfra.Device) string{
		"一覧に無い名前": func(w *rinfra.World, a *rinfra.Device) string { return "z" },
		"入れ替え待ちの停止": func(w *rinfra.World, a *rinfra.Device) string {
			_ = a.Engine.RequestHold("新しい版に入れ替えています")
			return "a"
		},
		"消した印の書き込みが 4 回続けてぶつかる": func(w *rinfra.World, a *rinfra.Device) string {
			a.Trouble.PutErr = func(key string) error {
				if strings.HasPrefix(key, "f/") {
					return rdomain.ErrPrecondition
				}
				return nil
			}
			return "a"
		},
	}
	for name, prep := range cases {
		t.Run(name, func(t *testing.T) {
			_, a, _ := delPair(t)
			item := prep(nil, a)
			r := runItem(a, "", false, "delete", item, "--yes")
			t.Logf("実際: 出力=%q、終了コード=%d、A=%v", r.out, r.code, a.Has(delL1, "v1"))
			if r.code != 1 || !a.Has(delL1, "v1") {
				t.Fatal("断ったときの終了コードが 1 ではないか、変わりました")
			}
		})
	}
}

// AC-0017-20-PREVIEW-REFUSED
func TestAC_0017_20_PreviewRefused(t *testing.T) {
	t.Run("ネットが切れている", func(t *testing.T) {
		_, a, _ := delPair(t)
		a.Offline()
		r := runItem(a, "y\n", true, "delete", "a")
		t.Logf("実際: 出力=%q、終了コード=%d", r.out, r.code)
		if strings.Contains(r.out, "[y/N]") || !strings.Contains(r.out, "ネットにつながっていないので消せません") || r.code != 1 || !a.Has(delL1, "v1") {
			t.Fatal("聞かずに理由を示して終了コード 1 で終わりません")
		}
	})
	t.Run("ほかの PC が消していた", func(t *testing.T) {
		w, a, b := delPair(t)
		if ans := b.Delete("a"); ans.Text == "" {
			t.Fatal("前提：PC B で消せません")
		}
		w.Until(time.Minute, func() bool { return a.Missing(delL1) })
		r := runItem(a, "y\n", true, "delete", "a")
		t.Logf("実際: 出力=%q、終了コード=%d、消す口の呼び出し=%d", r.out, r.code, r.deletes)
		if strings.Contains(r.out, "[y/N]") || !strings.Contains(r.out, "すでに消えているか") || r.code != 0 || r.deletes != 0 {
			t.Fatal("聞かずに「消すファイルが無い」の文を出して終了コード 0 で終わりません")
		}
	})
}

// AC-0017-22-EXIT-CODES
func TestAC_0017_22_ExitCodes(t *testing.T) {
	t.Run("選び待ちで保管庫は消した印", func(t *testing.T) {
		w, a, b := delPair(t)
		_ = b.Delete("a")
		w.Until(time.Minute, func() bool { return a.Missing(delL1) })
		const l2 = "/home/u/work/CLAUDE.md"
		a.Write(l2, "x-content")
		_ = a.SetLocation("a", l2)
		w.Settle()
		if !a.IsPending("a") {
			t.Fatal("前提：a が PC A で選び待ちになっていません")
		}
		r := runItem(a, "", true, "delete", "a", "--yes")
		ended := !a.IsPending("a")
		t.Logf("実際: 出力=%q、終了コード=%d、消した後に選び待ちが終わった=%v", r.out, r.code, ended)
		if !strings.Contains(r.out, "この PC から消しました") || r.code != 0 {
			t.Fatal("「この PC だけ消した」で終了コード 0 になりません")
		}
		if !ended {
			t.Fatal("消した後も選び待ちのままです")
		}
	})
	t.Run("消す口が読んでいる間に新しい書き換え", func(t *testing.T) {
		w, a, _ := delPair(t)
		gets := 0
		a.Trouble.GetErr = func(key string) error {
			if strings.HasPrefix(key, "f/") {
				if gets++; gets == 2 { // 1 回目は確かめの口、2 回目が消す口
					w.Clock.Advance(2 * time.Second)
					a.Write(delL1, "newer")
				}
			}
			return nil
		}
		r := runItem(a, "", true, "delete", "a", "--yes")
		a.Trouble.GetErr = nil
		t.Logf("実際: 出力=%q、終了コード=%d", r.out, r.code)
		if !strings.Contains(r.out, "消さずに、書き換えた中身を全 PC に届けました") || r.code != 0 {
			t.Fatal("「手元の書き換えの方が新しいので消さなかった」で終了コード 0 になりません")
		}
	})
	t.Run("保管庫に版が無い", func(t *testing.T) {
		w := rinfra.NewWorld()
		a := w.AddDevice("desk", "P1")
		a.AddItem("a", delL1)
		w.Settle()
		r := runItem(a, "", true, "delete", "a", "--yes")
		t.Logf("実際: 出力=%q、終了コード=%d", r.out, r.code)
		if !strings.Contains(r.out, "すでに消えているか、まだどの PC からも共有されていません") || r.code != 0 {
			t.Fatal("「消すファイルが無い」で終了コード 0 になりません")
		}
	})
}

// AC-0017-24-NOT-YET-SENT
func TestAC_0017_24_NotYetSent(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	a.Stopped = true // 常駐が止まっていて、まだだれも送っていない
	a.Write(delL1, "local")
	a.AddItem("a", delL1)
	writes := w.Cloud.Writes
	r := runItem(a, "y\n", true, "delete", "a")
	t.Logf("実際: 出力=%q、終了コード=%d、A の a=%v、保管庫への書き込み=%d", r.out, r.code, a.Has(delL1, "local"), w.Cloud.Writes-writes)
	want := "この PC のファイルは残っています。消すときは、ファイルを直接消してください（いまは共有されていないので、消しても tomonari が作り直すことはありません。ほかの PC から中身が届いたときは、その中身が置かれます）"
	if !strings.Contains(r.out, "すでに消えているか、まだどの PC からも共有されていません") || !strings.Contains(r.out, want) {
		t.Fatal("答えの文が違います")
	}
	if strings.Contains(r.out, "[y/N]") || r.code != 0 || !a.Has(delL1, "local") || w.Cloud.Writes != writes {
		t.Fatal("聞いたか、終了コードが 0 でないか、ファイルか保管庫が変わりました")
	}
}

// AC-0017-29-WAITING-COMMAND
func TestAC_0017_29_WaitingCommand(t *testing.T) {
	w, a, b := delPair(t)
	slow := func(string) error { w.Clock.Advance(10 * time.Second); return nil }
	a.Trouble.GetErr, a.Trouble.PutErr = slow, slow
	r := runItem(a, "", true, "delete", "a", "--yes")
	a.Trouble.GetErr, a.Trouble.PutErr = nil, nil
	_, ok := w.Until(time.Minute, func() bool { return b.Missing(delL1) })
	wi, di := strings.Index(r.out, "消しています"), strings.Index(r.out, "a の設定ファイルを消しました")
	t.Logf("実際: 出力=%q、終了コード=%d、消す口の呼び出し=%d、PC B から消えた=%v", r.out, r.code, r.deletes, ok)
	if wi < 0 || di < wi || r.deletes != 1 || r.code != 0 || !ok {
		t.Fatal("「消しています」が答えの前に出ないか、消す口を 1 回だけ呼んでいないか、終了コードが 0 ではありません")
	}
}

// deleteCLI は、入口（cmd/tomonari の itemCLI）と同じ組み立てで、同期の一覧の端末のコマンドに写しの確かめの口と消す口を渡します。
func deleteCLI(list *ssapp.Service, e *rapp.Engine, in *bufio.Reader, out *strings.Builder, terminal bool) *sspres.CLI {
	return &sspres.CLI{
		Service: list, Out: out, Input: sspres.Input{In: in, NoInput: !terminal},
		PreviewDelete: func(name string, paths []string) sspres.DeleteCheck {
			p := e.PreviewDelete(rdomain.ItemName(name), paths...)
			return sspres.DeleteCheck{
				Text: p.Text, Token: p.Token, Refused: p.Refused, Ask: p.Ask, // 写しが決めたものを写すだけ
			}
		},
		DeleteFile: func(name, token string, paths []string) sspres.DeleteReply {
			ans := e.DeleteFile(rdomain.ItemName(name), token, paths...)
			return sspres.DeleteReply{Text: ans.Text, Refused: ans.Refused, Partial: ans.Partial}
		},
	}
}

// AC-0017-03-COMMAND-NOT-TERMINAL（補助：印として読むのは --yes だけで、-y や -foo は項目の名前か中のパスとして扱う。INV-0001）
func TestAC_0017_03_OnlyYesIsFlag(t *testing.T) {
	_, a, _ := delPair(t)
	short := runItem(a, "", false, "delete", "a", "-y")
	dash := runItem(a, "", false, "delete", "-foo")
	t.Logf("実際: delete a -y=%q（%d）、delete -foo=%q（%d）、A=%v", short.out, short.code, dash.out, dash.code, a.Has(delL1, "v1"))
	if short.code != 1 || !strings.Contains(short.out, "使い方の誤り") || short.deletes != 0 {
		t.Error("-y を --yes として読んだか、ファイルの項目に書いた中のパスを受け付けました")
	}
	if dash.code != 1 || !strings.Contains(dash.out, "-foo は一覧にありません") {
		t.Error("-foo を項目の名前として扱っていません")
	}
	if !a.Has(delL1, "v1") {
		t.Error("a が消えました")
	}
}

// AC-0017-03-COMMAND-NOT-TERMINAL（補助：-- より後ろは名前として読むので、--yes という名前の項目も消せる）
func TestAC_0017_03_DoubleDash(t *testing.T) {
	w, a, _ := delPair(t)
	const l2 = "/home/u/work/CLAUDE.md"
	a.Write(l2, "y1")
	a.AddItem("--yes", l2)
	w.Settle()
	r := runItem(a, "", false, "delete", "--yes", "--", "--yes")
	t.Logf("実際: 出力=%q、終了コード=%d、--yes の置き場所に無い=%v、a=%v", r.out, r.code, a.Missing(l2), a.Has(delL1, "v1"))
	if r.code != 0 || !strings.Contains(r.out, "--yes の設定ファイルを消しました") || !a.Missing(l2) || !a.Has(delL1, "v1") {
		t.Fatal("--yes という名前の項目を消せないか、ほかの項目が変わりました")
	}
}
