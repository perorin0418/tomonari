package infrastructure_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// AC-0004-01-RESTORE
func TestAC_0004_01_Restore(t *testing.T) {
	skipPartB(t)
	w, a, b := twoPCs(t)
	a.Remove(L1)
	w.Settle()
	w.Step(10 * 24 * time.Hour)
	err := b.Engine.Restore("a", "")
	took, ok := w.Until(time.Minute, func() bool { return a.Has(L1, "v1") && b.Has(L1, "v1") })
	t.Logf("実際: 誤り=%v、両方が消す前の版になるまで=%s（%v）、保管庫の消す前の版=%d、消した印=%v", err, took, ok, countPrefix(w, "b/"), tombstoned(w, a))
	if err != nil || !ok || countPrefix(w, "b/") != 0 || tombstoned(w, a) {
		t.Fatal("戻せないか、消した印と消す前の版が残っています")
	}
}

// tombstoned は、保管庫の a の版が消した印かを返します。
func tombstoned(w *rinfra.World, d *rinfra.Device) bool {
	key := "f/" + string(d.Engine.Cipher.ObjectName("config", "a"))
	o, ok := w.Cloud.Objects()[key]
	if !ok {
		return false
	}
	plain, err := d.Engine.Cipher.Open(o.Data)
	return err == nil && strings.Contains(string(plain), `"e":false`)
}

// AC-0004-03-EXPIRE
func TestAC_0004_03_Expire(t *testing.T) {
	skipPartB(t)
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

// overwrittenOffline は、PC A がネットから切れている間に、a の置き場所 L1 と L2 を同じ見回りの間に違う中身に書き換え、
// 古い方の中身を上書きされた版として送り待ちに入れます（AC-0004-05・AC-0004-08 のはじめの状態）。
func overwrittenOffline(t *testing.T) (*rinfra.World, *rinfra.Device) {
	t.Helper()
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	a.Write(L1, "v1")
	a.AddItem("a", L1, L2)
	w.Settle()
	a.Offline()
	a.WriteAt(L1, "older", w.Clock.Now().Add(-time.Second))
	a.Write(L2, "newer")
	w.Settle()
	if a.Engine.QueueLength() == 0 || !a.Has(L1, "newer") {
		t.Fatalf("前提：上書きされた版が送り待ちに入りません（L1=%q、送り待ち=%d）", mustRead(a, L1), a.Engine.QueueLength())
	}
	return w, a
}

// AC-0004-05-EXPIRE-TAG
func TestAC_0004_05_ExpireTag(t *testing.T) {
	w, a := overwrittenOffline(t)
	w.Step(10 * 24 * time.Hour)
	a.Online()
	w.Settle()
	tag := backupTag(w)
	n := w.Cloud.Rules[tag]
	t.Logf("実際: 上書きされた版のタグ=%s、保管庫の期限切れの設定=%d 日、S3 が消すのは上書きしてから %d 日以上後", tag, n, 10+n)
	if tag != "expire-in-20" || n != 20 || 10+n < 30 {
		t.Fatal("期限切れのタグか設定が違います")
	}
}

// AC-0004-08-EXPIRE-TAG-EDGE
func TestAC_0004_08_ExpireTagEdge(t *testing.T) {
	w, a := overwrittenOffline(t)
	w.Step(10*24*time.Hour + 23*time.Hour - 10*time.Second)
	a.Online()
	w.Settle()
	tag := backupTag(w)
	t.Logf("実際: タグ=%s、S3 が消すのは上書きしてから %.2f 日以上後", tag, 10.96+float64(w.Cloud.Rules[tag]))
	if tag != "expire-in-20" || 10.96+float64(w.Cloud.Rules[tag]) < 30 {
		t.Fatal("期限切れのタグが違います")
	}
}

// AC-0004-10-RESTORE-REMOVED
func TestAC_0004_10_RestoreRemoved(t *testing.T) {
	skipPartB(t)
	w, a, b := twoPCs(t)
	a.Remove(L1)
	w.Settle()
	_, _ = a.List.Remove("a")
	w.Settle()
	err := b.Engine.Restore("a", "")
	w.Settle()
	t.Logf("実際: 誤り=%v、A に無い=%v、B に無い=%v", err, a.Missing(L1), b.Missing(L1))
	if err == nil || !strings.Contains(err.Error(), "一覧から外されています") || !a.Missing(L1) || !b.Missing(L1) {
		t.Fatal("外した項目が戻りました")
	}
}

// AC-0004-06-RESTORE-EXPIRED
func TestAC_0004_06_RestoreExpired(t *testing.T) {
	skipPartB(t)
	w, a, b := twoPCs(t)
	a.Remove(L1)
	w.Settle()
	// どの PC の常駐も動いていない間に 30 日と 1 時間たった（保管庫に消す前の版が残っている）。
	a.Stopped, b.Stopped = true, true
	w.Step(30*24*time.Hour + time.Hour)
	left := countPrefix(w, "b/")
	err := a.Engine.Restore("a", "")
	t.Logf("実際: 残っていた消す前の版=%d、誤り=%v、A に無い=%v、B に無い=%v", left, err, a.Missing(L1), b.Missing(L1))
	if left != 1 || !errors.Is(err, application.ErrExpired) || !a.Missing(L1) || !b.Missing(L1) {
		t.Fatal("期限を過ぎた版が戻りました")
	}
}

// AC-0004-07-RESTORE-LATEST
func TestAC_0004_07_RestoreLatest(t *testing.T) {
	skipPartB(t)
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
	err := b.Engine.Restore("a", "")
	_, ok := w.Until(time.Minute, func() bool { return a.Has(L1, "Y") && b.Has(L1, "Y") })
	t.Logf("実際: 戻す前の消す前の版=%d、誤り=%v、すべて Y=%v、戻した後の消す前の版=%d", before, err, ok, countPrefix(w, "b/"))
	left := versions(t, b, "a")
	if before != 2 || err != nil || !ok || tombstoned(w, a) || len(left) != 1 || !restores(t, w, b, left[0], "X") {
		t.Fatal("いちばん新しい版に戻らないか、X が期限まで残っていません")
	}
}
