package infrastructure_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// AC-0004-01-RESTORE
func TestAC_0004_01_Restore(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Remove(L1)
	w.Settle()
	w.Step(10 * 24 * time.Hour)
	err := b.Engine.Restore("a")
	took, ok := w.Until(time.Minute, func() bool { return a.Has(L1, "v1") && b.Has(L1, "v1") })
	t.Logf("実際: 誤り=%v、両方が消す前の版になるまで=%s（%v）、保管庫の消す前の版=%d、消した印=%v", err, took, ok, countPrefix(w, "b/"), tombstoned(w, a))
	if err != nil || !ok || countPrefix(w, "b/") != 0 || tombstoned(w, a) {
		t.Fatal("戻せないか、消した印と消す前の版が残っています")
	}
}

// tombstoned は、保管庫の a の版が消した印かを返します。
func tombstoned(w *rinfra.World, d *rinfra.Device) bool {
	key := "f/" + d.Engine.Cipher.ObjectName("config", "a")
	o, ok := w.Cloud.Objects()[key]
	if !ok {
		return false
	}
	plain, err := d.Engine.Cipher.Open(o.Data)
	return err == nil && strings.Contains(string(plain), `"e":false`)
}

// AC-0004-02-RECREATED
func TestAC_0004_02_Recreated(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Remove(L1)
	w.Settle()
	b.Write(L1, "recreated")
	w.Settle()
	err := a.Engine.Restore("a")
	w.Settle()
	t.Logf("実際: 誤り=%v、止まった=%v、B=%q、消す前の版=%d", err, a.IsStopped("a"), mustRead(b, L1), countPrefix(w, "b/"))
	if !errors.Is(err, application.ErrRestoreConflict) || !a.IsStopped("a") || !b.Has(L1, "recreated") || countPrefix(w, "b/") != 1 {
		t.Fatal("作り直された中身とぶつからないか、上書きされました")
	}
}

// AC-0004-03-EXPIRE
func TestAC_0004_03_Expire(t *testing.T) {
	w, a, _ := twoPCs(t)
	a.Remove(L1)
	w.Settle()
	w.Step(30*24*time.Hour + time.Hour)
	_ = a.Engine.FullReconcile()
	t.Logf("実際: 30 日と 1 時間後の消す前の版=%d、消した印=%v", countPrefix(w, "b/"), tombstoned(w, a))
	if countPrefix(w, "b/") != 0 || tombstoned(w, a) {
		t.Fatal("期限を過ぎた消す前の版か消した印が残っています")
	}
}

func backupTag(w *rinfra.World) string {
	for k, o := range w.Cloud.Objects() {
		if strings.HasPrefix(k, "b/") {
			return o.Tags[application.ExpireTagKey]
		}
	}
	return ""
}

// AC-0004-05-EXPIRE-TAG
func TestAC_0004_05_ExpireTag(t *testing.T) {
	w, a, _ := twoPCs(t)
	a.Offline()
	a.Remove(L1)
	w.Settle()
	w.Step(10 * 24 * time.Hour)
	a.Online()
	w.Settle()
	tag := backupTag(w)
	n := w.Cloud.Rules[tag]
	mark := w.Cloud.Objects()["f/"+a.Engine.Cipher.ObjectName("config", "a")].Tags[application.ExpireTagKey]
	t.Logf("実際: 消す前の版のタグ=%s、消した印のタグ=%s、保管庫の期限切れの設定=%d 日、S3 が消すのは消してから %d 日以上後", tag, mark, n, 10+n)
	if tag != "expire-in-20" || mark != "expire-in-20" || n != 20 || 10+n < 30 {
		t.Fatal("期限切れのタグか設定が違います")
	}
}

// AC-0004-08-EXPIRE-TAG-EDGE
func TestAC_0004_08_ExpireTagEdge(t *testing.T) {
	w, a, _ := twoPCs(t)
	a.Offline()
	a.Remove(L1)
	w.Settle()
	w.Step(10*24*time.Hour + 23*time.Hour - 10*time.Second)
	a.Online()
	w.Settle()
	tag := backupTag(w)
	t.Logf("実際: タグ=%s、S3 が消すのは消してから %.2f 日以上後", tag, 10.96+float64(w.Cloud.Rules[tag]))
	if tag != "expire-in-20" || 10.96+float64(w.Cloud.Rules[tag]) < 30 {
		t.Fatal("期限切れのタグが違います")
	}
}

// AC-0004-09-RESTORE-STOPPED
func TestAC_0004_09_RestoreStopped(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Remove(L1)
	w.Settle()
	b.Write(L1, "recreated")
	w.Settle()
	_ = a.Engine.Restore("a") // 止まる
	w.Settle()
	before := [2]string{mustRead(a, L1), mustRead(b, L1)}
	err := a.Engine.Restore("a")
	w.Settle()
	t.Logf("実際: 誤り=%v、A=%q→%q、B=%q→%q", err, before[0], mustRead(a, L1), before[1], mustRead(b, L1))
	if err == nil || !strings.Contains(err.Error(), "ぶつかりで止まっています") || mustRead(b, L1) != before[1] || mustRead(a, L1) != before[0] {
		t.Fatal("止まっているのに戻せたか、置き場所が変わりました")
	}
}

// AC-0004-10-RESTORE-REMOVED
func TestAC_0004_10_RestoreRemoved(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Remove(L1)
	w.Settle()
	_, _ = a.List.Remove("a")
	w.Settle()
	err := b.Engine.Restore("a")
	w.Settle()
	t.Logf("実際: 誤り=%v、A に無い=%v、B に無い=%v", err, a.Missing(L1), b.Missing(L1))
	if err == nil || !strings.Contains(err.Error(), "一覧から外されています") || !a.Missing(L1) || !b.Missing(L1) {
		t.Fatal("外した項目が戻りました")
	}
}

// AC-0004-06-RESTORE-EXPIRED
func TestAC_0004_06_RestoreExpired(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Remove(L1)
	w.Settle()
	// どの PC の常駐も動いていない間に 30 日と 1 時間たった（保管庫に消す前の版が残っている）。
	a.Stopped, b.Stopped = true, true
	w.Step(30*24*time.Hour + time.Hour)
	left := countPrefix(w, "b/")
	err := a.Engine.Restore("a")
	t.Logf("実際: 残っていた消す前の版=%d、誤り=%v、A に無い=%v、B に無い=%v", left, err, a.Missing(L1), b.Missing(L1))
	if left != 1 || !errors.Is(err, application.ErrExpired) || !a.Missing(L1) || !b.Missing(L1) {
		t.Fatal("期限を過ぎた版が戻りました")
	}
}

// AC-0004-07-RESTORE-LATEST
func TestAC_0004_07_RestoreLatest(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Write(L1, "X")
	w.Settle()
	a.Remove(L1)
	w.Settle()
	w.Step(24 * time.Hour)
	a.Write(L1, "Y")
	w.Settle()
	a.Remove(L1)
	w.Settle()
	before := countPrefix(w, "b/")
	err := b.Engine.Restore("a")
	_, ok := w.Until(time.Minute, func() bool { return a.Has(L1, "Y") && b.Has(L1, "Y") })
	t.Logf("実際: 戻す前の消す前の版=%d、誤り=%v、すべて Y=%v、戻した後の消す前の版=%d", before, err, ok, countPrefix(w, "b/"))
	if before != 2 || err != nil || !ok || countPrefix(w, "b/") != 0 {
		t.Fatal("いちばん新しい版に戻らないか、消す前の版が残っています")
	}
}

// AC-0004-04-LATE-DELETE
func TestAC_0004_04_LateDelete(t *testing.T) {
	for _, choice := range []string{"vault", "delete"} {
		w, a, b := twoPCs(t)
		a.Offline()
		a.Remove(L1)
		w.Settle()
		w.Step(31 * 24 * time.Hour)
		a.Online()
		w.Settle()
		c, stopped := a.Conflict("a", domain.ConfigFile)
		vaultSame := !tombstoned(w, a) && countPrefix(w, "f/") == 1
		t.Logf("実際: [%s] 保管庫が変わらない=%v、B が変わらない=%v、A で止まった=%v", choice, vaultSame, b.Has(L1, "v1"), stopped)
		if !vaultSame || !b.Has(L1, "v1") || !stopped {
			t.Fatal("30 日を過ぎて送り待ちだった消した印の扱いが違います")
		}
		if choice == "vault" {
			v, _ := rinfra.VersionAt(c, "vault")
			err := a.Engine.Resolve(domain.Resolution{ConflictID: c.ID, Choice: domain.ChooseVersion, VersionID: v.ID, Seen: rinfra.SeenOf(c)})
			w.Settle()
			t.Logf("実際: 保管庫の版を選ぶ→誤り=%v、A に戻った=%v", err, a.Has(L1, "v1"))
			if err != nil || !a.Has(L1, "v1") {
				t.Fatal("保管庫の版を選んでも A に戻りません")
			}
		} else {
			chosen := w.Clock.Now()
			err := a.Engine.Resolve(domain.Resolution{ConflictID: c.ID, Choice: domain.ChooseDelete, Seen: rinfra.SeenOf(c)})
			_, ok := w.Until(time.Minute, func() bool { return a.Missing(L1) && b.Missing(L1) })
			w.Step(29 * 24 * time.Hour)
			rerr := b.Engine.Restore("a")
			t.Logf("実際: 消すを選ぶ→誤り=%v、すべてで無い=%v、選んでから %s で戻す→誤り=%v", err, ok, w.Clock.Now().Sub(chosen), rerr)
			if err != nil || !ok || rerr != nil {
				t.Fatal("消すを選んだ結果が違います")
			}
		}
	}
}

// AC-0004-11-LATE-DELETE-WITHIN
func TestAC_0004_11_LateDeleteWithin(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Offline()
	w.Step(30 * 24 * time.Hour)
	a.Remove(L1)
	deleted := w.Clock.Now()
	w.Settle()
	w.Step(24*time.Hour - 20*time.Second)
	a.Online()
	took, ok := w.Until(time.Minute, func() bool { return b.Missing(L1) })
	stopped := a.IsStopped("a") || b.IsStopped("a")
	w.Step(28 * 24 * time.Hour)
	err := b.Engine.Restore("a")
	t.Logf("実際: ぶつかり=%v、B で無くなるまで=%s（%v）、消してから %s で戻す→誤り=%v", stopped, took, ok, w.Clock.Now().Sub(deleted), err)
	if stopped || !ok || err != nil {
		t.Fatal("消してから 30 日以内につないだのに、ふつうに送られません")
	}
}
