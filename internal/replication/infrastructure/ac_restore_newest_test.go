package infrastructure_test

import (
	"errors"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
)

const day = 24 * time.Hour

func pick(vs []application.BackupView, k domain.BackupKind) (application.BackupView, bool) {
	for _, v := range vs {
		if v.Kind == k {
			return v, true
		}
	}
	return application.BackupView{}, false
}

// AC-0004-02-RECREATED
func TestAC_0004_02_Recreated(t *testing.T) {
	skipPartB(t)
	w, a, b := twoPCs(t)
	a.Remove(L1)
	w.Settle()
	w.Step(time.Hour)
	b.Write(L1, "recreated")
	w.Settle()
	v, found := pick(versions(t, a, "a"), domain.BeforeDelete)
	if !found || !a.Has(L1, "recreated") {
		t.Fatalf("消す前の版が無いか、作り直した中身が届いていません（A=%q）", mustRead(a, L1))
	}
	err := a.Engine.Restore("a", v.ID)
	within(t, w, "両方が消す前の版の中身になる", both(a, b, "v1"))
	w.Settle()
	left, ok := pick(versions(t, b, "a"), domain.Overwritten)
	t.Logf("実際: 誤り=%v、残った上書きされた版=%v（%s が作った）、通知 %s", err, ok, left.Maker, notices(a, b))
	check(t, err == nil && ok && left.Maker == "laptop", "作り直した中身が残っていません")
	check(t, b.Overwritten("a", domain.NoticeRestoredOver) == 1 && b.OverwriteNotices() == 1 && a.OverwriteNotices() == 0, "PC B だけで 1 回通知されていません")
	check(t, restores(t, w, b, left, "recreated"), "作り直した中身に戻せません")
}

// AC-0004-04-LATE-DELETE
// PC A は前の tomonari の版（v0.2.0）で動き、切れている間に a が無いのを見て消したとみなした。31 日後につないで、
// 消した印（期限は置いた時刻から）と消す前の版を置く。前の tomonari の版は動かさず、その形で保管庫に直接置いて表す。
func TestAC_0004_04_LateDelete(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Stopped = true
	deleted := w.Clock.Now()
	w.Step(31 * day)
	put := w.Clock.Now()
	oldTombstone(t, w, b, "a", deleted, put, "v1", "desk", put)
	within(t, w, "PC B の a も無くなる", func() bool { return b.Missing(L1) })
	vs := versions(t, b, "a")
	t.Logf("実際: 置かれた後の版=%s", kinds(vs))
	if len(vs) == 0 {
		t.Fatal("消えた中身が残っていません")
	}
	left := vs[0].Expires.Sub(put)
	w.Step(29 * day)
	late := versions(t, b, "a")
	t.Logf("実際: 置かれた時刻から戻せる長さ=%s、29 日後に戻せる版=%d", left, len(late))
	check(t, left > 30*day-time.Hour && len(late) == 1 && restores(t, w, b, late[0], "v1"), "置かれた時刻から 30 日戻せません")
}

// AC-0004-11-LATE-DELETE-WITHIN
// PC A は前の tomonari の版（v0.2.0）で動き、31 日切れていて、つなぐ前日に a が無いのを見て消したとみなした。
func TestAC_0004_11_LateDeleteWithin(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Stopped = true
	w.Step(30 * day)
	deleted := w.Clock.Now()
	w.Step(day)
	oldTombstone(t, w, b, "a", deleted, deleted, "v1", "desk", deleted)
	within(t, w, "PC B の a も無くなる", func() bool { return b.Missing(L1) })
	v, ok := pick(versions(t, b, "a"), domain.BeforeDelete)
	t.Logf("実際: 消す前の版=%v、消した時刻から戻せる長さ=%s", ok, v.Expires.Sub(deleted))
	check(t, ok && v.Expires.Sub(deleted) > 30*day-time.Minute && v.Expires.Sub(deleted) <= 30*day && restores(t, w, b, v, "v1"), "消した時刻から 30 日戻せる版が残っていません")
}

// AC-0004-14-LATE-DELETE-OLDER
// PC A は前の tomonari の版（v0.2.0）で動き、切れている間に a が無いのを見て消したとみなしたが、その後に PC B が書き換えた。
// 前の tomonari の版の PC は、つないでも負けるので消した印を置かない：保管庫に何も置かずに、新しい版の PC が消さないことを確かめる。
func TestAC_0004_14_LateDeleteOlder(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Stopped = true
	w.Step(time.Hour)
	b.Write(L1, "from-b")
	w.Settle()
	w.Step(31 * day)
	w.Settle()
	_, _, shared := vaultOf(w, b, "a")
	t.Logf("実際: PC B の a=%q、保管庫の a=%q、消した印=%v、通知 %s", mustRead(b, L1), shared, tombstone(w, b, "a"), notices(b))
	check(t, b.Has(L1, "from-b") && shared == "from-b" && !tombstone(w, b, "a") && b.OverwriteNotices() == 0, "新しい tomonari の版の PC が a を消したか、通知されました")
}

// AC-0004-09-RESTORE-STOPPED
func TestAC_0004_09_RestoreStopped(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Stopped = true // 消す前の版は、前の tomonari の版の PC が置いた形で表す（消す操作はパート B）
	oldTombstone(t, w, b, "a", w.Clock.Now(), w.Clock.Now(), "v1", "desk", w.Clock.Now())
	w.Settle()
	a.Stopped = false
	c := w.AddDevice("third", "P1")
	c.Write(L1, "local-of-c")
	w.Settle()
	_ = c.SetLocation("a", L1)
	w.Settle()
	pending, kept := c.IsPending("a"), kinds(versions(t, c, "a"))
	err := c.Engine.Restore("a", "")
	w.Settle()
	t.Logf("実際: 選び待ち=%v、消す前の版=%s、誤り=%v、C の a=%q、A に無い=%v", pending, kept, err, mustRead(c, L1), a.Missing(L1))
	check(t, pending && kept != "" && errors.Is(err, application.ErrPending) && c.Has(L1, "local-of-c") && a.Missing(L1), "選び待ちの項目が戻されました")
}

// AC-0004-12-VERSIONS
func TestAC_0004_12_Versions(t *testing.T) {
	w, a, b := twoPCs(t)
	over := func(old, new string) { // PC A の old を、PC B の new が上書きする
		b.Offline()
		a.Write(L1, old)
		w.Settle()
		w.Step(time.Minute)
		b.Write(L1, new)
		w.Settle()
		b.Online()
		within(t, w, new+" にそろう", both(a, b, new))
	}
	over("X", "X2")
	w.Step(21 * day)
	over("Y", "Y2")
	w.Step(5 * day)
	// 消す前の版は、前の tomonari の版の PC が置いた形で表す（消す操作はパート B）。
	oldTombstone(t, w, b, "a", w.Clock.Now(), w.Clock.Now(), "Y2", "laptop", w.Clock.Now())
	w.Settle()
	all := kinds(versions(t, a, "a"))
	a.Stopped, b.Stopped = true, true // 期限切れの片付けをする常駐が動いていなくても、期限を過ぎた版は出さない
	w.Step(5*day + time.Hour)
	vs := versions(t, a, "a")
	t.Logf("実際: 31 日になる前=%s、31 日後=%s", all, kinds(vs))
	for _, v := range vs {
		t.Logf("実際: 種類=%s、時刻=%s、PC の名前=%s、期限=%s", v.KindText(), v.At, v.Maker, v.Expires)
		check(t, !v.At.IsZero() && v.Maker != "" && v.Expires.Equal(v.At.Add(30*day)), "時刻・PC の名前・期限がそろっていません")
	}
	check(t, all == "deleted:laptop,overwritten:desk,overwritten:desk" && kinds(vs) == "deleted:laptop,overwritten:desk" && vs[0].At.After(vs[1].At), "30 日以内の 2 つが新しい順に示されません")
}

// AC-0004-13-RESTORE-OVERWRITTEN・AC-0004-15-RESTORE-CHOOSE
func TestAC_0004_13_15_RestoreOverwritten(t *testing.T) {
	w, a, b := twoPCs(t)
	for _, p := range [][2]string{{"W", "W2"}, {"X", "Y"}} {
		b.Offline()
		a.Write(L1, p[0])
		w.Settle()
		w.Step(time.Minute)
		b.Write(L1, p[1])
		w.Settle()
		b.Online()
		within(t, w, p[1]+" にそろう", both(a, b, p[1]))
		w.Step(time.Minute)
	}
	err := a.Engine.Restore("a", "")
	var choose application.ErrChooseVersion
	w.Settle()
	t.Logf("実際: 版を選ばずに戻す誤り=%v、示された版=%s、A=%q、B=%q", err, kinds(choose.Versions), mustRead(a, L1), mustRead(b, L1))
	check(t, errors.As(err, &choose) && len(choose.Versions) == 2 && both(a, b, "Y")(), "版を選ぶよう一覧と一緒に示されないか、中身が変わりました")
	if len(choose.Versions) != 2 {
		return
	}
	err = a.Engine.Restore("a", choose.Versions[0].ID)
	within(t, w, "すべての置き場所が X になる", both(a, b, "X"))
	w.Settle()
	vs := versions(t, a, "a")
	t.Logf("実際: 誤り=%v、戻した後の版=%s", err, kinds(vs))
	check(t, err == nil && len(vs) == 2 && restores(t, w, a, vs[0], "Y"), "Y が上書きされた版として残っていません")
}

// AC-0004-16-EXPIRE-OVERWRITTEN
func TestAC_0004_16_ExpireOverwritten(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Offline()
	a.Write(L1, "X")
	w.Settle()
	w.Step(time.Minute)
	b.Write(L1, "Y")
	w.Settle()
	b.Online()
	within(t, w, "Y にそろう", both(a, b, "Y"))
	w.Settle()
	n := countPrefix(w, "b/")
	b.Stopped = true
	w.Step(30*day + time.Hour)
	_ = a.Engine.FullReconcile()
	t.Logf("実際: 上書きされた版の数 前=%d 後=%d、保管庫の a=%q", n, countPrefix(w, "b/"), vaultContent(w, a, "a"))
	check(t, n == 1 && countPrefix(w, "b/") == 0 && vaultContent(w, a, "a") == "Y" && a.Has(L1, "Y"), "期限を過ぎた上書きされた版が残ったか、今の版が無くなりました")
}
