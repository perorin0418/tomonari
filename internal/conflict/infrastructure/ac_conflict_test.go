package infrastructure_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/conflict/application"
	"github.com/perorin0418/tomonari/internal/conflict/domain"
	cinfra "github.com/perorin0418/tomonari/internal/conflict/infrastructure"
	cpres "github.com/perorin0418/tomonari/internal/conflict/presentation"
	rdomain "github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

const (
	La = "/home/u/a.txt"
	Lb = "/home/u/b.txt"
)

type pc struct {
	*rinfra.Device
	svc   *application.Service
	notes *rinfra.CountingNotifier
}

func wire(d *rinfra.Device) *pc {
	n := &rinfra.CountingNotifier{}
	svc := &application.Service{Host: cinfra.EngineHost{Engine: d.Engine}, Notifier: n, Store: &application.MemoryReviews{}}
	d.Events.Forward = svc
	return &pc{Device: d, svc: svc, notes: n}
}

// world は、PC A と PC B が項目 a と b を同期している試験の場を作ります。
func world(t *testing.T) (*rinfra.World, *pc, *pc) {
	t.Helper()
	w := rinfra.NewWorld()
	a := wire(w.AddDevice("desk", "P1"))
	b := wire(w.AddDevice("laptop", "P1"))
	a.Write(La, "a1")
	a.Write(Lb, "b1")
	a.AddItem("a", La)
	a.AddItem("b", Lb)
	w.Settle()
	_ = b.SetLocation("a", La)
	_ = b.SetLocation("b", Lb)
	if _, ok := w.Until(time.Minute, func() bool { return b.Has(La, "a1") && b.Has(Lb, "b1") }); !ok {
		t.Fatal("前提：PC B に届きません")
	}
	return w, a, b
}

// stopped は、a が PC B でぶつかりとして止まった試験の場を作ります（A は a2、B は a3 に書き換え）。
func stopped(t *testing.T) (*rinfra.World, *pc, *pc, domain.Conflict) {
	t.Helper()
	w, a, b := world(t)
	b.Offline()
	a.Write(La, "a2\nshared\n")
	b.Write(La, "a3\nshared\n")
	w.Settle()
	b.Online()
	w.Settle()
	c, err := b.svc.Find("a")
	if err != nil {
		t.Fatalf("前提：a が止まっていません：%v", err)
	}
	return w, a, b, c
}

func ids(c domain.Conflict) []string { return strings.Split(application.SeenToken(c), ",") }

// AC-0003-14-CHOICES
func TestAC_0003_14_Choices(t *testing.T) {
	w, a, b, c := stopped(t)
	vaultBefore, _ := rinfra.VersionAt(c, "vault")
	err := b.svc.Choose(c, application.Choice{Kind: domain.ChooseVersion, VersionID: "h:0000", Seen: ids(c)})
	w.Settle()
	again, _ := b.svc.Find("a")
	vaultAfter, _ := rinfra.VersionAt(again, "vault")
	t.Logf("実際: 誤り=%v、A=%q、B=%q、保管庫の版 %s→%s", err, mustRead(a.Device, La), mustRead(b.Device, La), vaultBefore.ID, vaultAfter.ID)
	if err == nil || !a.Has(La, "a2\nshared\n") || !b.Has(La, "a3\nshared\n") || vaultBefore.ID != vaultAfter.ID {
		t.Fatal("示していない版が受け付けられたか、置き場所が変わりました")
	}
}

func mustRead(d *rinfra.Device, p string) string { s, _ := d.Read(p); return s }

// AC-0003-01-STOP
func TestAC_0003_01_Stop(t *testing.T) {
	w, a, b := world(t)
	b.Offline()
	a.Write(La, "A-version")
	b.Write(La, "B-version")
	b.Write(Lb, "b2")
	w.Settle()
	b.Online()
	_, bArrived := w.Until(time.Minute, func() bool { return a.Has(Lb, "b2") })
	w.Settle()
	vault := ""
	if c, err := b.svc.Find("a"); err == nil {
		if v, ok := rinfra.VersionAt(c, "vault"); ok {
			vault = string(v.Content)
		}
	}
	t.Logf("実際: a が止まった=%v、A=%q、B=%q、保管庫=%q、b が A に届いた=%v", b.IsStopped("a"), mustRead(a.Device, La), mustRead(b.Device, La), vault, bArrived)
	if !b.IsStopped("a") || !a.Has(La, "A-version") || !b.Has(La, "B-version") || vault != "A-version" || !bArrived {
		t.Fatal("ぶつかりで止まらないか、ほかの項目が止まりました")
	}
}

// AC-0003-02-DELETE-VS-EDIT
func TestAC_0003_02_DeleteVsEdit(t *testing.T) {
	w, a, b := world(t)
	b.Offline()
	a.Remove(La)
	b.Write(La, "edited")
	w.Settle()
	b.Online()
	w.Settle()
	t.Logf("実際: a が止まった=%v、B のファイル=%q、A に無い=%v", b.IsStopped("a"), mustRead(b.Device, La), a.Missing(La))
	if !b.IsStopped("a") || !b.Has(La, "edited") || !a.Missing(La) {
		t.Fatal("消したのと書き換えたのがぶつかりになりません")
	}
}

// AC-0003-15-FETCH
func TestAC_0003_15_Fetch(t *testing.T) {
	w, _, _ := world(t)
	c := wire(w.AddDevice("third", "P1"))
	w.Settle()
	_ = c.SetLocation("a", La)
	took, ok := w.Until(time.Minute, func() bool { return c.Has(La, "a1") })
	t.Logf("実際: 置かれるまで=%s（%v）、ぶつかり=%v", took, ok, c.IsStopped("a"))
	if !ok || c.IsStopped("a") {
		t.Fatal("保管庫の版が置かれません")
	}
}

// AC-0003-16-PUSH
func TestAC_0003_16_Push(t *testing.T) {
	w, a, _ := world(t)
	a.AddItem("new")
	w.Settle()
	c := wire(w.AddDevice("third", "P1"))
	w.Settle()
	c.Write("/home/u/new.txt", "from-c")
	_ = c.SetLocation("new", "/home/u/new.txt")
	_ = a.SetLocation("new", "/home/u/new.txt")
	took, ok := w.Until(time.Minute, func() bool { return a.Has("/home/u/new.txt", "from-c") })
	t.Logf("実際: 保管庫に置かれ、PC A に届くまで=%s（%v）", took, ok)
	if !ok {
		t.Fatal("保管庫に置かれないか、ほかの PC に届きません")
	}
}

// AC-0003-17-RESET
func TestAC_0003_17_Reset(t *testing.T) {
	w, a, _ := world(t)
	c := wire(w.AddDevice("third", "P1"))
	w.Settle()
	_ = c.SetLocation("a", La)
	w.Until(time.Minute, func() bool { return c.Has(La, "a1") })
	_, _ = c.List.UnsetLocation("a", La)
	w.Settle()
	a.Write(La, "a-new")
	w.Settle()
	_ = c.SetLocation("a", La)
	w.Settle()
	t.Logf("実際: 止まった=%v、C のファイル=%q", c.IsStopped("a"), mustRead(c.Device, La))
	if !c.IsStopped("a") || !c.Has(La, "a1") {
		t.Fatal("そろった版が無いまま中身が違うぶつかりにならないか、上書きされました")
	}
}

// AC-0003-03-NEW-PC
func TestAC_0003_03_NewPC(t *testing.T) {
	w, _, _ := world(t)
	c := wire(w.NewDevice("third"))
	_ = c.Setup("P1")
	c.Write(La, "different")
	_ = c.Join()
	w.Settle()
	_ = c.SetLocation("a", La)
	w.Settle()
	t.Logf("実際: 止まった=%v、C のファイル=%q", c.IsStopped("a"), mustRead(c.Device, La))
	if !c.IsStopped("a") || !c.Has(La, "different") {
		t.Fatal("新しい PC で違う中身が止まらないか、上書きされました")
	}
}

// AC-0003-12-NEW-PC-SAME
func TestAC_0003_12_NewPCSame(t *testing.T) {
	w, _, _ := world(t)
	c := wire(w.NewDevice("third"))
	_ = c.Setup("P1")
	c.Write(La, "a1")
	_ = c.Join()
	w.Settle()
	_ = c.SetLocation("a", La)
	w.Settle()
	t.Logf("実際: 止まった=%v、通知=%d", c.IsStopped("a"), c.notes.Count())
	if c.IsStopped("a") || c.notes.Count() != 0 {
		t.Fatal("同じ中身なのに止まりました")
	}
}

// AC-0003-13-RELIST-NEW
func TestAC_0003_13_RelistNew(t *testing.T) {
	w, a, b := world(t)
	_, _ = a.List.Remove("a")
	w.Settle()
	a.Write(La, "A-left")
	b.Write(La, "B-left")
	w.Settle()
	_, _ = a.List.Add("a")
	w.Settle()
	w.Settle()
	stoppedSomewhere := a.IsStopped("a") || b.IsStopped("a")
	var c domain.Conflict
	if cc, err := b.svc.Find("a"); err == nil {
		c = cc
	} else if cc, err := a.svc.Find("a"); err == nil {
		c = cc
	}
	t.Logf("実際: 止まった=%v、そろった版を使った=%v（識別 %s）", stoppedSomewhere, c.Base != nil, c.ID)
	if !stoppedSomewhere || c.Base != nil {
		t.Fatal("前にそろっていた版を使わずに止まりません")
	}
}

// AC-0003-04-LONG-OFFLINE
func TestAC_0003_04_LongOffline(t *testing.T) {
	w, a, b := world(t)
	a.Offline()
	b.Remove(La)
	w.Settle()
	w.Step(31 * 24 * time.Hour)
	a.Online()
	w.Settle()
	t.Logf("実際: A で止まった=%v、B に作られた=%v", a.IsStopped("a"), !b.Missing(La))
	if !a.IsStopped("a") || !b.Missing(La) {
		t.Fatal("長く切れていた PC で止まらないか、ほかの PC に作られました")
	}
}

// AC-0003-05-NOTIFY
func TestAC_0003_05_Notify(t *testing.T) {
	w, a, b, c := stopped(t)
	w.Settle()
	w.Settle()
	w.Settle()
	a.Write(La, "a4\n") // 選んでいる間に変わる → 拒まれて見せ直される
	w.Settle()
	err := b.svc.Choose(c, application.Choice{Kind: domain.ChooseVersion, VersionID: c.Versions[0].ID, Seen: ids(c)})
	w.Settle()
	t.Logf("実際: 拒まれた=%v、見せ直した回数（写しの知らせ）=%d、拒んだ回数=%d、B で頼まれた通知=%d（%q）",
		err != nil, len(b.Events.Detected), len(b.Events.Rejected), b.notes.Count(), b.notes.Bodies)
	if err == nil || len(b.Events.Detected) < 2 || len(b.Events.Rejected) != 1 || b.notes.Count() != 1 || !strings.Contains(b.notes.Bodies[0], "a（") {
		t.Fatal("通知が 1 回だけではありません")
	}
}

// AC-0003-06-SHOW
func TestAC_0003_06_Show(t *testing.T) {
	_, _, b, _ := stopped(t)
	var buf bytes.Buffer
	err := (&cpres.CLI{Service: b.svc, Out: &buf}).Conflicts("")
	out := buf.String()
	t.Logf("実際: 誤り=%v、ぶつかりを見るコマンドの表示=\n%s", err, out)
	if err != nil || !strings.Contains(out, "■ a（設定ファイル）") || !strings.Contains(out, "@@") || !(strings.Contains(out, "-a3") || strings.Contains(out, "+a3")) {
		t.Fatal("行ごとの差分が示されません")
	}
}

// AC-0003-18-SHOW-BINARY
func TestAC_0003_18_ShowBinary(t *testing.T) {
	w, a, b := world(t)
	b.Offline()
	a.Write(La, "text")
	b.WriteBytes(La, []byte{0xff, 0xfe, 0x00, 0x81})
	w.Settle()
	b.Online()
	w.Settle()
	c, err := b.svc.Find("a")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	_ = (&cpres.CLI{Service: b.svc, Out: &buf}).Conflicts("a")
	out := buf.String()
	sum := sha256.Sum256([]byte{0xff, 0xfe, 0x00, 0x81})
	want := hex.EncodeToString(sum[:])
	t.Logf("実際: 表示=\n%s\n期待する SHA-256=%s", out, want)
	_ = c
	if !strings.Contains(out, "4 バイト、SHA-256 "+want) {
		t.Fatal("大きさと SHA-256 が示されません")
	}
}

// AC-0003-07-CHOOSE
func TestAC_0003_07_Choose(t *testing.T) {
	w, a, b, c := stopped(t)
	v, _ := rinfra.VersionAt(c, La) // PC B の版
	err := b.svc.Choose(c, application.Choice{Kind: domain.ChooseVersion, VersionID: v.ID, Seen: ids(c)})
	took, ok := w.Until(time.Minute, func() bool { return a.Has(La, "a3\nshared\n") && b.Has(La, "a3\nshared\n") })
	t.Logf("実際: 誤り=%v、すべての置き場所が PC B の版になるまで=%s（%v）、止めが解けた=%v", err, took, ok, !b.IsStopped("a"))
	if err != nil || !ok || b.IsStopped("a") {
		t.Fatal("選んだ版が届かないか、止めが解けません")
	}
}

// AC-0003-08-MERGED
func TestAC_0003_08_Merged(t *testing.T) {
	w, a, b, c := stopped(t)
	merged := "a2+a3\nshared\n"
	err := b.svc.Choose(c, application.Choice{Kind: domain.ChooseMerged, Merged: []byte(merged), Seen: ids(c)})
	_, ok := w.Until(time.Minute, func() bool { return a.Has(La, merged) && b.Has(La, merged) })
	t.Logf("実際: 誤り=%v、すべての置き場所が合わせた中身=%v", err, ok)
	if err != nil || !ok {
		t.Fatal("手で合わせた中身が届きません")
	}
}

// AC-0003-09-CHOOSE-DELETE
func TestAC_0003_09_ChooseDelete(t *testing.T) {
	w, a, b, c := stopped(t)
	chosenAt := w.Clock.Now()
	err := b.svc.Choose(c, application.Choice{Kind: domain.ChooseDelete, Seen: ids(c)})
	_, ok := w.Until(time.Minute, func() bool { return a.Missing(La) && b.Missing(La) })
	w.Step(29*24*time.Hour + 23*time.Hour - time.Minute)
	rerr := a.Engine.Restore("a")
	t.Logf("実際: 誤り=%v、すべての置き場所で無い=%v、選んでから %s で戻す→誤り=%v", err, ok, w.Clock.Now().Sub(chosenAt), rerr)
	if err != nil || !ok || rerr != nil {
		t.Fatal("消すを選んでも消えないか、30 日以内に戻せません")
	}
}

func onFile(key string, err error) error {
	if strings.HasPrefix(key, "f/") {
		return err
	}
	return nil
}

// AC-0003-09-CHOOSE-DELETE（消した印が届いた後に作り直されていても、覚えた消す前の版を捨てない）
func TestAC_0003_09_ChooseDeleteRecreated(t *testing.T) {
	w, a, b, c := stopped(t)
	b.Trouble.ReplyErr = func(key string) error { return onFile(key, rdomain.ErrOffline) }
	err := b.svc.Choose(c, application.Choice{Kind: domain.ChooseDelete, Seen: ids(c)})
	b.Trouble.ReplyErr = nil
	b.Offline()
	_, gone := w.Until(time.Minute, func() bool { return a.Missing(La) })
	a.Write(La, "recreated\n")
	w.Settle()
	b.Online()
	w.Settle()
	c2, ferr := b.svc.Find("a")
	if !gone || ferr != nil {
		t.Fatalf("前提：消えないか、止まっていません：%v・%v", gone, ferr)
	}
	mine, _ := rinfra.VersionAt(c2, "vault")
	err2 := b.svc.Choose(c2, application.Choice{Kind: domain.ChooseVersion, VersionID: mine.ID, Seen: ids(c2)})
	w.Settle()
	n := backups(w)
	t.Logf("実際: 消すを選んだときの誤り=%v、選び直した誤り=%v、保管庫の消す前の版=%d、A=%q", err, err2, n, mustRead(a.Device, La))
	if err == nil || err2 != nil || n != 1 || !a.Has(La, "recreated\n") {
		t.Fatal("消す前の版が失われました")
	}
}

func backups(w *rinfra.World) int {
	n := 0
	for k := range w.Cloud.Objects() {
		if strings.HasPrefix(k, "b/") {
			n++
		}
	}
	return n
}

// INV-0105（「消す」が届かなかったら、覚えた消す前の版は送らない。消していないファイルの版が戻せるように見えてしまうため）
func TestChooseDeleteNotSent(t *testing.T) {
	w, a, b, c := stopped(t)
	b.Trouble.PutErr = func(key string) error { return onFile(key, rdomain.ErrOffline) }
	err := b.svc.Choose(c, application.Choice{Kind: domain.ChooseDelete, Seen: ids(c)})
	b.Trouble.PutErr = nil
	w.Settle()
	c, _ = b.svc.Find("a")
	v, _ := rinfra.VersionAt(c, La)
	err2 := b.svc.Choose(c, application.Choice{Kind: domain.ChooseVersion, VersionID: v.ID, Seen: ids(c)})
	w.Settle()
	t.Logf("実際: 消すを選んだときの誤り=%v、版を選んだときの誤り=%v、保管庫の消す前の版=%d、送り待ち=%d", err, err2, backups(w), b.Engine.QueueLength())
	if err == nil || err2 != nil || backups(w) != 0 || b.Engine.QueueLength() != 0 || !a.Has(La, "a3\nshared\n") {
		t.Fatal("消していないファイルの消す前の版を送ったか、選んだ版が届きません")
	}
}

// AC-0003-09-CHOOSE-DELETE（消した印は届いたのに、消す前の版の送り・消した印の応答が途切れても、戻せる）
func TestAC_0003_09_ChooseDeleteCut(t *testing.T) {
	for name, trouble := range map[string]func(*rinfra.VaultTrouble){
		"消す前の版の送りが途切れる": func(v *rinfra.VaultTrouble) {
			v.PutErr = func(key string) error {
				if strings.HasPrefix(key, "b/") {
					return rdomain.ErrOffline
				}
				return nil
			}
		},
		"消した印の応答が途切れる": func(v *rinfra.VaultTrouble) {
			v.ReplyErr = func(key string) error { return onFile(key, rdomain.ErrOffline) }
		},
		"消した印の応答が途切れ、自動の送り直しが条件に外れる": func(v *rinfra.VaultTrouble) {
			v.ReplyErr = func(key string) error { return onFile(key, rdomain.ErrPrecondition) }
		},
	} {
		w, a, b, c := stopped(t)
		trouble(b.Trouble)
		err := b.svc.Choose(c, application.Choice{Kind: domain.ChooseDelete, Seen: ids(c)})
		b.Trouble.PutErr, b.Trouble.ReplyErr = nil, nil
		_, ok := w.Until(time.Minute, func() bool { return a.Missing(La) && b.Missing(La) })
		w.Settle()
		rerr := a.Engine.Restore("a")
		got := mustRead(a.Device, La)
		t.Logf("実際: %s → 選んだときの誤り=%v、すべての置き場所で無い=%v、戻す→誤り=%v、中身=%q", name, err, ok, rerr, got)
		if !ok || rerr != nil || got != "a2\nshared\n" {
			t.Fatal("消す前の版が失われました")
		}
	}
}

// AC-0003-10-STALE-CHOICE（変わった側の版を選んでも、コマンドが新しい版と見た版の印を見せ直す）
func TestAC_0003_10_StaleChoiceShown(t *testing.T) {
	for _, place := range []string{La, "vault"} {
		w, a, b, c := stopped(t)
		a.Write(La, "a-newer\n")
		w.Settle()
		w.Settle()
		pick := ""
		for i, v := range c.Versions {
			if v.Place == place {
				pick = strconv.Itoa(i + 1)
			}
		}
		var buf bytes.Buffer
		err := (&cpres.CLI{Service: b.svc, Out: &buf}).Resolve("a", application.SeenToken(c), pick, "", false)
		again, _ := b.svc.Find("a")
		out := buf.String()
		t.Logf("実際: %s の版を選ぶ→誤り=%v、表示=\n%s", place, err, out)
		if !errors.Is(err, rdomain.ErrResolutionRejected) || !strings.Contains(out, "a-newer") || !strings.Contains(out, "見た版の印: "+application.SeenToken(again)) || !a.Has(La, "a-newer\n") {
			t.Fatal("新しい版が見せ直されません")
		}
	}
}

// AC-0003-06-SHOW（末尾の改行だけが違う版・片方が消した版でも、違いが分かる）
func TestAC_0003_06_ShowEdges(t *testing.T) {
	v := func(s string) domain.FileVersion { return domain.FileVersion{Exists: true, Content: []byte(s)} }
	newline := cinfra.UnifiedDiff("x", "y", v("k\nz\n"), v("k\nz"))
	gone := cinfra.UnifiedDiff("x", "y", v("k\nz\n"), domain.FileVersion{})
	t.Logf("実際: 末尾の改行だけが違う=\n%s\n片方が消した=\n%s", newline, gone)
	if !strings.Contains(newline, "-z\n+z\n\\ ") || !strings.Contains(gone, "- k\n- z\n+ （消した）\n") {
		t.Fatal("違いが示されません")
	}
}

// AC-0003-10-STALE-CHOICE
func TestAC_0003_10_StaleChoice(t *testing.T) {
	w, a, b, c := stopped(t)
	a.Write(La, "a-newer\n")
	w.Settle()
	v, _ := rinfra.VersionAt(c, La)
	err := b.svc.Choose(c, application.Choice{Kind: domain.ChooseVersion, VersionID: v.ID, Seen: ids(c)})
	w.Settle()
	again, _ := b.svc.Find("a")
	vault, _ := rinfra.VersionAt(again, "vault")
	t.Logf("実際: 拒まれた=%v、A=%q、B=%q、見せ直した保管庫の版=%q", err != nil, mustRead(a.Device, La), mustRead(b.Device, La), string(vault.Content))
	if err == nil || !a.Has(La, "a-newer\n") || !b.Has(La, "a3\nshared\n") || string(vault.Content) != "a-newer\n" {
		t.Fatal("古い版を見て選んだ結果が拒まれないか、見せ直されません")
	}
	// 見せ直した版を見て、選び直せる。
	v2, _ := rinfra.VersionAt(again, La)
	err2 := b.svc.Choose(again, application.Choice{Kind: domain.ChooseVersion, VersionID: v2.ID, Seen: ids(again)})
	_, ok := w.Until(time.Minute, func() bool { return a.Has(La, "a3\nshared\n") && b.Has(La, "a3\nshared\n") })
	t.Logf("実際: 見せ直した後に選び直す→誤り=%v、すべての置き場所がそろった=%v", err2, ok)
	if err2 != nil || !ok {
		t.Fatal("見せ直した後に選び直せません")
	}
}

// AC-0003-11-ELSEWHERE
func TestAC_0003_11_Elsewhere(t *testing.T) {
	// PC C が先に送り、ネットから切れていた PC A と PC B が同じ中身に書き換えていたので、両方で同じぶつかりとして止まる。
	w, a, b := world(t)
	c := wire(w.AddDevice("third", "P1"))
	w.Settle()
	if err := c.SetLocation("a", La); err != nil {
		t.Fatal(err)
	}
	w.Until(time.Minute, func() bool { return c.Has(La, "a1") })
	a.Offline()
	b.Offline()
	c.Write(La, "from-c")
	a.Write(La, "same")
	b.Write(La, "same")
	w.Settle()
	a.Online()
	b.Online()
	w.Settle()
	ca, errA := a.svc.Find("a")
	cb, errB := b.svc.Find("a")
	if errA != nil || errB != nil || ca.ID != cb.ID {
		t.Fatalf("前提：両方で同じぶつかりとして止まっていません：%v %v（%s / %s）", errA, errB, ca.ID, cb.ID)
	}
	v, _ := rinfra.VersionAt(ca, La) // PC B の版と同じ中身
	err := a.svc.Choose(ca, application.Choice{Kind: domain.ChooseVersion, VersionID: v.ID, Seen: ids(ca)})
	took, ok := w.Until(time.Minute, func() bool { return !b.IsStopped("a") })
	left, _ := b.svc.List()
	t.Logf("実際: 誤り=%v、PC B で止めが解けるまで=%s（%v）、PC B のぶつかりの一覧=%d 件", err, took, ok, len(left))
	if err != nil || !ok || len(left) != 0 {
		t.Fatal("ほかの PC で選んだ結果で止めが解けません")
	}
}

// entryStopped は、PC A が外した印付き、PC B が形の誤った中身の、a の記載のぶつかりを作ります（PC A で止まる）。
func entryStopped(t *testing.T) (*rinfra.World, *pc, *pc, domain.Conflict) {
	t.Helper()
	w, a, b := world(t)
	a.Offline()
	b.Offline()
	_, _ = a.List.Remove("a")
	b.Write(rinfra.EntryPath("a"), "tomonari-entry 1\nname zzz\nremoved false\n")
	w.Settle()
	b.Online()
	w.Settle()
	a.Online()
	w.Settle()
	list, _ := a.svc.List()
	for _, c := range list {
		if c.Item == "a" && domain.IsEntry(c) {
			return w, a, b, c
		}
	}
	t.Fatal("前提：記載のぶつかりで止まっていません")
	return nil, nil, nil, domain.Conflict{}
}

// AC-0001-27-ENTRY-CHOICES-ONLY（ぶつかりの解決の選び方の決まりを通す）
func TestAC_0001_27_EntryChoicesViaReview(t *testing.T) {
	_, a, _, c := entryStopped(t)
	before := mustRead(a.Device, rinfra.EntryPath("a"))
	e1 := a.svc.Choose(c, application.Choice{Kind: domain.ChooseMerged, Merged: []byte("x"), Seen: ids(c)})
	e2 := a.svc.Choose(c, application.Choice{Kind: domain.ChooseDelete, Seen: ids(c)})
	t.Logf("実際: 手で合わせた中身→%v、消す→%v、記載が変わらない=%v、まだ止まっている=%v", e1, e2, mustRead(a.Device, rinfra.EntryPath("a")) == before, a.IsStopped("a"))
	if e1 == nil || e2 == nil || !strings.Contains(e1.Error(), "示した版のどれかだけ") || !strings.Contains(e2.Error(), "示した版のどれかだけ") || !a.IsStopped("a") {
		t.Fatal("項目の記載のぶつかりで、示した版以外が選べました")
	}
}

// AC-0001-25-ENTRY-CHOICES（ぶつかりの解決を通して、PC B の形の誤った版を選ぶ）
func TestAC_0001_25_EntryChoicesViaReview(t *testing.T) {
	w, a, b, c := entryStopped(t)
	bad, _ := rinfra.VersionAt(c, "vault")
	err := a.svc.Choose(c, application.Choice{Kind: domain.ChooseVersion, VersionID: bad.ID, Seen: ids(c)})
	w.Settle()
	_, pa, _ := a.List.List()
	t.Logf("実際: 誤り=%v、A・B の記載が選んだ版=%v/%v、A の状態の表示=%v、A の記載の誤りの通知=%d、a の項目のぶつかりの通知=%d",
		err, a.Has(rinfra.EntryPath("a"), string(bad.Content)), b.Has(rinfra.EntryPath("a"), string(bad.Content)), pa, a.BadNotes.Count(), a.notes.Count())
	if err != nil || !a.Has(rinfra.EntryPath("a"), string(bad.Content)) || !b.Has(rinfra.EntryPath("a"), string(bad.Content)) || len(pa) != 1 || a.BadNotes.Count() != 1 {
		t.Fatal("選んだ形の誤った版が、形の誤りとして扱われません")
	}
}

// newPCWithDeletedFile は、PC A で a を消した後に、a のファイルが残っている新しい PC C を加えた試験の場を作ります。
func newPCWithDeletedFile(t *testing.T) (*rinfra.World, *pc, *pc) {
	t.Helper()
	w, a, _ := world(t)
	a.Remove(La)
	w.Settle()
	c := wire(w.NewDevice("third"))
	_ = c.Setup("P1")
	c.Write(La, "left-on-new-pc")
	_ = c.Join()
	w.Settle()
	_ = c.SetLocation("a", La)
	w.Settle()
	return w, a, c
}

// AC-0003-19-DELETED-ELSEWHERE
func TestAC_0003_19_DeletedElsewhere(t *testing.T) {
	w, a, c := newPCWithDeletedFile(t)
	w.Step(time.Minute)
	t.Logf("実際: 止まった=%v、C のファイル=%q、1 分たって A に作られた=%v", c.IsStopped("a"), mustRead(c.Device, La), !a.Missing(La))
	if !c.IsStopped("a") || !c.Has(La, "left-on-new-pc") || !a.Missing(La) {
		t.Fatal("ほかの PC で消したファイルが、止まらずに戻りました")
	}
	// PC C の版を選ぶと、PC A にも届く。
	cf, _ := c.svc.Find("a")
	v, _ := rinfra.VersionAt(cf, La)
	err := c.svc.Choose(cf, application.Choice{Kind: domain.ChooseVersion, VersionID: v.ID, Seen: ids(cf)})
	took, ok := w.Until(time.Minute, func() bool { return a.Has(La, "left-on-new-pc") })
	t.Logf("実際: PC C の版を選ぶ→誤り=%v、PC A に届くまで=%s（%v）", err, took, ok)
	if err != nil || !ok {
		t.Fatal("PC C の版を選んでも届きません")
	}
	// 消すを選ぶと、PC C の a が無くなり、選んだ時刻から 30 日戻せる。
	w2, _, c2 := newPCWithDeletedFile(t)
	cf2, _ := c2.svc.Find("a")
	chosen := w2.Clock.Now()
	err2 := c2.svc.Choose(cf2, application.Choice{Kind: domain.ChooseDelete, Seen: ids(cf2)})
	_, gone := w2.Until(time.Minute, func() bool { return c2.Missing(La) })
	w2.Step(29 * 24 * time.Hour)
	rerr := c2.Engine.Restore("a")
	t.Logf("実際: 消すを選ぶ→誤り=%v、C で無くなった=%v、選んでから %s で戻す→誤り=%v", err2, gone, w2.Clock.Now().Sub(chosen), rerr)
	if err2 != nil || !gone || rerr != nil {
		t.Fatal("消すを選んだ結果が違います")
	}
}

// AC-0003-21-DELETED-LONG-AGO
func TestAC_0003_21_DeletedLongAgo(t *testing.T) {
	w, a, _ := world(t)
	a.Remove(La)
	w.Settle()
	w.Step(32 * 24 * time.Hour)
	left := 0
	h := a.Engine.Cipher.ObjectName("config", "a")
	for k := range w.Cloud.Objects() {
		if k == "f/"+h || strings.HasPrefix(k, "b/"+h+"/") {
			left++
		}
	}
	c := wire(w.NewDevice("third"))
	_ = c.Setup("P1")
	c.Write(La, "old-on-new-pc")
	_ = c.Join()
	w.Settle()
	_ = c.SetLocation("a", La)
	took, ok := w.Until(time.Minute, func() bool { return a.Has(La, "old-on-new-pc") })
	t.Logf("実際: 32 日後に保管庫に残っていた a の版・印=%d、ぶつかり=%v、PC A に届くまで=%s（%v）", left, c.IsStopped("a"), took, ok)
	if left != 0 || c.IsStopped("a") || !ok {
		t.Fatal("消した記録が消えた後に加えた PC のファイルが、配られません")
	}
}

// AC-0003-20-DELETED-NOTHING-LOCAL
func TestAC_0003_20_DeletedNothingLocal(t *testing.T) {
	w, a, _ := world(t)
	a.Remove(La)
	w.Settle()
	c := wire(w.AddDevice("third", "P1"))
	w.Settle()
	_ = c.SetLocation("a", La)
	w.Settle()
	created, stopped := !c.Missing(La), c.IsStopped("a")
	c.Write(La, "made-on-c")
	_, ok := w.Until(time.Minute, func() bool { return a.Has(La, "made-on-c") })
	t.Logf("実際: C に作られた=%v、ぶつかり=%v、その後 C で作ったファイルが A に届いた=%v", created, stopped, ok)
	if created || stopped || !ok {
		t.Fatal("消した印だけのとき、消した状態でそろいません")
	}
}

// AC-0003-05-NOTIFY（ほかの PC で選んだ結果に、この PC の版が入っておらず止め直したときは、もう一度通知する。人の答え）
func TestAC_0003_05_RenotifyOnRestop(t *testing.T) {
	// PC C が先に送り、ネットから切れていた PC A と PC B がそれぞれ違う中身に書き換えたので、両方で止まる。
	w, a, b := world(t)
	c := wire(w.AddDevice("third", "P1"))
	w.Settle()
	_ = c.SetLocation("a", La)
	w.Until(time.Minute, func() bool { return c.Has(La, "a1") })
	a.Offline()
	b.Offline()
	c.Write(La, "from-c")
	a.Write(La, "from-a")
	b.Write(La, "from-b")
	w.Settle()
	a.Online()
	b.Online()
	w.Settle()
	ca, errA := a.svc.Find("a")
	if errA != nil || !b.IsStopped("a") {
		t.Fatalf("前提：両方で止まっていません：%v", errA)
	}
	before := b.notes.Count()
	// PC A で PC A の版を選ぶ。PC B の版（from-b）は、その選んだ結果に入っていない。
	v, _ := rinfra.VersionAt(ca, La)
	err := a.svc.Choose(ca, application.Choice{Kind: domain.ChooseVersion, VersionID: v.ID, Seen: ids(ca)})
	w.Settle()
	cb, _ := b.svc.Find("a")
	t.Logf("実際: 誤り=%v、PC B はまだ止まっている=%v、止め直した識別=%s、PC B の通知 %d→%d、取り下げ=%d", err, b.IsStopped("a"), cb.ID, before, b.notes.Count(), len(b.Events.Withdrew))
	if err != nil || !b.IsStopped("a") || b.notes.Count() != before+1 || len(b.Events.Withdrew) == 0 {
		t.Fatal("止め直したときに、もう一度通知されません")
	}
}

// AC-0003-07-CHOOSE（選んだ結果をこの PC の置き場所に書けなかったときも、選んだ結果は古い版で上書きされず、書けるようになったら届く）
func TestAC_0003_07_ChooseWhenLocalWriteFails(t *testing.T) {
	w, a, b, c := stopped(t)
	v, _ := rinfra.VersionAt(c, La) // PC B の版
	b.FS.FailWrite = map[string]bool{La: true}
	// PC B で、保管庫の版（PC A の版）を選ぶが、PC B の置き場所には書けない。
	vv, _ := rinfra.VersionAt(c, "vault")
	err := b.svc.Choose(c, application.Choice{Kind: domain.ChooseVersion, VersionID: vv.ID, Seen: ids(c)})
	w.Settle()
	w.Settle()
	stillChosen := a.Has(La, "a2\nshared\n")
	b.FS.FailWrite = nil
	_, ok := w.Until(time.Minute, func() bool { return b.Has(La, "a2\nshared\n") })
	t.Logf("実際: 誤り=%v、書けない間も A は選んだ版のまま=%v、書けるようになって B に届いた=%v、B の古い版=%q", err, stillChosen, ok, v.Content)
	if !errors.Is(err, domain.ErrResolvedLocalWrite) || !stillChosen || !ok {
		t.Fatal("書けなかった置き場所の古い版で、選んだ結果が上書きされました")
	}
}
