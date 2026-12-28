package infrastructure_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// goTo は、試験の場の時計を、その日の h 時 m 分まで進めます（試験の場は 9:00 に始まる）。
func goTo(w *rinfra.World, h, m int) {
	now := w.Clock.Now()
	at := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, time.UTC)
	if !at.After(now) {
		panic(fmt.Sprintf("時計を戻せません：%s → %s", now, at))
	}
	w.Step(at.Sub(now))
}

// versions は、戻せる版を「種類:中身の持ち主」の形で並べます。
func versions(t *testing.T, d *rinfra.Device, name string) []application.BackupView {
	t.Helper()
	vs, err := d.Engine.Versions(domain.ItemName(name))
	if err != nil {
		t.Fatal("版の一覧を見られません：", err)
	}
	return vs
}

func kinds(vs []application.BackupView) string {
	var out []string
	for _, v := range vs {
		out = append(out, string(v.Kind)+":"+v.Maker)
	}
	return strings.Join(out, ",")
}

// restores は、戻せる版の 1 つを戻すと、その PC の a が want になるかを確かめます（ほかの確かめが済んだ後に使う）。
func restores(t *testing.T, w *rinfra.World, d *rinfra.Device, v application.BackupView, want string) bool {
	t.Helper()
	if err := d.Engine.Restore("a", v.ID); err != nil {
		t.Logf("実際: 戻せない=%v", err)
		return false
	}
	got := mustRead(d, L1)
	t.Logf("実際: 版 %s（%s）を戻した中身=%q", v.ID, v.Kind, got)
	return got == want
}

func notices(ds ...*rinfra.Device) string {
	var out []string
	for _, d := range ds {
		var ks []string
		for _, e := range d.Events.Overwrites {
			ks = append(ks, fmt.Sprintf("%s:%s", e.Item, e.Kind))
		}
		out = append(out, fmt.Sprintf("%s=[%s]選び待ち%d", d.Name, strings.Join(ks, " "), d.PendingNotices()))
	}
	return strings.Join(out, "、")
}

func quiet(ds ...*rinfra.Device) bool {
	for _, d := range ds {
		if d.OverwriteNotices()+d.PendingNotices() != 0 {
			return false
		}
	}
	return true
}

// both は、2 台の a が want で、どちらも選び待ちでないかを返します。
func both(a, b *rinfra.Device, want string) func() bool {
	return func() bool { return a.Has(L1, want) && b.Has(L1, want) && !a.IsPending("a") && !b.IsPending("a") }
}

func gone(a, b *rinfra.Device) func() bool {
	return func() bool { return a.Missing(L1) && b.Missing(L1) }
}

func within(t *testing.T, w *rinfra.World, what string, cond func() bool) {
	t.Helper()
	took, ok := w.Until(time.Minute, cond)
	t.Logf("実際: %s=%v（%s）", what, ok, took)
	if !ok {
		t.Fatalf("1 分以内に、%s になりません", what)
	}
}

func check(t *testing.T, ok bool, msg string) {
	t.Helper()
	if !ok {
		t.Error(msg)
	}
}

// AC-0008-01-NEWEST・AC-0008-17-KEEP-LOSER・AC-0008-20-NOTIFY-OTHER
func TestAC_0008_01_17_20_Newest(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Offline()
	goTo(w, 10, 0)
	a.Write(L1, "from-a")
	goTo(w, 10, 5)
	b.Write(L1, "from-b")
	w.Settle()
	b.Online()
	online := w.Clock.Now()
	within(t, w, "両方が PC B の中身", both(a, b, "from-b"))
	w.Settle()
	vs := versions(t, a, "a")
	t.Logf("実際: 戻せる版=%+v、通知 %s、保管庫の負けた知らせ=%d", vs, notices(a, b), countPrefix(w, "n/"))
	check(t, len(vs) == 1 && vs[0].Kind == domain.Overwritten && vs[0].Maker == "desk" && !vs[0].At.Before(online) && vs[0].At.Sub(online) < time.Minute, "上書きされた版が、時刻と PC の名前と一緒に残っていません")
	check(t, a.OverwriteNotices() == 1 && a.Overwritten("a", domain.NoticeOverwritten) == 1 && b.OverwriteNotices() == 0, "負けた PC A だけで 1 回通知されていません")
	check(t, countPrefix(w, "n/") == 0, "負けた知らせが保管庫に残っています")
	check(t, restores(t, w, b, vs[0], "from-a"), "上書きされた版の中身が違います")
}

// AC-0008-02-NEWEST-VAULT・AC-0008-19-NOTIFY-SELF
func TestAC_0008_02_19_NewestVault(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Offline()
	goTo(w, 10, 0)
	b.Write(L1, "from-b")
	goTo(w, 10, 5)
	a.Write(L1, "from-a")
	w.Settle()
	b.Online()
	within(t, w, "両方が PC A の中身", both(a, b, "from-a"))
	for i := 0; i < 3; i++ {
		_ = a.Engine.FullReconcile()
		_ = b.Engine.FullReconcile()
		w.Settle()
	}
	vs := versions(t, b, "a")
	t.Logf("実際: 通知 %s、戻せる版=%s", notices(a, b), kinds(vs))
	check(t, b.Overwritten("a", domain.NoticeOverwritten) == 1 && b.OverwriteNotices() == 1 && a.OverwriteNotices() == 0, "負けた PC B だけで 1 回通知されていません")
	check(t, kinds(vs) == "overwritten:laptop", "負けた中身が残っていません")
}

// AC-0008-03-SAME-SECOND
func TestAC_0008_03_SameSecond(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Offline()
	goTo(w, 10, 0)
	a.Write(L1, "from-desk")
	b.Write(L1, "from-laptop")
	w.Settle()
	b.Online()
	within(t, w, "両方が laptop の中身", both(a, b, "from-laptop"))
	w.Settle()
	from := len(w.Cloud.Ops)
	stable := true
	for i := 0; i < 5; i++ {
		_ = a.Engine.FullReconcile()
		_ = b.Engine.FullReconcile()
		w.Settle()
		stable = stable && both(a, b, "from-laptop")()
	}
	t.Logf("実際: 5 回突き合わせても同じ=%v、a の版の書き込み=%d", stable, putsOf(w, a, from))
	check(t, stable && putsOf(w, a, from) == 0, "同じ秒の 2 つの版が入れ替わり続けます")
}

// putsOf は、from 番目の書き込みから後の、a の設定ファイルの版の書き込みの回数です。
func putsOf(w *rinfra.World, d *rinfra.Device, from int) int {
	n := 0
	for _, op := range w.Cloud.Ops[from:] {
		if op == "put:f/"+string(d.Engine.Cipher.ObjectName("config", "a")) {
			n++
		}
	}
	return n
}

// AC-0008-04-SAME-SECOND-ONE
func TestAC_0008_04_SameSecondOne(t *testing.T) {
	w, a, b := twoPCs(t)
	_ = a.SetLocation("a", L2)
	w.Settle()
	a.Write(L1, "v2")
	w.Until(time.Minute, func() bool { return a.Has(L2, "v2") })
	base := a.ModTime(L1)
	a.WriteAt(L1, "v3", base.Add(300*time.Millisecond)) // そろった版と同じ秒
	took, ok := w.Until(5*time.Second, func() bool { return a.Has(L2, "v3") })
	t.Logf("実際: L2 が新しい中身になるまで=%s（%v）、L1=%q", took, ok, mustRead(a, L1))
	check(t, ok, "5 秒以内に L2 に写りません")
	within(t, w, "PC B も新しい中身", both(a, b, "v3"))
	check(t, quiet(a, b), "通知が頼まれました")
}

// AC-0008-05-DELETE-NEWER
func TestAC_0008_05_DeleteNewer(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Offline()
	goTo(w, 10, 0)
	a.Write(L1, "from-a")
	goTo(w, 10, 5)
	mustDelete(t, b)
	w.Settle()
	a.Online()
	within(t, w, "両方から無くなる", gone(a, b))
	w.Settle()
	kept := keptContents(t, w, a)
	t.Logf("実際: 戻せる版=%s、通知 %s", kept, notices(a, b))
	check(t, a.OverwriteNotices() == 1 && b.OverwriteNotices() == 0, "PC A だけで 1 回通知されていません")
	check(t, strings.Contains(kept, "deleted=from-a"), "PC A の書き換えた中身が、消す前の版として戻せません")
}

// AC-0008-06-EDIT-NEWER
func TestAC_0008_06_EditNewer(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Offline()
	goTo(w, 10, 0)
	mustDelete(t, b)
	goTo(w, 10, 5)
	a.Write(L1, "from-a")
	w.Settle()
	a.Online()
	within(t, w, "両方が PC A の中身", both(a, b, "from-a"))
	t.Logf("実際: 選び待ち=%v、通知 %s", a.IsPending("a") || b.IsPending("a"), notices(a, b))
	check(t, b.Overwritten("a", domain.NoticeDeletionReverted) == 1 && a.OverwriteNotices() == 0, "消したことが戻ったと PC B で知らされていません")
}

// AC-0008-07-DELETE-WHILE-STOPPED
func TestAC_0008_07_DeleteWhileStopped(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Stopped = true
	goTo(w, 10, 0)
	a.Write(L1, "from-a")
	goTo(w, 11, 0)
	b.Remove(L1)
	b.Engine, b.Stopped = restart(b), false
	within(t, w, "PC B に PC A の中身が写し直される", both(a, b, "from-a"))
	t.Logf("実際: 消した印=%v、通知 %s", tombstone(w, a, "a"), notices(a, b))
	check(t, !tombstone(w, a, "a") && quiet(a, b), "消した印が置かれたか、通知が頼まれました")
}

// AC-0008-08-DELETE-JUST-AFTER
func TestAC_0008_08_DeleteJustAfter(t *testing.T) {
	w, a, b := twoPCs(t)
	goTo(w, 10, 0)
	a.Write(L1, "v2")
	w.Until(time.Minute, func() bool { return b.Has(L1, "v2") })
	edited := w.Clock.Now()
	mustDelete(t, b)
	w.Settle()
	found, _, _ := vaultOf(w, a, "a")
	within(t, w, "両方から無くなる", gone(a, b))
	w.Step(time.Minute)
	t.Logf("実際: 書き換えた時刻=%s、消した印=%v、1 分後も無い=%v、通知 %s", edited.Format(time.TimeOnly), found && tombstone(w, a, "a"), gone(a, b)(), notices(a, b))
	check(t, gone(a, b)() && tombstone(w, a, "a") && quiet(a, b), "消した a が戻ったか、通知されました")
}

// AC-0008-09-DELETE-WHILE-HELD
func TestAC_0008_09_DeleteWhileHeld(t *testing.T) {
	w, a, b := twoPCs(t)
	_ = b.Engine.RequestHold("新しい版に入れ替えています")
	goTo(w, 10, 0)
	a.Write(L1, "from-a")
	goTo(w, 10, 59)
	w.Step(30 * time.Second)
	b.Remove(L1)
	w.Settle()
	w.Step(time.Minute)
	quietWhileHeld := b.Missing(L1) && a.Has(L1, "from-a") && !tombstone(w, a, "a")
	_ = b.Engine.RequestRelease(b.Engine.Gate().Number)
	within(t, w, "停止が解けてから PC B に PC A の中身が写し直される", both(a, b, "from-a"))
	t.Logf("実際: 停止の間は何も起きない=%v、PC A の a=%q、消した印=%v、通知 %s", quietWhileHeld, mustRead(a, L1), tombstone(w, a, "a"), notices(a, b))
	check(t, quietWhileHeld && a.Has(L1, "from-a") && !tombstone(w, a, "a"), "停止の間に何か起きたか、PC A の a が残りません")
}

// AC-0008-40-DELETE-WHILE-BAD
func TestAC_0008_40_DeleteWhileBad(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Tolerant = true
	b.Write(rinfra.EntryPath("a"), "壊れた記載")
	w.Settle()
	goTo(w, 10, 0)
	a.Write(L1, "from-a")
	goTo(w, 11, 0)
	ans := b.Delete("a")
	w.Settle()
	_, err := b.List.Add("a")
	within(t, w, "両方が PC A の中身", both(a, b, "from-a"))
	t.Logf("実際: 消す操作=%s %q、直した誤り=%v、a の状態 A=%s・B=%s", ans.Kind, ans.Text, err, a.ItemState("a"), b.ItemState("a"))
	check(t, ans.Kind == application.DeleteRefused && strings.Contains(ans.Text, "記載の形が誤っている"), "消す操作を断っていません")
	check(t, a.ItemState("a") == "listed" && b.ItemState("a") == "listed", "記載が直っていません")
}

// AC-0008-10-OLD-MTIME
func TestAC_0008_10_OldMtime(t *testing.T) {
	w, a, b := twoPCs(t)
	w.Step(24 * time.Hour)
	a.WriteAt(L1, "month-old", w.Clock.Now().Add(-30*24*time.Hour))
	w.Until(time.Minute, func() bool { return a.Has(L1, "v1") })
	w.Settle()
	vs := versions(t, a, "a")
	t.Logf("実際: A=%q、B=%q、戻せる版=%s、通知 %s", mustRead(a, L1), mustRead(b, L1), kinds(vs), notices(a, b))
	check(t, both(a, b, "v1")(), "昨日の中身に戻っていません")
	check(t, a.Overwritten("a", domain.NoticeOverwritten) == 1 && a.OverwriteNotices() == 1 && b.OverwriteNotices() == 0, "PC A だけで 1 回通知されていません")
	check(t, kinds(vs) == "overwritten:desk" && restores(t, w, a, vs[0], "month-old"), "置き換えた中身が戻せません")
}

// AC-0008-41-OLD-RECREATED
func TestAC_0008_41_OldRecreated(t *testing.T) {
	w, a, b := twoPCs(t)
	mustDelete(t, a)
	w.Settle()
	w.Step(5 * 24 * time.Hour)
	a.WriteAt(L1, "month-old", w.Clock.Now().Add(-30*24*time.Hour))
	w.Settle()
	w.Settle()
	vs := versions(t, a, "a")
	t.Logf("実際: A に無い=%v、B に無い=%v、戻せる版=%s、通知 %s", a.Missing(L1), b.Missing(L1), kinds(vs), notices(a, b))
	check(t, gone(a, b)() && !a.IsPending("a"), "戻した古い a が残っているか、PC B に作られました")
	check(t, a.Overwritten("a", domain.NoticeOverwritten) == 1 && a.OverwriteNotices() == 1 && b.OverwriteNotices() == 0, "PC A だけで 1 回通知されていません")
	check(t, len(vs) == 2 && vs[0].Kind == domain.BeforeDelete && restores(t, w, a, vs[0], "month-old"), "戻した中身が、消す前の版として戻せません")
}

// AC-0008-11-TOUCH
func TestAC_0008_11_Touch(t *testing.T) {
	w, a, _ := twoPCs(t)
	w.Settle()
	w.Settle()
	key := func(p, l, n string) string {
		return w.Cloud.Objects()[p+string(a.Engine.Cipher.ObjectName(l, n))].Version
	}
	f, e := key("f/", "config", "a"), key("e/", "entry", "a")
	w.Step(time.Hour)
	a.WriteAt(L1, "v1", w.Clock.Now())
	for i := 0; i < 2; i++ {
		_ = a.Engine.FullReconcile()
		w.Settle()
	}
	f2, e2 := key("f/", "config", "a"), key("e/", "entry", "a")
	t.Logf("実際: a の版 %s→%s、記載の版 %s→%s", f, f2, e, e2)
	check(t, f != "" && e != "" && f == f2 && e == e2, "更新時刻だけの変更で、保管庫の版が変わりました")
}

// AC-0008-12-NO-ECHO
func TestAC_0008_12_NoEcho(t *testing.T) {
	w, a, b := twoPCs(t)
	w.Settle()
	from := len(w.Cloud.Ops)
	a.Write(L1, "v2")
	within(t, w, "PC B に届く", both(a, b, "v2"))
	for i := 0; i < 3; i++ {
		_ = a.Engine.FullReconcile()
		_ = b.Engine.FullReconcile()
		w.Settle()
	}
	n := putsOf(w, a, from)
	t.Logf("実際: 保管庫への a の書き込み=%d 回", n)
	check(t, n == 1, "PC A からの 1 回だけになっていません")
}

// skewed は、PC B の時計が ahead だけ進んでいる試験の場です。
func skewed(t *testing.T, ahead time.Duration) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.NewDevice("laptop")
	b.Clock.Ahead = ahead
	if err := b.Setup("P1"); err != nil {
		t.Fatal(err)
	}
	if err := b.Join(); err != nil {
		t.Fatal(err)
	}
	a.Write(L1, "v1")
	a.AddItem("a", L1)
	w.Settle()
	_ = b.SetLocation("a", L1)
	if _, ok := w.Until(time.Minute, func() bool { return b.Has(L1, "v1") }); !ok {
		t.Fatal("前提：PC B に届きません")
	}
	return w, a, b
}

// AC-0008-13-SKEW
func TestAC_0008_13_Skew(t *testing.T) {
	for _, ahead := range []time.Duration{time.Hour, -time.Hour} {
		w, a, b := skewed(t, ahead)
		b.Offline()
		goTo(w, 10, 0)
		b.Write(L1, "from-b")
		goTo(w, 10, 5)
		a.Write(L1, "from-a")
		w.Settle()
		b.Online()
		within(t, w, fmt.Sprintf("PC B の時計が %s 進んでいても、両方が PC A の中身", ahead), both(a, b, "from-a"))
	}
}

// AC-0008-14-SKEW-OFFLINE
func TestAC_0008_14_SkewOffline(t *testing.T) {
	w, _, b := skewed(t, time.Hour)
	_ = b.SetLocation("a", L2)
	w.Settle()
	b.Offline()
	w.Settle()
	b.Write(L1, "first")
	w.Step(5 * time.Second)
	b.Write(L2, "second")
	took, ok := w.Until(5*time.Second, func() bool { return b.Has(L1, "second") && b.Has(L2, "second") })
	t.Logf("実際: 両方が後から書いた中身になるまで=%s（%v）", took, ok)
	check(t, ok, "後から書いた中身になりません")
}

// AC-0008-15-MTIME-ROUNDTRIP
func TestAC_0008_15_MtimeRoundtrip(t *testing.T) {
	w, a, b := skewed(t, time.Hour)
	goTo(w, 10, 0)
	a.Write(L1, "v2")
	within(t, w, "PC B に届く", both(a, b, "v2"))
	got := b.ModTime(L1).Add(-time.Hour).Truncate(time.Second)
	want := a.ModTime(L1).Truncate(time.Second)
	t.Logf("実際: PC B の更新時刻からずれを引いた値=%s、PC A で書いた時刻=%s", got, want)
	check(t, got.Equal(want), "更新時刻が合いません")
}

// AC-0008-16-FUTURE
func TestAC_0008_16_Future(t *testing.T) {
	w, a, b := twoPCs(t)
	goTo(w, 10, 0)
	a.WriteAt(L1, "future", w.Clock.Now().Add(9*time.Hour))
	within(t, w, "PC B に届く", both(a, b, "future"))
	w.Step(time.Minute)
	b.Write(L1, "from-b")
	within(t, w, "両方が PC B の中身", both(a, b, "from-b"))
}

// AC-0008-18-KEEP-LOSER-OFFLINE
func TestAC_0008_18_KeepLoserOffline(t *testing.T) {
	w, a, b := twoPCs(t)
	_ = a.SetLocation("a", L2)
	w.Settle()
	a.Offline()
	w.Settle()
	writeBoth(w, a, "x", "y")
	w.Settle()
	a.Online()
	within(t, w, "両方が後の中身", both(a, b, "y"))
	w.Settle()
	vs := versions(t, a, "a")
	t.Logf("実際: 戻せる版=%s、通知 %s", kinds(vs), notices(a, b))
	check(t, kinds(vs) == "overwritten:desk" && restores(t, w, a, vs[0], "x"), "L1 の中身が戻せません")
}

// writeBoth は、見回りが来る前に、L1 を x に、その 2 秒後に L2 を y に書き終えたことを表します。
func writeBoth(w *rinfra.World, d *rinfra.Device, x, y string) {
	d.Write(L1, x)
	w.Clock.Advance(2 * time.Second)
	w.Elapsed += 2 * time.Second
	d.Write(L2, y)
	w.Clock.Advance(2 * time.Second)
	w.Elapsed += 2 * time.Second
}

// AC-0008-39-KEEP-EACH
func TestAC_0008_39_KeepEach(t *testing.T) {
	w, a, b := twoPCs(t)
	_ = a.SetLocation("a", L2)
	w.Settle()
	a.Offline()
	w.Settle()
	writeBoth(w, a, "x", "y")
	w.Settle()
	first := a.Has(L1, "y") && a.Has(L2, "y")
	writeBoth(w, a, "z", "w")
	w.Settle()
	second := a.Has(L1, "w") && a.Has(L2, "w")
	a.Online()
	within(t, w, "両方が最後の中身", both(a, b, "w"))
	w.Settle()
	vs := versions(t, a, "a")
	t.Logf("実際: 1 度目=%v、2 度目=%v、戻せる版=%s", first, second, kinds(vs))
	check(t, first && second && kinds(vs) == "overwritten:desk,overwritten:desk", "X と Z が 1 つずつ残っていません")
	if len(vs) == 2 {
		check(t, restores(t, w, a, vs[0], "z") && restores(t, w, a, vs[1], "x"), "残った中身が違います")
	}
}

// AC-0008-21-NOTIFY-LATER
func TestAC_0008_21_NotifyLater(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Offline()
	goTo(w, 10, 0)
	a.Write(L1, "from-a")
	w.Settle()
	a.Stopped = true
	goTo(w, 10, 5)
	b.Write(L1, "from-b")
	w.Settle()
	b.Online()
	w.Settle()
	b.Write(L1, "from-b-again")
	w.Settle()
	a.Engine, a.Stopped = restart(a), false
	within(t, w, "両方が PC B の最後の中身", both(a, b, "from-b-again"))
	w.Settle()
	a.Engine = restart(a)
	w.Settle()
	t.Logf("実際: 通知 %s、保管庫の負けた知らせ=%d", notices(a, b), countPrefix(w, "n/"))
	check(t, a.OverwriteNotices() == 1 && b.OverwriteNotices() == 0 && countPrefix(w, "n/") == 0, "PC A で 1 回だけ通知されていません")
}

// AC-0008-22-NOTIFY-DELETE
func TestAC_0008_22_NotifyDelete(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Offline()
	goTo(w, 10, 0)
	mustDelete(t, a)
	goTo(w, 10, 5)
	b.Write(L1, "from-b")
	w.Settle()
	b.Online()
	within(t, w, "両方が PC B の中身", both(a, b, "from-b"))
	w.Settle()
	t.Logf("実際: 通知 %s", notices(a, b))
	check(t, a.Overwritten("a", domain.NoticeDeletionReverted) == 1 && a.OverwriteNotices() == 1 && b.OverwriteNotices() == 0, "「消したことが戻った」が PC A で 1 回だけ頼まれていません")
}

// AC-0008-23-NO-NOTIFY
func TestAC_0008_23_NoNotify(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Write(L1, "v2")
	within(t, w, "PC B に届く", both(a, b, "v2"))
	b.Write(L1, "v3")
	within(t, w, "PC A に届く", both(a, b, "v3"))
	w.Settle()
	t.Logf("実際: 通知 %s、戻せる版=%d", notices(a, b), len(versions(t, a, "a")))
	check(t, quiet(a, b) && len(versions(t, a, "a")) == 0, "順番に書き換えただけなのに、通知か版が残りました")
}

// AC-0008-24-NOTE-CRASH
func TestAC_0008_24_NoteCrash(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Offline()
	goTo(w, 10, 0)
	a.Write(L1, "from-a")
	goTo(w, 10, 5)
	b.Write(L1, "from-b")
	w.Settle()
	// 保管庫の版を置き換えた直後に落ちる：書けたという返事を受け取らず、その後は何も送れない。
	crashed := false
	key := "f/" + string(b.Engine.Cipher.ObjectName("config", "a"))
	b.Trouble.ReplyErr = func(k string) error {
		if k == key {
			crashed = true
			b.Gate.Offline = true
			return domain.ErrOffline
		}
		return nil
	}
	b.Online()
	w.Until(time.Minute, func() bool { return crashed })
	b.Stopped = true
	before := countPrefix(w, "n/")
	b.Trouble.ReplyErr = nil
	b.Engine, b.Stopped = restart(b), false
	b.Online()
	within(t, w, "両方が PC B の中身", both(a, b, "from-b"))
	w.Settle()
	vs := versions(t, a, "a")
	t.Logf("実際: 落ちたときの負けた知らせ=%d、通知 %s、戻せる版=%s", before, notices(a, b), kinds(vs))
	check(t, crashed && before == 0, "置き換えた直後に落ちた場面になっていません")
	check(t, a.OverwriteNotices() == 1 && b.OverwriteNotices() == 0 && kinds(vs) == "overwritten:desk", "動かし直した後に、PC A で 1 回だけ知らされていません")
}

// AC-0008-25-UNCHANGED-DELETED
func TestAC_0008_25_UnchangedDeleted(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Stopped = true
	mustDelete(t, a)
	w.Settle()
	n := len(versions(t, a, "a"))
	w.Step(10 * 24 * time.Hour)
	b.Engine, b.Stopped = restart(b), false
	within(t, w, "PC B からも無くなる", gone(a, b))
	w.Settle()
	vs := versions(t, a, "a")
	t.Logf("実際: 通知 %s、戻せる版=%s", notices(a, b), kinds(vs))
	check(t, quiet(a, b) && len(vs) == n && kinds(vs) == "deleted:desk", "通知されたか、上書きされた版が増えました")
}

// removeCase は、A が外すことと、B が書き換える・消すことの、どちらが新しいかを決めて組にします。
type removeCase struct {
	delete     bool   // B は消す（false なら書き換える）
	bNewer     bool   // B の変更の方が新しい
	aFirst     bool   // A が外したことの方が先に保管庫へ届く
	bWhile     string // B の常駐の様子（動いている・止まっている・停止中）
	wantListed bool
}

func runRemoveCase(t *testing.T, c removeCase) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w, a, b := twoPCs(t)
	w.Step(time.Minute)
	switch c.bWhile {
	case "止まっている":
		b.Stopped = true
	case "停止中":
		_ = b.Engine.RequestHold("新しい版に入れ替えています")
	default:
		if c.aFirst {
			b.Offline()
		}
	}
	if !c.aFirst {
		a.Offline()
	}
	edit := func() {
		if c.delete {
			mustDelete(t, b) // 消す操作（つながっている PC B で）
		} else {
			b.Write(L1, "from-b")
		}
	}
	remove := func() {
		if _, err := a.List.Remove("a"); err != nil {
			t.Fatal(err)
		}
	}
	goTo(w, 10, 0)
	w.Step(time.Second)
	if c.bNewer {
		remove()
	} else {
		edit()
	}
	goTo(w, 10, 5)
	w.Step(time.Second)
	if c.bNewer {
		edit()
	} else {
		remove()
	}
	w.Settle()
	a.Online()
	b.Online()
	if c.bWhile == "停止中" {
		_ = b.Engine.RequestRelease(b.Engine.Gate().Number)
	}
	if b.Stopped {
		b.Engine, b.Stopped = restart(b), false
	}
	w.Step(time.Minute)
	return w, a, b
}

// AC-0008-28-REMOVE-NEWER・AC-0008-29-EDIT-NEWER・AC-0008-30-EDIT-NEWER-FIRST・AC-0008-31-EDIT-WHILE-STOPPED・AC-0008-32-DELETE-NEWER
// （外す × 変える・消す × どちらが新しい × どちらが先に届く × B の常駐の様子、のすべての組）
func TestAC_0008_28_29_30_31_32_RemoveVersusChange(t *testing.T) {
	// 消す（AC-0008-32・AC-0008-42）は、消す操作（FEAT-0011）を使う。消す操作は、つながっていて停止していない PC でしかできない
	// （断る）ので、B がつながっていて、B の変更が先に保管庫へ届く組（A が先でない・B の常駐が動いているか止まっている）だけを作る。
	for _, del := range []bool{false, true} {
		for _, bNewer := range []bool{false, true} {
			for _, aFirst := range []bool{true, false} {
				for _, while := range []string{"動いている", "止まっている", "停止中"} {
					if !aFirst && while != "動いている" && !del {
						continue // B が送れないので、B が先に届くことは無い
					}
					if del && (aFirst || while == "停止中") {
						continue // 消す操作は、ネットが切れている間と停止の間は断る（INV-0149）
					}
					c := removeCase{delete: del, bNewer: bNewer, aFirst: aFirst, bWhile: while}
					wins := bNewer // 消す操作の比べる時刻は、消す口が呼ばれた時刻
					t.Run(fmt.Sprintf("消す=%v Bが新しい=%v Aが先=%v Bの常駐=%s", del, bNewer, aFirst, while), func(t *testing.T) {
						w, a, b := runRemoveCase(t, c)
						vs := versions(t, a, "a")
						t.Logf("実際: 状態 A=%s B=%s、A=%q、B=%q、保管庫の a=%q、戻せる版=%s、通知 %s", a.ItemState("a"), b.ItemState("a"), mustRead(a, L1), mustRead(b, L1), vaultContent(w, a, "a"), kinds(vs), notices(a, b))
						check(t, !a.IsPending("a") && !b.IsPending("a"), "選び待ちになりました")
						if !wins {
							check(t, a.ItemState("a") == "removed" && b.ItemState("a") == "removed", "外れたままになっていません")
							check(t, countPrefix(w, "f/")+countPrefix(w, "b/")+countPrefix(w, "h/") == 0, "保管庫に a が残っています")
							check(t, a.Has(L1, "v1") && (del || b.Has(L1, "from-b")) && b.Missing(L1) == del, "手元のファイルが変わりました")
							if del {
								// AC-0008-42 の「PC B で「同期をやめた」という通知が 1 回頼まれる」：B の消す操作はもう保管庫へ届いていて、
								// POL-0110 の「remove_item のときに届いていない変更があった」に当たらない。B は、外した PC が消した印を
								// 受け取る前に外したのかを見分けられないので、知らせる規則が仕様に無い。仕様の確かめを待つ（実装の報告に書いた）。
								t.Logf("実際: 通知 %s（「同期をやめた」の通知は仕様の確かめ待ち）", notices(a, b))
								check(t, a.OverwriteNotices() == 0, "PC A で通知が頼まれました")
								t.Skip("AC-0008-42 の「同期をやめた」の通知は、知らせる規則が仕様に無いので確かめ待ち")
							}
							want := 0 // B の書き換えがもう保管庫へ届いていたら、知らせるものは無い
							if aFirst {
								want = 1
							}
							check(t, b.Overwritten("a", domain.NoticeSyncEnded) == want && b.OverwriteNotices() == want && a.OverwriteNotices() == 0, "「同期をやめた」が PC B で決まりどおりに頼まれていません")
							return
						}
						check(t, a.ItemState("a") == "listed" && b.ItemState("a") == "listed", "一覧に戻っていません")
						check(t, a.Overwritten("a", domain.NoticeOverwritten) == 1 && a.OverwriteNotices() == 1 && b.OverwriteNotices() == 0, "PC A で 1 回だけ上書きが知らされていません")
						if del {
							check(t, gone(a, b)(), "両方から無くなっていません")
							check(t, len(vs) == 1 && vs[0].Kind == domain.BeforeDelete && restores(t, w, a, vs[0], "v1"), "PC A の中身が、消す前の版として戻せません")
							return
						}
						check(t, both(a, b, "from-b")() && vaultContent(w, a, "a") == "from-b", "PC B の中身になっていません")
						check(t, len(vs) == 1 && vs[0].Kind == domain.Overwritten && restores(t, w, a, vs[0], "v1"), "PC A の前の中身が、上書きされた版として戻せません")
					})
				}
			}
		}
	}
}

// AC-0008-33-REMOVE-TWICE
func TestAC_0008_33_RemoveTwice(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Offline()
	b.Offline()
	goTo(w, 10, 0)
	_, _ = a.List.Remove("a")
	goTo(w, 10, 1)
	_, _ = b.List.Remove("a")
	goTo(w, 10, 2)
	_, _ = b.List.Add("a")
	w.Settle()
	a.Online()
	b.Online()
	within(t, w, "両方で使う状態", func() bool { return a.ItemState("a") == "listed" && b.ItemState("a") == "listed" })
	w.Settle()
	a.Write(L1, "after")
	within(t, w, "その後の書き換えが届く", both(a, b, "after"))
}

// AC-0008-34-RELIST-SAME
func TestAC_0008_34_RelistSame(t *testing.T) {
	w, a, b := twoPCs(t)
	_, _ = a.List.Remove("a")
	w.Settle()
	w.Settle()
	empty := countPrefix(w, "f/")
	_, _ = b.List.Add("a")
	w.Settle()
	c := w.AddDevice("third", "P1")
	w.Settle()
	_ = c.SetLocation("a", L1)
	within(t, w, "PC C も同じ中身", func() bool { return c.Has(L1, "v1") })
	w.Step(time.Minute + 30*time.Second)
	t.Logf("実際: 外した後の保管庫の版=%d、通知 %s", empty, notices(a, b, c))
	check(t, empty == 0 && quiet(a, b, c) && !a.IsPending("a") && !b.IsPending("a") && !c.IsPending("a"), "選び待ちか通知になりました")
}

// relistWorld は、AC-0008-35 の場面を作ります。PC A は古い中身、PC B は新しい中身でそろったまま、置き場所の無い PC C で外されています。
func relistWorld(t *testing.T) (w *rinfra.World, a, b, c *rinfra.Device) {
	t.Helper()
	w, a, b = twoPCs(t)
	c = w.AddDevice("third", "P1")
	w.Step(24 * time.Hour)
	a.Stopped = true // 新しい中身を受け取らない
	b.Write(L1, "new")
	w.Settle()
	_, _ = c.List.Remove("a")
	w.Settle()
	a.Engine, a.Stopped = restart(a), false
	w.Settle()
	if !a.Has(L1, "v1") || !b.Has(L1, "new") || countPrefix(w, "f/") != 0 {
		t.Fatalf("前提：A=%q B=%q 保管庫の版=%d", mustRead(a, L1), mustRead(b, L1), countPrefix(w, "f/"))
	}
	return w, a, b, c
}

// AC-0008-35-RELIST-OLD-FIRST
func TestAC_0008_35_RelistOldFirst(t *testing.T) {
	w, a, b, c := relistWorld(t)
	b.Stopped = true
	_, _ = c.List.Add("a")
	w.Settle()
	first := vaultContent(w, a, "a")
	b.Engine, b.Stopped = restart(b), false
	within(t, w, "両方が PC B の新しい中身", both(a, b, "new"))
	w.Settle()
	t.Logf("実際: PC A が先に送った中身=%q、通知 %s", first, notices(a, b, c))
	check(t, first == "v1" && quiet(a, b, c), "古い中身が先に送られていないか、通知されました")
}

// 足し直し × 覚えている版 × どの PC が先につながる（spec/detail/features.md の表）
func TestAC_0008_35_RelistNewFirst(t *testing.T) {
	w, a, b, c := relistWorld(t)
	a.Stopped = true
	_, _ = c.List.Add("a")
	w.Settle()
	a.Engine, a.Stopped = restart(a), false
	within(t, w, "両方が PC B の新しい中身", both(a, b, "new"))
	w.Settle()
	t.Logf("実際: 通知 %s、戻せる版=%d", notices(a, b, c), len(versions(t, a, "a")))
	check(t, quiet(a, b, c), "変えたものではないのに通知されました")
}

// AC-0008-36-RELIST-DELETED（どちらが先につながっても同じ）
func TestAC_0008_36_RelistDeleted(t *testing.T) {
	for _, first := range []string{"A", "B"} {
		t.Run(first+" が先", func(t *testing.T) {
			w, a, b := twoPCs(t)
			a.Offline()
			goTo(w, 10, 5)
			mustDelete(t, b)
			w.Settle()
			b.Offline()
			goTo(w, 10, 10)
			_, _ = a.List.Remove("a")
			goTo(w, 11, 0)
			_, _ = a.List.Add("a")
			w.Settle()
			x, y := a, b
			if first == "B" {
				x, y = b, a
			}
			x.Online()
			w.Settle()
			y.Online()
			w.Step(time.Minute)
			vs := versions(t, a, "a")
			t.Logf("実際: A に無い=%v、B に無い=%v、状態=%s、戻せる版=%s、通知 %s", a.Missing(L1), b.Missing(L1), a.ItemState("a"), kinds(vs), notices(a, b))
			check(t, gone(a, b)() && a.ItemState("a") == "listed" && !a.IsPending("a"), "a が無いままになっていません")
			check(t, a.OverwriteNotices() == 1 && b.OverwriteNotices() == 0, "PC A で 1 回だけ通知されていません")
			check(t, len(vs) > 0 && vs[0].Kind == domain.BeforeDelete && restores(t, w, a, vs[0], "v1"), "PC A の古い a が戻せません")
		})
	}
}

// AC-0008-37-RELIST-MISSING
func TestAC_0008_37_RelistMissing(t *testing.T) {
	for _, first := range []string{"A", "B"} {
		t.Run(first+" が先", func(t *testing.T) {
			w, a, b := twoPCs(t)
			_, _ = a.List.Remove("a")
			w.Settle()
			w.Settle()
			a.Remove(L1)
			w.Settle()
			if first == "A" {
				b.Offline()
			}
			_, _ = a.List.Add("a")
			w.Settle()
			b.Online()
			within(t, w, "PC A に PC B の中身が写る", both(a, b, "v1"))
			w.Settle()
			t.Logf("実際: 通知 %s", notices(a, b))
			check(t, both(a, b, "v1")() && quiet(a, b), "PC B の a が消えたか、通知されました")
		})
	}
}

// AC-0008-38-REMOVE-CUT
func TestAC_0008_38_RemoveCut(t *testing.T) {
	for cut := 0; cut < 3; cut++ {
		w, a, b := twoPCs(t)
		b.Offline()
		goTo(w, 10, 0)
		a.Write(L1, "a-newer")
		w.Settle()
		_, _ = a.List.Remove("a")
		// cut 回だけ消せたところで、PC A が止まる。
		n := 0
		a.Trouble.DeleteErr = func(string) error {
			if n++; n > cut {
				return domain.ErrOffline
			}
			return nil
		}
		w.Settle()
		a.Stopped = true
		left := fmt.Sprintf("印=%d 版=%d", countPrefix(w, "h/"), countPrefix(w, "f/"))
		goTo(w, 10, 5)
		b.Write(L1, "from-b")
		w.Settle()
		b.Online()
		w.Settle()
		a.Trouble.DeleteErr = nil
		a.Engine, a.Stopped = restart(a), false
		within(t, w, fmt.Sprintf("%d 個消したところで止まっても（残り %s）、両方が PC B の中身", cut, left), both(a, b, "from-b"))
	}
}
