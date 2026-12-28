package infrastructure_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// joinWithDiff は、保管庫に a と b の版があり、違う中身の a を持つ新しい PC C を加えて、両方の置き場所を指定した場面です（AC-0009-01）。
func joinWithDiff(t *testing.T) (w *rinfra.World, a, c *rinfra.Device) {
	t.Helper()
	w = rinfra.NewWorld()
	a = w.AddDevice("desk", "P1")
	a.Write(L1, "shared")
	a.Write(L2, "b1")
	a.AddItem("a", L1)
	a.AddItem("b", L2)
	w.Settle()
	w.Step(time.Hour)
	c = w.AddDevice("third", "P1")
	c.Write(L1, "local-of-c")
	w.Settle()
	_ = c.SetLocation("a", L1)
	_ = c.SetLocation("b", L2)
	w.Settle()
	return w, a, c
}

func pendingOf(t *testing.T, d *rinfra.Device) string {
	t.Helper()
	it, ok := d.Pending("a")
	if !ok {
		return "選び待ちでない"
	}
	return string(it.Reason)
}

// AC-0009-01-JOIN-DIFF
func TestAC_0009_01_JoinDiff(t *testing.T) {
	w, a, c := joinWithDiff(t)
	w.Step(time.Minute)
	it, ok := c.Pending("a")
	t.Logf("実際: 選び待ち=%v（%s）、C の a=%q、A の a=%q、保管庫=%q、C の b=%q", ok, it.Reason, mustRead(c, L1), mustRead(a, L1), vaultContent(w, a, "a"), mustRead(c, L2))
	check(t, ok && it.Reason == domain.PendingDiffers && c.Has(L1, "local-of-c") && a.Has(L1, "shared") && vaultContent(w, a, "a") == "shared", "選び待ちにならないか、どれかが変わりました")
	check(t, c.Has(L2, "b1") && !c.IsPending("b"), "b が写りません")
	check(t, len(it.Locals) == 1 && string(it.Locals[0].Content) == "local-of-c" && string(it.Shared.Content) == "shared" && it.Shared.Maker == "desk", "手元と共有の両方の中身が示されません")
}

// AC-0009-02-JOIN-SAME
func TestAC_0009_02_JoinSame(t *testing.T) {
	w, a, _ := twoPCs(t)
	w.Step(time.Hour)
	c := w.AddDevice("third", "P1")
	c.Write(L1, "v1")
	w.Settle()
	_ = c.SetLocation("a", L1)
	w.Step(90 * time.Second)
	c.Write(L1, "v2")
	within(t, w, "その後の書き換えが PC A に届く", func() bool { return a.Has(L1, "v2") })
	t.Logf("実際: 選び待ち=%s、通知 %s", pendingOf(t, c), notices(a, c))
	check(t, !c.IsPending("a") && quiet(a, c), "同じ中身なのに選び待ちか通知になりました")
}

// AC-0009-03-JOIN-DELETED
func TestAC_0009_03_JoinDeleted(t *testing.T) {
	w, a, _ := twoPCs(t)
	mustDelete(t, a)
	w.Settle()
	c := w.AddDevice("third", "P1")
	c.Write(L1, "left-over")
	w.Settle()
	_ = c.SetLocation("a", L1)
	w.Step(time.Minute)
	t.Logf("実際: %s、C の a=%q、A に無い=%v", pendingOf(t, c), mustRead(c, L1), a.Missing(L1))
	check(t, c.IsPending("a") && c.Has(L1, "left-over") && a.Missing(L1), "選び待ちにならないか、ファイルが変わりました")
}

// addDifferentLocation は、そろっている a に、違う中身のファイルがある L2 を足した場面です（AC-0009-04）。
func addDifferentLocation(t *testing.T) (w *rinfra.World, a, b *rinfra.Device) {
	t.Helper()
	w, a, b = twoPCs(t)
	w.Step(time.Hour)
	a.Write(L2, "different")
	w.Settle()
	_ = a.SetLocation("a", L2)
	w.Settle()
	return w, a, b
}

// AC-0009-30-CLEAR-LOCATION（補助：選び待ちの置き場所で、ほかのプログラムが名前を付け替えて一瞬ファイルが無くなっても、
// 2 秒たつまでは選び待ちを終えず、共有の中身も置かない）
func TestAC_0009_30_PendingRename(t *testing.T) {
	w, a, b := addDifferentLocation(t)
	if !a.IsPending("a") {
		t.Fatal("前提：選び待ちになっていません")
	}
	a.Remove(L2) // 名前を付け替えるため、いったん消す
	// 2 秒ごとの見回りが、無いことを 1 回は見る。無いと見えてから 2 秒たつ見回りは、この後になる。
	gap := !stepWatch(w, 2*time.Second, func() bool { return !a.Missing(L2) || !a.IsPending("a") })
	a.Write(L2, "different-2") // 付け替えた後の中身
	w.Settle()
	t.Logf("実際: 無い間に置かなかった=%v、選び待ち=%v、L2=%q、B=%q、通知 %s", gap, a.IsPending("a"), mustRead(a, L2), mustRead(b, L1), notices(a, b))
	check(t, gap && a.IsPending("a") && a.Has(L2, "different-2") && b.Has(L1, "v1"), "2 秒たつ前に選び待ちを終えたか、共有の中身を置いたか、付け替えた中身を配りました")
}

// AC-0009-04-ADD-LOCATION・AC-0009-30-CLEAR-LOCATION
func TestAC_0009_04_30_AddLocation(t *testing.T) {
	w, a, b := addDifferentLocation(t)
	pending := pendingOf(t, a)
	same := a.Has(L1, "v1") && a.Has(L2, "different") && b.Has(L1, "v1")
	_, err := a.List.UnsetLocation("a", L2)
	w.Settle()
	after := pendingOf(t, a)
	a.Write(L1, "v2")
	within(t, w, "L1 の同期が続く", func() bool { return b.Has(L1, "v2") })
	t.Logf("実際: 足した後=%s、どちらも変わらない=%v、外した誤り=%v、外した後=%s、L2=%q", pending, same, err, after, mustRead(a, L2))
	check(t, pending == "differs" && same, "選び待ちにならないか、ファイルが変わりました")
	check(t, !a.IsPending("a") && after == "選び待ちでない" && a.Has(L2, "different"), "指定を外しても選び待ちのままか、L2 が変わりました")
}

// AC-0009-05-OFFLINE-WAIT
func TestAC_0009_05_OfflineWait(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Offline()
	w.Settle()
	a.Write(L2, "different")
	w.Settle()
	_ = a.SetLocation("a", L2)
	w.Step(time.Minute)
	same := a.Has(L1, "v1") && a.Has(L2, "different")
	a.Online()
	w.Settle()
	t.Logf("実際: つながるまで変わらない=%v、つながった後=%s、L1=%q、L2=%q", same, pendingOf(t, a), mustRead(a, L1), mustRead(a, L2))
	check(t, same && a.IsPending("a") && a.Has(L1, "v1") && a.Has(L2, "different") && b.Has(L1, "v1"), "つながる前に変わったか、選び待ちになりません")
}

// AC-0009-06-OFFLINE-DEFAULT
func TestAC_0009_06_OfflineDefault(t *testing.T) {
	w, a, _ := twoPCs(t)
	c := w.AddDevice("third", "P1")
	w.Settle()
	c.Offline()
	w.Settle()
	c.Write(L1, "default")
	c.AddItem("a", L1, L2)
	w.Settle()
	copied := c.Has(L2, "default")
	c.Write(L1, "default-edited")
	w.Settle()
	c.Online()
	w.Settle()
	t.Logf("実際: L2 へ写った=%v、つないだ後=%s、C=%q、A=%q", copied, pendingOf(t, c), mustRead(c, L1), mustRead(a, L1))
	check(t, copied && c.IsPending("a") && a.Has(L1, "v1") && c.Has(L1, "default-edited"), "選び待ちにならないか、PC A の a が変わりました")
}

// AC-0009-33-INHERIT
func TestAC_0009_33_Inherit(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Offline()
	w.Settle()
	_ = a.SetLocation("a", L2)
	w.Settle()
	copied := a.Has(L2, "v1")
	a.Write(L2, "edited-l2")
	w.Settle()
	local := a.Has(L1, "edited-l2")
	a.Online()
	within(t, w, "PC B に届く", func() bool { return b.Has(L1, "edited-l2") })
	t.Logf("実際: L2 へ写った=%v、L1 にも写った=%v、%s、通知 %s", copied, local, pendingOf(t, a), notices(a, b))
	check(t, copied && local && !a.IsPending("a") && quiet(a, b), "選び待ちになったか、写りません")
}

// AC-0009-34-INHERIT-TABLE（写し元が保管庫とそろったこと 3 通り × 写した先 2 通り）
func TestAC_0009_34_InheritTable(t *testing.T) {
	for _, from := range []string{"有る", "無い", "消えたことを確かめた"} {
		for _, to := range []string{"有る", "無い"} {
			t.Run("写し元="+from+" 写した先="+to, func(t *testing.T) {
				w := rinfra.NewWorld()
				a := w.AddDevice("desk", "P1")
				b := w.AddDevice("laptop", "P1")
				b.Write(L1, "v1")
				b.AddItem("a", L1)
				w.Settle()
				// 写した先（L2）と写し元（L1）を、場合ごとに保管庫とそろえておく。
				if from == "無い" && to == "有る" {
					// 写し元だけがそろったことが無いのは、写した先が「無い」でそろっているときに起きる（中身があれば、先に比べるまで写さない）。
					oldTombstone(t, w, b, "a", w.Clock.Now(), w.Clock.Now(), "", "", time.Time{}) // 「無い」でそろう（消す操作はパート B なので、前の版の形の消した印で表す）
					w.Settle()
				}
				if to == "有る" {
					_ = a.SetLocation("a", L2)
					w.Settle()
				}
				switch from {
				case "有る":
					_ = a.SetLocation("a", L1)
					w.Settle()
				case "消えたことを確かめた":
					oldTombstone(t, w, b, "a", w.Clock.Now(), w.Clock.Now(), "", "", time.Time{}) // 「無い」でそろう（消す操作はパート B なので、前の版の形の消した印で表す）
					w.Settle()
					_ = a.SetLocation("a", L1)
					w.Settle()
				}
				w.Step(time.Minute)
				a.Offline()
				w.Settle()
				if from == "無い" {
					// 一度も保管庫とそろったことの無い置き場所を、つながらない間に足す。
					a.Write(L1, "mine")
					_ = a.SetLocation("a", L1)
					w.Settle()
				}
				if to == "無い" {
					_ = a.SetLocation("a", L2)
					w.Settle()
				}
				w.Step(time.Minute)
				a.Write(L1, "a-edited")
				w.Settle()
				copied := a.Has(L2, "a-edited")
				w.Step(time.Minute)
				b.Write(L1, "b-newer")
				w.Settle()
				a.Online()
				w.Settle()
				w.Settle()
				t.Logf("実際: 写った=%v、%s、A の L1=%q・L2=%q、B=%q", copied, pendingOf(t, a), mustRead(a, L1), mustRead(a, L2), mustRead(b, L1))
				check(t, copied, "写した先に写っていません")
				if want := from == "無い"; a.IsPending("a") != want {
					t.Errorf("選び待ち=%v です（%v のはず）", !want, want)
				}
				if from != "無い" {
					check(t, a.Has(L1, "b-newer") && a.Has(L2, "b-newer"), "時刻で決まっていません")
				} else {
					check(t, a.Has(L1, "a-edited") && b.Has(L1, "b-newer"), "選び待ちなのに変わりました")
				}
			})
		}
	}
}

// AC-0009-07-FETCH・AC-0009-08-FIRST-PUSH・AC-0009-09-NOTHING（初めて見る置き場所の表）
func TestAC_0009_07_08_09_NewLocation(t *testing.T) {
	t.Run("保管庫に版があり、手元に無い", func(t *testing.T) {
		w, a, _ := twoPCs(t)
		want := []byte("設定\r\n\x90\xdd")
		a.WriteBytes(L1, want)
		w.Settle()
		c := w.AddDevice("third", "P1")
		w.Settle()
		_ = c.SetLocation("a", L1)
		within(t, w, "PC C に同じファイルが置かれる", func() bool { return c.HasBytes(L1, want) })
		check(t, !c.IsPending("a") && quiet(a, c), "選び待ちか通知になりました")
	})
	t.Run("だれも送っていない項目で、手元にある", func(t *testing.T) {
		w := rinfra.NewWorld()
		a := w.AddDevice("desk", "P1")
		c := w.AddDevice("third", "P1")
		a.AddItem("a", L1)
		w.Settle()
		c.Write(L1, "first")
		w.Settle()
		_ = c.SetLocation("a", L1)
		within(t, w, "保管庫とほかの PC に届く", func() bool { return vaultContent(w, a, "a") == "first" && a.Has(L1, "first") })
		check(t, !c.IsPending("a") && !a.IsPending("a") && quiet(a, c), "選び待ちか通知になりました")
	})
	t.Run("消した印があり、手元に無い", func(t *testing.T) {
		w, a, _ := twoPCs(t)
		mustDelete(t, a)
		w.Settle()
		c := w.AddDevice("third", "P1")
		w.Settle()
		_ = c.SetLocation("a", L1)
		w.Step(time.Minute)
		nothing := c.Missing(L1) && !c.IsPending("a")
		c.Write(L1, "made")
		within(t, w, "作ると PC A にも届く", func() bool { return a.Has(L1, "made") })
		t.Logf("実際: 指定しただけでは何も起きない=%v、%s、通知 %s", nothing, pendingOf(t, c), notices(a, c))
		check(t, nothing && !c.IsPending("a") && quiet(a, c), "指定しただけで作られたか、選び待ちになりました")
	})
}

// relistPending は、a が PC C で選び待ちのまま、PC A が止まっていて、C で外して足し直した場面です（AC-0009-41・42・47）。
func relistPending(t *testing.T) (w *rinfra.World, a, c *rinfra.Device) {
	t.Helper()
	w, a, c = joinWithDiff(t)
	a.Stopped = true
	if _, err := c.List.Remove("a"); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	w.Settle()
	if n := vaultContent(w, a, "a"); n != "" {
		t.Fatalf("前提：外しても保管庫に a=%q が残っています", n)
	}
	if _, err := c.List.Add("a"); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	return w, a, c
}

// AC-0009-41-RELIST-PENDING-FIRST
func TestAC_0009_41_RelistPendingFirst(t *testing.T) {
	w, a, c := relistPending(t)
	w.Step(time.Minute)
	it, ok := c.Pending("a")
	before := vaultContent(w, a, "a")
	a.Engine, a.Stopped = restart(a), false
	w.Step(time.Minute)
	after, ok2 := c.Pending("a")
	t.Logf("実際: PC A が動くまで 選び待ち=%v（%s）、保管庫=%q。動いた後 選び待ち=%v（%s）、保管庫=%q、A=%q、C=%q", ok, it.Reason, before, ok2, after.Reason, vaultContent(w, a, "a"), mustRead(a, L1), mustRead(c, L1))
	check(t, ok && it.Reason == domain.PendingNotArrived && before == "", "共有の中身が届いていない選び待ちになっていないか、送られました")
	check(t, ok2 && after.Reason == domain.PendingDiffers && a.Has(L1, "shared") && c.Has(L1, "local-of-c") && vaultContent(w, a, "a") == "shared", "PC A の中身が置かれていないか、選び待ちになりません")
}

// AC-0009-42-RELIST-PENDING-CHOOSE
func TestAC_0009_42_RelistPendingChoose(t *testing.T) {
	w, a, c := relistPending(t)
	first := c.ChooseLocal("a", L1)
	untouched := vaultContent(w, c, "a") == "" && c.IsPending("a")
	err := c.Engine.Choose("a", application.Choice{Location: L1, Overwrite: true})
	within(t, w, "保管庫に PC C の中身", func() bool { return vaultContent(w, c, "a") == "local-of-c" })
	a.Engine, a.Stopped = restart(a), false
	within(t, w, "PC A にも届く", func() bool { return a.Has(L1, "local-of-c") })
	c.Write(L1, "after")
	within(t, w, "同期が再開する", func() bool { return a.Has(L1, "after") })
	t.Logf("実際: 確かめの文=%v、確かめるまで変わらない=%v、続けた誤り=%v、%s", first, untouched, err, pendingOf(t, c))
	check(t, errors.Is(first, application.ErrNeedsConfirm) && strings.Contains(first.Error(), "まだ届いていません") && strings.Contains(first.Error(), "戻せません") && untouched, "続ける前に示されていません")
	check(t, err == nil && !c.IsPending("a"), "選んでも再開しません")
}

// AC-0009-47-RELIST-PENDING-SHARED
func TestAC_0009_47_RelistPendingShared(t *testing.T) {
	w, a, c := relistPending(t)
	err := c.ChooseShared("a")
	w.Settle()
	still := c.IsPending("a") && c.Has(L1, "local-of-c") && vaultContent(w, c, "a") == ""
	// 共有の中身が届いた後は、選べる。
	a.Engine, a.Stopped = restart(a), false
	w.Step(time.Minute)
	later := c.ChooseShared("a")
	w.Settle()
	t.Logf("実際: 誤り=%v、変わらず選び待ち=%v、届いた後に選ぶ=%v、C=%q", err, still, later, mustRead(c, L1))
	check(t, errors.Is(err, application.ErrNotArrived) && still, "断られないか、変わりました")
	check(t, later == nil && c.Has(L1, "shared") && !c.IsPending("a"), "届いた後に選べません")
}

// AC-0009-10-LONG-OFFLINE・AC-0009-20-CHOOSE-DELETE-LONG
func TestAC_0009_10_20_LongOffline(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Stopped = true
	w.Step(24 * time.Hour)
	mustDelete(t, a)
	w.Settle()
	w.Step(30*24*time.Hour + time.Hour)
	empty := countPrefix(w, "f/")
	b.Engine, b.Stopped = restart(b), false
	w.Step(time.Minute)
	it, ok := b.Pending("a")
	t.Logf("実際: 消した印=%d、選び待ち=%v（%s）、共有の中身がある=%v、A に無い=%v", empty, ok, it.Reason, it.Shared.Exists, a.Missing(L1))
	check(t, empty == 0 && ok && it.Reason == domain.PendingExpired && a.Missing(L1) && b.Has(L1, "v1"), "選び待ちにならないか、PC A に作られました")
	err := b.ChooseShared("a")
	w.Step(time.Minute)
	vs := versions(t, b, "a")
	t.Logf("実際: 選んだ誤り=%v、B に無い=%v、A に無い=%v、戻せる版=%+v", err, b.Missing(L1), a.Missing(L1), vs)
	check(t, err == nil && gone(a, b)() && !b.IsPending("a"), "PC B から無くならないか、PC A に作られました")
	check(t, len(vs) == 1 && vs[0].Kind == domain.BeforeDelete && vs[0].Expires.Sub(w.Clock.Now()) > 29*24*time.Hour && restores(t, w, b, vs[0], "v1"), "前の中身が 30 日戻せません")
}

// AC-0009-11-LONG-NEW-PC
func TestAC_0009_11_LongNewPC(t *testing.T) {
	w, a, _ := twoPCs(t)
	mustDelete(t, a)
	w.Settle()
	w.Step(32 * 24 * time.Hour)
	c := w.AddDevice("third", "P1")
	c.Write(L1, "old-file")
	w.Settle()
	_ = c.SetLocation("a", L1)
	w.Step(time.Minute)
	t.Logf("実際: %s、A に無い=%v、C=%q", pendingOf(t, c), a.Missing(L1), mustRead(c, L1))
	check(t, pendingOf(t, c) == "expired" && a.Missing(L1) && c.Has(L1, "old-file"), "選び待ちにならないか、PC A に作られました")
}

// AC-0009-12-RECREATED
func TestAC_0009_12_Recreated(t *testing.T) {
	w, a, b := twoPCs(t)
	_ = a.SetLocation("a", L2)
	w.Settle()
	mustDelete(t, a)
	w.Settle()
	w.Step(32 * 24 * time.Hour)
	empty := gone(a, b)() && a.Missing(L2) && countPrefix(w, "f/") == 0
	a.Write(L2, "again")
	took, ok := w.Until(5*time.Second, func() bool { return a.Has(L1, "again") })
	within(t, w, "PC B へ届く", both(a, b, "again"))
	t.Logf("実際: 前提=%v、もう片方へ=%s（%v）、通知 %s", empty, took, ok, notices(a, b))
	check(t, empty && ok && quiet(a, b), "選び待ちになったか、間に合いません")
}

// AC-0009-13-RECREATED-OFFLINE
func TestAC_0009_13_RecreatedOffline(t *testing.T) {
	w, a, b := twoPCs(t)
	mustDelete(t, b)
	within(t, w, "前提：PC A・PC B から無くなる", gone(a, b))
	w.Step(32 * 24 * time.Hour)
	a.Offline()
	w.Settle()
	a.Write(L1, "again")
	w.Settle()
	d := w.AddDevice("fourth", "P1")
	w.Settle()
	_ = d.SetLocation("a", L1)
	w.Step(time.Minute)
	a.Online()
	within(t, w, "PC D にも届く", func() bool { return d.Has(L1, "again") })
	w.Step(time.Minute)
	t.Logf("実際: A=%q、B=%q、D=%q、選び待ち A=%v・B=%v・D=%v", mustRead(a, L1), mustRead(b, L1), mustRead(d, L1), a.IsPending("a"), b.IsPending("a"), d.IsPending("a"))
	check(t, a.Has(L1, "again") && b.Has(L1, "again") && d.Has(L1, "again") && !a.IsPending("a"), "a が消えたか、選び待ちになりました")
}

// AC-0009-14-REJOIN-EDITED
func TestAC_0009_14_RejoinEdited(t *testing.T) {
	w, a, b := twoPCs(t)
	_ = a.Engine.RemoveOther("laptop")
	w.Settle()
	b.Write(L1, "b-while-removed")
	a.Write(L1, "a-while-removed")
	w.Settle()
	err := b.Join()
	w.Step(time.Minute)
	t.Logf("実際: 誤り=%v、%s、A=%q、B=%q", err, pendingOf(t, b), mustRead(a, L1), mustRead(b, L1))
	check(t, err == nil && b.IsPending("a") && a.Has(L1, "a-while-removed") && b.Has(L1, "b-while-removed"), "選び待ちにならないか、変わりました")
}

// AC-0009-15-REJOIN-DELETED
func TestAC_0009_15_RejoinDeleted(t *testing.T) {
	w, a, b := twoPCs(t)
	e := w.AddDevice("fifth", "P1")
	w.Settle()
	_ = e.SetLocation("a", L1)
	w.Settle()
	_ = a.Engine.RemoveOther("laptop")
	w.Settle()
	b.Remove(L1)
	left := e.Engine.Leave(false)
	e.Remove(L1)
	w.Settle()
	errB, errE := b.Join(), e.Join()
	w.Step(time.Minute)
	_, _, shared := vaultOf(w, a, "a")
	t.Logf("実際: 誤り=%v・%v・%v、B は %s、E は %s、B の a=%q、E の a=%q、保管庫の a=%q、A=%q、消した印=%v、通知 %s",
		left, errB, errE, pendingOf(t, b), pendingOf(t, e), mustRead(b, L1), mustRead(e, L1), shared, mustRead(a, L1), tombstone(w, a, "a"), notices(a, b, e))
	check(t, !b.IsPending("a") && !e.IsPending("a"), "選び待ちになりました")
	check(t, b.HasBytes(L1, []byte(shared)) && e.HasBytes(L1, []byte(shared)) && a.Has(L1, "v1"), "保管庫の今の版が置かれないか、PC A の a が変わりました")
	check(t, !tombstone(w, a, "a") && quiet(a, b, e), "消した印が置かれたか、通知が頼まれました")
}

// AC-0009-21-CHOOSE-ABSENT
func TestAC_0009_21_ChooseAbsent(t *testing.T) {
	w, a, _ := twoPCs(t)
	c := w.AddDevice("third", "P1")
	w.Settle()
	c.Write(L1, "local-of-c")
	_ = c.SetLocation("a", L1)
	_ = c.SetLocation("a", L2) // ファイルの無い置き場所
	w.Step(time.Minute)
	if !c.IsPending("a") {
		t.Fatalf("前提：PC C で選び待ちになりません（%s）", pendingOf(t, c))
	}
	before := w.Cloud.Writes
	err := c.ChooseLocal("a", L2)
	w.Settle()
	t.Logf("実際: ファイルが無いことを選ぶ→誤り=%v、選び待ち=%v、C の L1=%q・L2 に無い=%v、A=%q、保管庫への書き込み=%d→%d、消した印=%v",
		err, c.IsPending("a"), mustRead(c, L1), c.Missing(L2), mustRead(a, L1), before, w.Cloud.Writes, tombstone(w, a, "a"))
	check(t, err != nil && c.IsPending("a") && c.Has(L1, "local-of-c") && c.Missing(L2) && a.Has(L1, "v1"), "ファイルが無いことを選べたか、置き場所が変わりました")
	check(t, w.Cloud.Writes == before && !tombstone(w, a, "a"), "保管庫が変わりました")
}

// AC-0009-16-REJOIN-BOTH-DELETED
func TestAC_0009_16_RejoinBothDeleted(t *testing.T) {
	w, a, b := twoPCs(t)
	_ = a.Engine.RemoveOther("laptop")
	w.Settle()
	b.Remove(L1)
	mustDelete(t, a)
	w.Settle()
	err := b.Join()
	w.Step(time.Minute)
	t.Logf("実際: 誤り=%v、%s、どちらにも無い=%v", err, pendingOf(t, b), gone(a, b)())
	check(t, err == nil && !b.IsPending("a") && !a.IsPending("a") && gone(a, b)(), "選び待ちになったか、a が作られました")
}

// AC-0009-17-REJOIN-DELETED-ELSEWHERE
func TestAC_0009_17_RejoinDeletedElsewhere(t *testing.T) {
	w, a, b := twoPCs(t)
	_ = a.Engine.RemoveOther("laptop")
	w.Settle()
	mustDelete(t, a)
	w.Settle()
	err := b.Join()
	w.Step(time.Minute)
	t.Logf("実際: 誤り=%v、%s、A に無い=%v、B=%q", err, pendingOf(t, b), a.Missing(L1), mustRead(b, L1))
	check(t, err == nil && b.IsPending("a") && a.Missing(L1) && b.Has(L1, "v1"), "選び待ちにならないか、PC A に作られました")
}

// AC-0009-35-RELIST-PENDING
func TestAC_0009_35_RelistPending(t *testing.T) {
	w, a, c := joinWithDiff(t)
	_, _ = a.List.Remove("a")
	w.Settle()
	w.Settle()
	out := c.Has(L1, "local-of-c") && c.ItemState("a") == "removed"
	_, _ = a.List.Add("a")
	w.Step(time.Minute)
	t.Logf("実際: 外れている間は変わらない=%v、足し直した後=%s、A=%q、C=%q", out, pendingOf(t, c), mustRead(a, L1), mustRead(c, L1))
	check(t, out && c.IsPending("a") && a.Has(L1, "shared") && c.Has(L1, "local-of-c"), "選び待ちに戻らないか、変わりました")
}

// AC-0009-18-CHOOSE-LOCAL
func TestAC_0009_18_ChooseLocal(t *testing.T) {
	w, a, c := joinWithDiff(t)
	err := c.ChooseLocal("a", L1)
	within(t, w, "PC A も PC C の中身", both(a, c, "local-of-c"))
	w.Step(90 * time.Second)
	vs := versions(t, a, "a")
	t.Logf("実際: 誤り=%v、%s、戻せる版=%s、通知 %s", err, pendingOf(t, c), kinds(vs), notices(a, c))
	check(t, err == nil && quiet(a, c) && kinds(vs) == "overwritten:desk", "通知されたか、前の中身が残っていません")
	check(t, restores(t, w, a, vs[0], "shared"), "PC A の前の中身が戻せません")
}

// AC-0009-19-CHOOSE-SHARED
func TestAC_0009_19_ChooseShared(t *testing.T) {
	w, a, c := joinWithDiff(t)
	a.Offline()
	w.Settle()
	a.Write(L1, "a-edited")
	w.Settle()
	version := vaultContent(w, c, "a")
	err := c.ChooseShared("a")
	first := mustRead(c, L1)
	w.Settle()
	vs := versions(t, c, "a")
	a.Online()
	within(t, w, "つないだ後は両方が PC A の書き換えた中身", both(a, c, "a-edited"))
	t.Logf("実際: 誤り=%v、選んだ直後の C=%q、保管庫=%q、戻せる版=%s、通知 %s", err, first, version, kinds(vs), notices(a, c))
	check(t, err == nil && first == "shared" && kinds(vs) == "overwritten:third" && quiet(a, c), "共有の中身にならないか、前の中身が残っていません")
	check(t, restores(t, w, c, vs[0], "local-of-c"), "前の中身が戻せません")
}

// AC-0009-22-CHOOSE-UNKNOWN
func TestAC_0009_22_ChooseUnknown(t *testing.T) {
	w, a, c := joinWithDiff(t)
	writes := w.Cloud.Writes
	err := c.ChooseLocal("a", "/home/u/no-such-place")
	w.Settle()
	t.Logf("実際: 誤り=%v、C=%q、A=%q、保管庫への書き込み=%d", err, mustRead(c, L1), mustRead(a, L1), w.Cloud.Writes-writes)
	check(t, errors.Is(err, application.ErrNotShown) && c.IsPending("a") && c.Has(L1, "local-of-c") && a.Has(L1, "shared") && w.Cloud.Writes == writes, "受け付けられたか、変わりました")
}

// AC-0009-23-STALE
func TestAC_0009_23_Stale(t *testing.T) {
	w, a, c := joinWithDiff(t)
	seen, _ := c.Pending("a")
	a.Write(L1, "a-newer")
	w.Settle()
	err := c.Engine.Choose("a", application.Choice{Location: L1, Token: seen.Token})
	again, ok := c.Pending("a")
	w.Settle()
	t.Logf("実際: 誤り=%v、見せ直した共有の中身=%q、A=%q、C=%q", err, again.Shared.Content, mustRead(a, L1), mustRead(c, L1))
	check(t, errors.Is(err, application.ErrPendingStale) && ok && string(again.Shared.Content) == "a-newer" && again.Token != seen.Token && a.Has(L1, "a-newer"), "見た後に変わった版のまま届けられました")
}

// AC-0009-24-REFUSE-OFFLINE
func TestAC_0009_24_RefuseOffline(t *testing.T) {
	w, _, c := joinWithDiff(t)
	c.Offline()
	off := c.ChooseLocal("a", L1)
	offShared := c.ChooseShared("a")
	c.Online()
	w.Settle()
	_ = c.Engine.RequestHold("新しい版 v9 に入れ替えている")
	held := c.ChooseLocal("a", L1)
	_ = c.Engine.RequestRelease(c.Engine.Gate().Number)
	w.Settle()
	t.Logf("実際: ネットが切れている=%v／%v、停止の間=%v、%s", off, offShared, held, pendingOf(t, c))
	check(t, off != nil && offShared != nil && strings.Contains(off.Error(), "つながっていない"), "ネットが切れている理由が示されません")
	check(t, errors.Is(held, domain.ErrHeld) && strings.Contains(held.Error(), "新しい版 v9") && c.IsPending("a"), "停止の理由が示されないか、選び待ちでなくなりました")
}

// AC-0009-25-NOTIFY-ONCE・AC-0009-27-BAD-ENTRY
func TestAC_0009_25_27_NotifyOnce(t *testing.T) {
	w, a, c := joinWithDiff(t)
	w.Step(20 * time.Second)
	early := c.PendingNotices()
	w.Step(time.Minute)
	c.Engine = restart(c)
	for i := 0; i < 3; i++ {
		_ = c.Engine.FullReconcile()
		w.Settle()
	}
	n := c.PendingNotices()
	h := c.Engine.Health()
	a.Write(rinfra.EntryPath("a"), "壊れた記載")
	w.Settle()
	bad := c.Engine.Health()
	badState := c.ItemState("a")
	_, _ = a.List.Add("a")
	w.Step(90 * time.Second)
	t.Logf("実際: 60 秒より前の通知=%d、起動し直して 3 回突き合わせた後=%d（%+v）、選び待ちの印=%v、記載が誤った間=%s（印=%+v）、直った後=%s・通知=%d", early, n, c.Events.Pendings, h.PendingChoice, badState, bad, pendingOf(t, c), c.PendingNotices())
	check(t, early == 0 && n == 1 && string(c.Events.Pendings[0].Item) == "a" && h.PendingChoice, "通知が 1 回だけ頼まれていません")
	check(t, badState == "invalid" && bad.BadEntry && c.IsPending("a") && c.PendingNotices() == 1 && c.Has(L1, "local-of-c"), "直った後に選び待ちでないか、2 回目の通知が頼まれました")
}

// AC-0009-26-SHOWN-NO-NOTIFY
func TestAC_0009_26_ShownNoNotify(t *testing.T) {
	w, _, c := joinWithDiff(t)
	err := c.Engine.MarkPendingShown(application.Seen{Name: "a"})
	w.Step(2 * time.Minute)
	t.Logf("実際: 誤り=%v、通知=%d、選び待ちの印=%v", err, c.PendingNotices(), c.Engine.Health().PendingChoice)
	check(t, err == nil && c.PendingNotices() == 0 && c.Engine.Health().PendingChoice && c.IsPending("a"), "見せたのに通知されたか、状態に出ません")
}

// AC-0009-28-CLEAR-SAME
func TestAC_0009_28_ClearSame(t *testing.T) {
	w, a, c := joinWithDiff(t)
	from := len(w.Cloud.Ops)
	c.Write(L1, "shared")
	w.Settle()
	puts := putsOf(w, a, from)
	t.Logf("実際: %s、保管庫への a の書き込み=%d", pendingOf(t, c), puts)
	check(t, !c.IsPending("a") && puts == 0 && quiet(a, c), "選び待ちのままか、保管庫の版が変わりました")
}

// AC-0009-29-CLEAR-DELETED
// 消す操作で全 PC から消して 30 日を過ぎた様子は、前の tomonari の版の形の消した印を保管庫に置いて、期限で消えるまで待って表す
// （消す操作はパート B）。PC B と PC C は止まっていて、消した印を受け取っていない。
func TestAC_0009_29_ClearDeleted(t *testing.T) {
	w, a, b := twoPCs(t)
	c := w.AddDevice("third", "P1")
	w.Settle()
	_ = c.SetLocation("a", L1)
	w.Settle()
	b.Stopped, c.Stopped = true, true
	w.Step(24 * time.Hour)
	oldTombstone(t, w, a, "a", w.Clock.Now(), w.Clock.Now(), "v1", "desk", w.Clock.Now())
	w.Settle()
	w.Step(31 * 24 * time.Hour)
	b.Engine, b.Stopped = restart(b), false
	c.Engine, c.Stopped = restart(c), false
	c.Write(L1, "c-has")
	w.Step(time.Minute)
	waiting := b.IsPending("a") && c.IsPending("a")
	err := c.ChooseLocal("a", L1)
	w.Settle()
	for i := 0; i < 3; i++ {
		_ = b.Engine.FullReconcile()
		w.Settle()
	}
	still := b.IsPending("a") && b.Has(L1, "v1")
	b.Remove(L1)
	took, ok := w.Until(10*time.Second, func() bool { return b.Has(L1, "c-has") })
	w.Step(time.Minute)
	t.Logf("実際: 両方が選び待ち=%v、選んだ誤り=%v、消すまで B は選び待ち=%v、B が C の中身になるまで=%s（%v）、C=%q、B は %s、消した印=%v",
		waiting, err, still, took, ok, mustRead(c, L1), pendingOf(t, b), tombstone(w, a, "a"))
	check(t, waiting && err == nil && still && ok && c.Has(L1, "c-has") && !b.IsPending("a") && !tombstone(w, a, "a"), "PC C の a が消えたか、選び待ちが解けないか、10 秒以内に写し直されません")
}

// legacy は、前の tomonari の版（ぶつかりで止めていた版）の、写すファイルの状態です。
type legacy struct {
	State         string            `json:"State"`
	Name          string            `json:"Name"`
	Kind          string            `json:"Kind"`
	Base          *legacyBase       `json:"Base"`
	LocalChanged  bool              `json:"LocalChanged"`
	LocalDeleted  time.Time         `json:"LocalDeleted"`
	RejoinDeleted bool              `json:"RejoinDeleted"`
	Conflict      map[string]string `json:"Conflict,omitempty"`
}

type legacyBase struct {
	VaultVersion string
	Hash         string
	Deleted      bool
	Content      []byte
}

// downgrade は、PC の状態のファイルを、前の版の形に直します（a の設定ファイルだけを rep の様子にし、記載はそろったままにする）。
func downgrade(t *testing.T, d *rinfra.Device, rep legacy) {
	t.Helper()
	st, err := d.Engine.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	reps := map[string]legacy{}
	for k, rf := range st.Replicas {
		for _, p := range rf.Places {
			if p.Base != nil {
				reps[k] = legacy{State: "syncing", Name: string(rf.Name), Kind: string(rf.Kind), Base: &legacyBase{VaultVersion: rf.VaultVersion, Hash: p.Base.Hash, Deleted: !p.Base.Exists, Content: rf.Contents[p.Base.Hash]}}
			}
		}
	}
	rep.Name, rep.Kind = "a", string(domain.ConfigFile)
	if old, ok := reps["config-file|a"]; ok && rep.Base == nil && rep.State != "stopped-never" {
		rep.Base = old.Base
	}
	rep.State = strings.TrimSuffix(rep.State, "-never")
	reps["config-file|a"] = rep
	b, _ := json.Marshal(st)
	var raw map[string]any
	_ = json.Unmarshal(b, &raw)
	for _, k := range []string{"Format", "Seen", "Skew", "Noted", "Unreadable", "Link"} {
		delete(raw, k)
	}
	raw["Replicas"] = reps
	raw["LegacySavedAt"] = d.Clock.Now()
	b, _ = json.Marshal(raw)
	old := application.NewState()
	if err := json.Unmarshal(b, old); err != nil {
		t.Fatal("前の版の状態を読めません：", err)
	}
	if err := d.Engine.Store.Save(old); err != nil {
		t.Fatal(err)
	}
	d.Engine = restart(d)
}

// stripAt は、保管庫の a の版を、前の tomonari の版が置いた形（比べる時刻の無い版）に置き換え、配ったことのある印を消します。
func oldVault(t *testing.T, w *rinfra.World, d *rinfra.Device, content string) {
	t.Helper()
	plain, _ := json.Marshal(map[string]any{"k": "config-file", "n": "a", "e": true, "c": []byte(content)})
	if err := w.PutSealed(d, "f/"+string(d.Engine.Cipher.ObjectName("config", "a")), plain); err != nil {
		t.Fatal(err)
	}
	_ = d.Engine.Vault.Delete("h/" + string(d.Engine.Cipher.ObjectName("shared", "a")))
}

// AC-0009-31-MIGRATE
func TestAC_0009_31_Migrate(t *testing.T) {
	w, a, b := twoPCs(t)
	downgrade(t, b, legacy{State: "syncing"})
	b.Stopped = true
	w.Step(time.Hour)
	a.Write(L1, "a-newer")
	w.Settle()
	b.Stopped = false
	within(t, w, "PC B が PC A の中身になる", both(a, b, "a-newer"))
	t.Logf("実際: %s、通知 %s", pendingOf(t, b), notices(a, b))
	check(t, quiet(a, b), "通知されました")
}

// AC-0009-36-MIGRATE-UNSENT
func TestAC_0009_36_MigrateUnsent(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.AddDevice("laptop", "P1")
	a.AddItem("a")
	w.Settle()
	b.Stopped = true
	b.Write(L1, "unsent")
	_ = b.SetLocation("a", L1)
	downgrade(t, b, legacy{State: "syncing", Base: &legacyBase{Hash: "x", Content: []byte("unsent")}, LocalChanged: true})
	a.Write(L1, "a-first")
	_ = a.SetLocation("a", L1)
	w.Settle()
	b.Stopped = false
	w.Step(time.Minute)
	t.Logf("実際: %s、A=%q、B=%q", pendingOf(t, b), mustRead(a, L1), mustRead(b, L1))
	check(t, b.IsPending("a") && a.Has(L1, "a-first") && b.Has(L1, "unsent"), "選び待ちにならないか、変わりました")
}

// AC-0009-45-MIGRATE-JOIN-STOPPED
func TestAC_0009_45_MigrateJoinStopped(t *testing.T) {
	w, a, _ := twoPCs(t)
	c := w.AddDevice("third", "P1")
	w.Settle()
	c.Stopped = true
	w.Step(time.Hour)
	c.Write(L1, "default")
	_ = c.SetLocation("a", L1)
	downgrade(t, c, legacy{State: "stopped-never", Conflict: map[string]string{"ID": "x"}})
	c.Stopped = false
	w.Step(time.Minute)
	t.Logf("実際: %s、A=%q、C=%q", pendingOf(t, c), mustRead(a, L1), mustRead(c, L1))
	check(t, c.IsPending("a") && a.Has(L1, "v1") && c.Has(L1, "default"), "選び待ちにならないか、変わりました")
}

// AC-0009-43-LONG-MIGRATE
// 前の tomonari の版の PC A が置いた消した印は、その形で保管庫に直接置いて表す。
func TestAC_0009_43_LongMigrate(t *testing.T) {
	w, a, b := twoPCs(t)
	downgrade(t, b, legacy{State: "syncing"})
	b.Stopped = true
	oldTombstone(t, w, a, "a", w.Clock.Now(), w.Clock.Now(), "v1", "desk", w.Clock.Now()) // 前の tomonari の版の PC A が、a が無いのを見て置いた消した印
	w.Settle()
	w.Step(31 * 24 * time.Hour)
	_ = a.Engine.Vault.Delete("h/" + string(a.Engine.Cipher.ObjectName("shared", "a"))) // 前の版は、この印を置いていない
	a.Stopped = true
	before := countPrefix(w, "f/") + countPrefix(w, "h/")
	b.Stopped = false
	w.Step(time.Minute)
	_ = b.Engine.FullReconcile()
	w.Settle()
	reason := pendingOf(t, b)
	a.Stopped = false
	w.Settle()
	t.Logf("実際: 保管庫の版と印=%d、%s、A に無い=%v、B=%q", before, reason, a.Missing(L1), mustRead(b, L1))
	check(t, before == 0 && reason == "expired" && a.Missing(L1) && b.Has(L1, "v1"), "選び待ちにならないか、PC A に作られました")
	err := b.ChooseShared("a")
	w.Settle()
	t.Logf("実際: 共有（この PC からも消す）を選ぶ=%v、B に無い=%v", err, b.Missing(L1))
	check(t, err == nil && gone(a, b)(), "30 日を過ぎた項目で、消す方を選べません")
}

// AC-0008-26-MIGRATE-STOPPED
func TestAC_0008_26_MigrateStopped(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Stopped = true
	goTo(w, 10, 0)
	b.Write(L1, "b-stopped")
	downgrade(t, b, legacy{State: "stopped", LocalChanged: true, Conflict: map[string]string{"ID": "x"}})
	goTo(w, 10, 5)
	a.Write(L1, "a-newer")
	w.Settle()
	b.Engine.HoldForUpdate = true
	b.Engine.OnMark = func(domain.RequiredVersionChanged) {}
	b.Stopped = false
	w.Settle()
	held := b.Has(L1, "b-stopped")
	_ = b.Engine.RequestRelease(b.Engine.Gate().Number)
	within(t, w, "新しい方にそろう", both(a, b, "a-newer"))
	w.Settle()
	vs := versions(t, b, "a")
	st, _ := json.Marshal(b.Engine.State())
	t.Logf("実際: 停止の間は変わらない=%v、戻せる版=%s、通知 %s、止まった記録が残る=%v", held, kinds(vs), notices(a, b), strings.Contains(string(st), `"stopped"`))
	check(t, held && kinds(vs) == "overwritten:laptop" && b.OverwriteNotices() == 1 && a.OverwriteNotices() == 0 && !strings.Contains(string(st), `"stopped"`), "負けた PC B で 1 回知らされていないか、記録が残っています")
	check(t, restores(t, w, b, vs[0], "b-stopped"), "選ばれなかった中身が戻せません")
}

// AC-0008-27-MIGRATE-QUEUE
func TestAC_0008_27_MigrateQueue(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Stopped = true
	goTo(w, 9, 50)
	a.Stopped = true
	oldVault(t, w, a, "at-9:50")
	goTo(w, 10, 0)
	b.Write(L1, "at-10:00")
	st := b.Engine.State().Replicas["config-file|a"]
	downgrade(t, b, legacy{State: "syncing", LocalChanged: true, Base: &legacyBase{VaultVersion: st.VaultVersion, Hash: hashHex("at-10:00"), Content: []byte("at-10:00")}})
	goTo(w, 11, 0)
	a.Engine, a.Stopped = restart(a), false
	w.Settle()
	first := a.Has(L1, "at-9:50")
	b.Stopped = false
	within(t, w, "両方が 10:00 の中身", both(a, b, "at-10:00"))
	t.Logf("実際: 動かす前の PC A は 9:50 の中身=%v、通知 %s", first, notices(a, b))
	check(t, first, "前提が違います")
}

// AC-0009-37-RELIST-ADDED
func TestAC_0009_37_RelistAdded(t *testing.T) {
	w, a, b := twoPCs(t)
	_, _ = a.List.Remove("a")
	w.Settle()
	w.Settle()
	b.Write(L2, "different")
	_ = b.SetLocation("a", L2)
	w.Settle()
	_, _ = a.List.Add("a")
	w.Step(time.Minute)
	t.Logf("実際: %s、L2=%q、A=%q", pendingOf(t, b), mustRead(b, L2), mustRead(a, L1))
	check(t, b.IsPending("a") && b.Has(L2, "different") && a.Has(L1, "v1"), "選び待ちにならないか、変わりました")
}

// AC-0009-44-RELIST-ADDED-FIRST
func TestAC_0009_44_RelistAddedFirst(t *testing.T) {
	w, a, _ := twoPCs(t)
	c := w.AddDevice("third", "P1")
	_, _ = a.List.Remove("a")
	w.Settle()
	w.Settle()
	w.Devices[1].Stopped = true // PC B は、この場面に出てこない
	a.Stopped = true
	c.Write(L1, "different")
	_ = c.SetLocation("a", L1)
	_, _ = c.List.Add("a")
	w.Step(2 * time.Minute)
	reason, sent, n := pendingOf(t, c), vaultContent(w, c, "a"), c.PendingNotices()
	a.Engine, a.Stopped = restart(a), false
	w.Step(2 * time.Minute)
	t.Logf("実際: PC A が動くまで=%s・保管庫=%q・通知=%d、動いた後=%s・A=%q・通知=%d", reason, sent, n, pendingOf(t, c), mustRead(a, L1), c.PendingNotices())
	check(t, reason == "not-arrived" && sent == "" && n == 1, "送られたか、通知が 1 回頼まれていません")
	check(t, pendingOf(t, c) == "differs" && a.Has(L1, "v1") && c.PendingNotices() == 1, "選び待ちでないか、2 回目の通知が頼まれました")
}

// AC-0009-38-RESET-LOCATION
func TestAC_0009_38_ResetLocation(t *testing.T) {
	w, a, c := twoPCs(t)
	_, _ = c.List.UnsetLocation("a", L1)
	w.Settle()
	c.Write(L1, "edited")
	w.Settle()
	_ = c.SetLocation("a", L1)
	w.Step(time.Minute)
	t.Logf("実際: %s、C=%q、保管庫=%q", pendingOf(t, c), mustRead(c, L1), vaultContent(w, a, "a"))
	check(t, c.IsPending("a") && c.Has(L1, "edited") && vaultContent(w, a, "a") == "v1", "選び待ちにならないか、変わりました")
}

// AC-0009-32-UNREADABLE
func TestAC_0009_32_Unreadable(t *testing.T) {
	w, a, c := joinWithDiff(t)
	c.Tolerant = true
	c.FS.FailRead = map[string]bool{L2: true}
	c.Write(L2, "locked")
	w.Settle()
	rep, err := c.Engine.PendingChoices()
	cerr := c.ChooseLocal("a", L1)
	within(t, w, "a は選べる", func() bool { return a.Has(L1, "local-of-c") })
	t.Logf("実際: 誤り=%v、選べるもの=%d、まだ比べられていないもの=%+v、選んだ誤り=%v", err, len(rep.Items), rep.Waiting, cerr)
	check(t, err == nil && len(rep.Items) == 1 && rep.Items[0].Name == "a" && cerr == nil, "a が示されないか、選べません")
	check(t, len(rep.Waiting) == 1 && rep.Waiting[0].Name == "b" && strings.Contains(rep.Waiting[0].Reason, "読めません") && rep.Waiting[0].Stuck, "b と理由が示されません")
}

func hashHex(s string) string { return fmt.Sprintf("%x", sha256Of(s)) }
