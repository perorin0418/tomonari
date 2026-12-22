package infrastructure_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// AC-0001-08-MERGE
func TestAC_0001_08_Merge(t *testing.T) {
	w, a, b := pair()
	w.Settle()
	a.Offline()
	b.Offline()
	w.Settle()
	a.AddItem("a")
	b.AddItem("b")
	w.Settle()
	a.Online()
	b.Online()
	within(t, w, "両方の一覧が a と b を持つ", func() bool {
		return a.ItemState("a") == "listed" && a.ItemState("b") == "listed" && b.ItemState("a") == "listed" && b.ItemState("b") == "listed"
	})
	t.Logf("実際: 通知 %s", notices(a, b))
	check(t, quiet(a, b), "一覧を合わせただけで通知しました")
}

// AC-0001-26-BOTH-RELIST
func TestAC_0001_26_BothRelist(t *testing.T) {
	w, a, b := pair()
	a.AddItem("a")
	w.Settle()
	_, _ = a.List.Remove("a")
	w.Settle()
	w.Step(time.Minute)
	was := a.ItemState("a") + "/" + b.ItemState("a")
	a.Offline()
	b.Offline()
	w.Settle()
	a.AddItem("a")
	w.Step(time.Minute)
	b.AddItem("a")
	w.Settle()
	a.Online()
	b.Online()
	w.Step(time.Minute)
	t.Logf("実際: 初め=%s、1 分後の状態 A=%s B=%s、通知 %s", was, a.ItemState("a"), b.ItemState("a"), notices(a, b))
	check(t, was == "removed/removed" && a.ItemState("a") == "listed" && b.ItemState("a") == "listed" && quiet(a, b), "両方で足し直した項目がそろいません")
}

// AC-0001-30-BAD-ENTRY-NEWER
func TestAC_0001_30_BadEntryNewer(t *testing.T) {
	w, a, b := pair()
	a.AddItem("a")
	w.Settle()
	_, _ = a.List.Remove("a")
	w.Settle()
	a.Offline()
	b.Offline()
	goTo(w, 10, 0)
	a.AddItem("a")
	goTo(w, 10, 5)
	b.Write(rinfra.EntryPath("a"), "{壊れた")
	w.Settle()
	a.Online()
	b.Online()
	w.Settle()
	t.Logf("実際: A=%s %q、B=%s %q", a.ItemState("a"), mustRead(a, rinfra.EntryPath("a")), b.ItemState("a"), mustRead(b, rinfra.EntryPath("a")))
	within(t, w, "どちらの PC でも a が記載の形の誤りになる", func() bool { return a.ItemState("a") == "invalid" && b.ItemState("a") == "invalid" })
	h := a.Engine.Health()
	a.AddItem("a")
	within(t, w, "もう一度足すと、どちらの PC でも直る", func() bool { return a.ItemState("a") == "listed" && b.ItemState("a") == "listed" })
	t.Logf("実際: PC A の様子の印（形の誤り）=%v", h.BadEntry)
	check(t, h.BadEntry, "記載の形の誤りの印が立ちません")
}

// AC-0001-31-UNSET-ONE
func TestAC_0001_31_UnsetOne(t *testing.T) {
	w, a, b := pair()
	a.Write(L1, "v1")
	a.AddItem("a", L1, L2)
	w.Settle()
	_ = b.SetLocation("a", L1)
	w.Settle()
	synced := a.Has(L2, "v1") && b.Has(L1, "v1")
	_, err := a.List.UnsetLocation("a", L2)
	a.Write(L1, "v2")
	within(t, w, "PC B に L1 の新しい中身が届く", func() bool { return b.Has(L1, "v2") })
	t.Logf("実際: 初めにそろっていた=%v、外す誤り=%v、A の L1=%q、A の L2=%q、保管庫=%q、B=%q", synced, err, mustRead(a, L1), mustRead(a, L2), vaultContent(w, a, "a"), mustRead(b, L1))
	check(t, synced && err == nil && a.Has(L2, "v1") && vaultContent(w, a, "a") == "v2", "外した置き場所が変わったか、残りの置き場所が同期しません")
}

// AC-0001-32-HELD
func TestAC_0001_32_Held(t *testing.T) {
	_, a, _ := pair()
	a.Write(L1, "v1")
	a.AddItem("a", L1)
	a.List.Refuse = func() error { return application.RefuseIfHeld(a.Engine.Store) } // 組み立て（cmd/tomonari）と同じ
	if err := a.Engine.RequestHold("新しい版への入れ替えを待っている"); err != nil {
		t.Fatal(err)
	}
	look := func() string {
		files, _ := a.FS.List(rinfra.EntryDir)
		s := ""
		for _, f := range files {
			s += fmt.Sprintf("%s=%s ", f, mustRead(a, rinfra.EntryPath(f)))
		}
		items, _, _ := a.List.List()
		return s + fmt.Sprintf("%+v", items)
	}
	before := look()
	if !strings.Contains(before, L1) {
		t.Fatalf("初めの一覧に置き場所がありません：%s", before)
	}
	ops := map[string]func() error{
		"b を足す":     func() error { _, err := a.List.Add("b"); return err },
		"a を外す":     func() error { _, err := a.List.Remove("a"); return err },
		"L2 を指定する":  func() error { _, err := a.List.SetLocation("a", L2); return err },
		"L1 の指定を外す": func() error { _, err := a.List.UnsetLocation("a", L1); return err },
	}
	for name, op := range ops {
		err := op()
		same := look() == before
		t.Logf("実際: %s：誤り=%v、一覧が変わらない=%v", name, err, same)
		check(t, err != nil && strings.Contains(err.Error(), "新しい版への入れ替えを待っている") && same, name+" が断られないか、一覧が変わりました")
	}
}

// AC-0006-29-JOIN-FROM-TRAY
func TestAC_0006_29_JoinFromTray(t *testing.T) {
	w := rinfra.NewWorld()
	tray, plain := w.NewBlankDevice("tray"), w.NewDevice("plain")
	tray.Engine.DaemonRunning = func() bool { return true }
	plain.Engine.DaemonRunning = func() bool { return false }
	w.Settle()
	if err := tray.Vault.Setup(rinfra.TestSettings(), "P1", "P1"); err != nil {
		t.Fatal(err)
	}
	if err := tray.Engine.Join("tray"); err != nil {
		t.Fatal(err)
	}
	if err := plain.Vault.Setup(rinfra.TestSettings(), "P1", ""); err != nil {
		t.Fatal(err)
	}
	if err := plain.Engine.Join("plain"); err != nil {
		t.Fatal(err)
	}
	t.Logf("実際: トレイのある PC の登録=%v・起動の頼み=%d、常駐の無い PC の登録=%v・起動の頼み=%d", tray.Autostart.Registered, tray.Autostart.Starts, plain.Autostart.Registered, plain.Autostart.Starts)
	check(t, tray.Autostart.Registered && tray.Autostart.Starts == 0, "トレイのある PC で、もう 1 つ常駐を動かしました")
	check(t, plain.Autostart.Registered && plain.Autostart.Starts == 1, "常駐の無い PC で、常駐を動かしません")
	tray.AddItem("a", L1)
	tray.Write(L1, "v1")
	_ = plain.SetLocation("a", L1)
	within(t, w, "トレイのある PC の常駐が、起動し直さずに同期を始める", func() bool {
		_ = plain.SetLocation("a", L1)
		return plain.Has(L1, "v1")
	})
}
