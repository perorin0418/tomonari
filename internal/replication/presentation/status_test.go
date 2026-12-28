package presentation_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	"github.com/perorin0418/tomonari/internal/replication/presentation"
)

// 同期できない場所を、状態を見るコマンドに出す受入基準（REQ-0002-11、POL-0161）。

const S = "/home/u/.claude/settings.json"

// unreadablePair は、PC A と PC B が項目 a を同期している試験の場を作ります。
func unreadablePair(t *testing.T) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.AddDevice("laptop", "P1")
	a.Tolerant, b.Tolerant = true, true
	a.Write(S, "v1")
	a.AddItem("a", S)
	w.Settle()
	if err := b.SetLocation("a", S); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.Until(time.Minute, func() bool { return b.Has(S, "v1") }); !ok {
		t.Fatal("前提：PC B に a が届きません")
	}
	return w, a, b
}

// status は、tomonari status の表示です。
func status(d *rinfra.Device) string {
	var out bytes.Buffer
	_ = (&presentation.CLI{Engine: d.Engine, Out: &out}).Status(false)
	return out.String()
}

// shown は、状態の表示に、項目 a の置き場所の行があるかを返します。
func shown(d *rinfra.Device) bool { return strings.Contains(status(d), S) }

// unreadableFor は、a の置き場所を読めないようにして、d だけ進めます。
func unreadable(a *rinfra.Device, on bool) {
	if on {
		a.FS.FailStat = map[string]bool{S: true}
	} else {
		a.FS.FailStat = nil
	}
}

// AC-0002-23-SHOWN-STATUS
func TestAC_0002_23_ShownStatus(t *testing.T) {
	w, a, b := unreadablePair(t)
	unreadable(a, true)
	w.Step(60 * time.Second)
	at60 := status(a)
	w.Step(6 * time.Second)
	at66 := status(a)
	var lines []string
	for _, l := range strings.Split(at66, "\n") {
		if strings.Contains(l, "同期できない") || strings.Contains(l, S) {
			lines = append(lines, l)
		}
	}
	text := strings.Join(lines, "\n")
	t.Logf("実際: 60 秒の表示に出る=%v、66 秒の表示=%q", strings.Contains(at60, S), text)
	t.Logf("実際: 通知 上書き=%d・選び待ち=%d・形の誤り=%d", a.OverwriteNotices(), a.PendingNotices(), a.BadNotes.Count())
	h := a.Engine.Health()
	menu := ""
	if len(h.UncopyablePlaces) == 1 {
		menu = h.UncopyablePlaces[0].Menu
	}
	t.Logf("実際: 同期の様子の印=%v、メニュー用の短い文=%q", h.Uncopyable, menu)
	if !h.Uncopyable || menu != "同期できない場所：a（.claude/settings.json、読めない。権限を確かめてください）" {
		t.Error("同期の様子に、同期できない場所の印かメニュー用の短い文がありません")
	}
	if strings.Contains(at60, S) {
		t.Error("1 分の時点で出ています")
	}
	for _, want := range []string{"a", S, "読めない", "権限を確かめる"} {
		if !strings.Contains(text, want) {
			t.Errorf("66 秒の表示に %q がありません", want)
		}
	}
	if strings.Contains(text, "写") {
		t.Error("表示に「写す」という語があります")
	}
	if a.OverwriteNotices()+a.PendingNotices()+a.BadNotes.Count()+b.OverwriteNotices() != 0 {
		t.Error("デスクトップ通知が頼まれました")
	}
	unreadable(a, false)
	took, ok := w.Until(5*time.Second, func() bool { return !shown(a) })
	t.Logf("実際: 読めるようにしてから表示から消えるまで=%s（%v）", took, ok)
	if !ok {
		t.Error("読めるようにしてから 5 秒以内に消えません")
	}
}

// AC-0002-24-SHOWN-BRIEF
func TestAC_0002_24_ShownBrief(t *testing.T) {
	w, a, _ := unreadablePair(t)
	seen := false
	watch := func(d time.Duration) {
		for end := w.Elapsed + d; w.Elapsed < end; {
			w.Step(500 * time.Millisecond)
			seen = seen || shown(a)
		}
	}
	unreadable(a, true)
	watch(30 * time.Second)
	unreadable(a, false)
	watch(5 * time.Second)
	unreadable(a, true)
	watch(40 * time.Second)
	t.Logf("実際: どこかの時点で表示に出た=%v", seen)
	if seen {
		t.Error("読めるようになったのに数え直していません")
	}
}

// AC-0002-33-SHOWN-CLEARED
func TestAC_0002_33_ShownCleared(t *testing.T) {
	for _, scene := range []struct {
		name string
		do   func(t *testing.T, w *rinfra.World, a, b *rinfra.Device)
	}{
		{"項目を一覧から外す", func(t *testing.T, w *rinfra.World, a, b *rinfra.Device) {
			if _, err := a.List.Remove("a"); err != nil {
				t.Fatal(err)
			}
		}},
		{"置き場所の指定を外す", func(t *testing.T, w *rinfra.World, a, b *rinfra.Device) {
			if _, err := a.List.UnsetLocation("a", S); err != nil {
				t.Fatal(err)
			}
		}},
		{"ほかの PC から外させる", func(t *testing.T, w *rinfra.World, a, b *rinfra.Device) {
			if err := b.Engine.RemoveOther("desk"); err != nil {
				t.Fatal(err)
			}
			w.Until(time.Minute, func() bool { return a.Engine.Membership().RemovedBy })
		}},
	} {
		t.Run(scene.name, func(t *testing.T) {
			w, a, b := unreadablePair(t)
			unreadable(a, true)
			w.Step(66 * time.Second)
			before := shown(a)
			scene.do(t, w, a, b)
			took, ok := w.Until(5*time.Second, func() bool { return !shown(a) })
			t.Logf("実際: 前に出ていた=%v、消えるまで=%s（%v）、表示=%q", before, took, ok, status(a))
			if !before || !ok {
				t.Error("5 秒以内に a の行が消えません")
			}
		})
	}
}

// AC-0002-34-SHOWN-MONOTONIC
func TestAC_0002_34_ShownMonotonic(t *testing.T) {
	w, a, _ := unreadablePair(t)
	unreadable(a, true)
	w.Step(10 * time.Second)
	a.Clock.Ahead += time.Hour // PC の時計（壁時計）を 1 時間進める
	w.Step(50 * time.Second)
	at60 := shown(a)
	w.Step(6 * time.Second)
	at66 := shown(a)
	t.Logf("実際: 60 秒の時点で出る=%v、66 秒の時点で出る=%v", at60, at66)
	if at60 || !at66 {
		t.Error("1 分を、PC の時計を合わせ直しても進み方の変わらない時計で数えていません")
	}
}
