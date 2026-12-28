package infrastructure_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

const (
	L1 = "/home/u/.claude/CLAUDE.md"
	L2 = "/home/u/work/CLAUDE.md"
)

// twoPCs は、PC A と PC B が項目 a を同期している試験の場を作ります。
func twoPCs(t *testing.T) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.AddDevice("laptop", "P1")
	a.Write(L1, "v1")
	a.AddItem("a", L1)
	w.Settle()
	if err := b.SetLocation("a", L1); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.Until(time.Minute, func() bool { return b.Has(L1, "v1") }); !ok {
		t.Fatalf("前提：PC B に a が届きません")
	}
	return w, a, b
}

// AC-0002-01-LOCAL
func TestAC_0002_01_Local(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	a.Write(L1, "old")
	a.AddItem("a", L1, L2)
	w.Settle()
	a.Write(L1, "new")
	took, ok := w.Until(5*time.Second, func() bool { return a.Has(L2, "new") })
	got, _ := a.Read(L2)
	t.Logf("実際: L2 の中身=%q、かかった時間=%s", got, took)
	if !ok {
		t.Fatalf("5 秒以内に L2 が L1 と同じになりません")
	}
}

// AC-0002-02-LOCAL-OFFLINE
func TestAC_0002_02_LocalOffline(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	a.Write(L1, "old")
	a.AddItem("a", L1, L2)
	w.Settle()
	a.Offline()
	a.Write(L1, "new")
	took, ok := w.Until(5*time.Second, func() bool { return a.Has(L2, "new") })
	t.Logf("実際: ネットが切れた状態で L2 が同じになるまで=%s（%v）、送り待ち=%d 件", took, ok, a.Engine.QueueLength())
	if !ok {
		t.Fatalf("ネットが切れていると同じ PC の中へ写りません")
	}
}

// AC-0002-03-REMOTE
func TestAC_0002_03_Remote(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Write(L1, "v2")
	took, ok := w.Until(time.Minute, func() bool { return b.Has(L1, "v2") })
	t.Logf("実際: PC B に届くまで=%s（%v）", took, ok)
	if !ok {
		t.Fatalf("1 分以内に届きません")
	}
}

// AC-0002-04-EXACT
func TestAC_0002_04_Exact(t *testing.T) {
	w, a, b := twoPCs(t)
	big := bytes.Repeat([]byte("0123456789abcdef"), 65536)
	cases := map[string][]byte{
		"CRLF":      []byte("line1\r\nline2\r\n"),
		"BOM":       append([]byte{0xEF, 0xBB, 0xBF}, []byte("設定")...),
		"Shift_JIS": {0x90, 0xdd, 0x92, 0xe8},
		"空":         {},
		"1MB":       big,
	}
	for _, name := range []string{"CRLF", "BOM", "Shift_JIS", "空", "1MB"} {
		want := cases[name]
		a.WriteBytes(L1, want)
		_, ok := w.Until(time.Minute, func() bool { return b.HasBytes(L1, want) })
		t.Logf("実際: %s を書いたとき PC B とバイト単位で同じ=%v（%d バイト）", name, ok, len(want))
		if !ok {
			t.Fatalf("%s がバイト単位で同じになりません", name)
		}
	}
}

// AC-0002-05-PARTIAL
func TestAC_0002_05_Partial(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	a.Write(L1, "base")
	a.AddItem("a", L1, L2)
	w.Settle()
	content := "base"
	var seen []string
	for i := 1; i <= 4; i++ {
		content += "+" + string(rune('0'+i))
		a.Write(L1, content)
		w.Step(500 * time.Millisecond)
		got, _ := a.Read(L2)
		seen = append(seen, got)
	}
	took, ok := w.Until(5*time.Second, func() bool { return a.Has(L2, content) })
	partial := false
	for _, s := range seen {
		if s != "base" && s != content {
			partial = true
		}
	}
	t.Logf("実際: 追記の間に L2 で見た中身=%q、途中の中身が写った=%v、最後の追記から写るまで=%s（%v）", seen, partial, took+500*time.Millisecond, ok)
	if partial || !ok {
		t.Fatalf("書きかけが写ったか、最後の中身が 5 秒以内に写りません")
	}
}

// AC-0002-06-DELETE
func TestAC_0002_06_Delete(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.AddDevice("laptop", "P1")
	a.Write(L1, "v1")
	a.AddItem("a", L1, L2)
	w.Settle()
	_ = b.SetLocation("a", L1)
	within(t, w, "前提：そろう", func() bool { return b.Has(L1, "v1") && a.Has(L2, "v1") })
	ans := a.Delete("a")
	atAnswer := a.Missing(L1) && a.Missing(L2)
	took, ok := w.Until(time.Minute, func() bool { return b.Missing(L1) })
	restored := stepWatch(w, 10*time.Second, func() bool { return !a.Missing(L1) || !a.Missing(L2) })
	backups := countPrefix(w, "b/")
	t.Logf("実際: 答え=%s、答えた時点で A の L1・L2 に無い=%v、PC B で無くなるまで=%s（%v）、保管庫の消す前の版=%d 件、項目の状態=%s、10 秒の間に写し直された=%v",
		ans.Kind, atAnswer, took, ok, backups, a.ItemState("a"), restored)
	if ans.Kind != application.DeleteAll || !atAnswer || !ok || backups != 1 || a.ItemState("a") != "listed" || restored {
		t.Fatalf("消す操作で全 PC から消えないか、消す前の版が残らないか、項目が一覧から無くなったか、写し直されました")
	}
}

// AC-0002-08-CATCHUP
func TestAC_0002_08_Catchup(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Stopped = true
	a.Write(L1, "while-stopped")
	w.Settle()
	// 常駐が止まっている間の知らせは、キューに残るか失われる。失われたときも、動き出したときの全体の突き合わせで取り込む。
	// 止まっている間の知らせを捨てる：動き出したときの全体の突き合わせだけで取り込めることを確かめる。
	_, _ = b.Engine.Notices.Receive(b.Engine.Membership().QueueRef, 0)
	b.Stopped = false
	b.Engine = restart(b)
	took, ok := w.Until(time.Minute, func() bool { return b.Has(L1, "while-stopped") })
	t.Logf("実際: 動かしてから新しい中身になるまで=%s（%v）", took, ok)
	if !ok {
		t.Fatalf("動き出した後に取り込みません")
	}
}

// AC-0002-09-BOTH-DELETED
func TestAC_0002_09_BothDeleted(t *testing.T) {
	w, a, b := twoPCs(t)
	pa, pb := a.PreviewDelete("a"), b.PreviewDelete("a")
	ansA := a.DeleteFile("a", pa.Token)
	ansB := b.DeleteFile("a", pb.Token)
	w.Settle()
	stopped := a.IsPending("a") || b.IsPending("a")
	notes := a.OverwriteNotices() + b.OverwriteNotices() + a.PendingNotices() + b.PendingNotices()
	backups := countPrefix(w, "b/")
	t.Logf("実際: 確かめた版が同じ=%v、答え A=%s・B=%s（%q）、選び待ち=%v、通知=%d、両方の PC で無い=%v、消す前の版=%d 件",
		pa.Token == pb.Token, ansA.Kind, ansB.Kind, ansB.Text, stopped, notes, gone(a, b)(), backups)
	if pa.Token != pb.Token || ansA.Kind != application.DeleteAll || ansB.Kind != application.DeleteNothing {
		t.Fatalf("片方が「消した」、もう片方が「消すファイルが無い」になりません")
	}
	if stopped || notes != 0 || !gone(a, b)() || backups != 1 {
		t.Fatalf("選び待ちか通知になったか、どちらかに残るか、消す前の版が 1 つではありません")
	}
}

// AC-0002-11-BOTH-DELETED-LATE
func TestAC_0002_11_BothDeletedLate(t *testing.T) {
	w, a, b := twoPCs(t)
	mustDelete(t, b)
	w.Settle()
	w.Step(31 * 24 * time.Hour)
	if n := countPrefix(w, "f/") + countPrefix(w, "b/"); n != 0 {
		t.Fatalf("前提：31 日たっても保管庫に a の版か消す前の版が %d 件あります", n)
	}
	writes, before := w.Cloud.Writes, a.Missing(L1)
	ans := a.Delete("a")
	t.Logf("実際: 答え=%s %q、保管庫へ書いた回数=%d、A の置き場所に無い=%v→%v", ans.Kind, ans.Text, w.Cloud.Writes-writes, before, a.Missing(L1))
	if ans.Kind != application.DeleteNothing || w.Cloud.Writes != writes || !a.Missing(L1) {
		t.Fatalf("「消すファイルが無い」と答えないか、保管庫に何か置いたか、置き場所が変わりました")
	}
}

// AC-0002-25-NO-RESTORE-AFTER-DELETE
func TestAC_0002_25_NoRestoreAfterDelete(t *testing.T) {
	w, a, b := twoPCs(t)
	term := w.Terminal(a)           // 常駐が動いている PC A の端末から
	ans := term.DeleteFile("a", "") // tomonari item delete a --yes
	restored := stepWatch(w, 30*time.Second, func() bool { return !a.Missing(L1) })
	t.Logf("実際: 答え=%s、30 秒の間に写し直された=%v、保管庫の今の版が消した印=%v、PC B に無い=%v", ans.Kind, restored, tombstone(w, a, "a"), b.Missing(L1))
	if ans.Kind != application.DeleteAll || restored || !tombstone(w, a, "a") || !b.Missing(L1) {
		t.Fatalf("写し直されたか、消した印が残らないか、PC B に残りました")
	}
}

func countPrefix(w *rinfra.World, prefix string) int {
	n := 0
	for k := range w.Cloud.Objects() {
		if strings.HasPrefix(k, prefix) {
			n++
		}
	}
	return n
}

// AC-0002-01-LOCAL（置き場所の 1 つに書けなくても、ほかの置き場所とほかの PC には写り続ける）
func TestAC_0002_01_OneLocationUnwritable(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.AddDevice("laptop", "P1")
	a.Write(L1, "v1")
	a.AddItem("a", L1, L2)
	w.Settle()
	_ = b.SetLocation("a", L1)
	w.Settle()
	var warns []error
	a.Engine.OnWarn = func(err error) { warns = append(warns, err) }
	a.FS.FailWrite = map[string]bool{L2: true}
	b.Write(L1, "v2") // ほかの PC の変更：L1 には書けるが L2 には書けない
	w.Settle()
	a.Write(L1, "v3") // この PC の L1 の変更は、ほかの PC へ送られ続ける
	_, ok := w.Until(time.Minute, func() bool { return b.Has(L1, "v3") })
	a.FS.FailWrite = nil
	_, healed := w.Until(10*time.Second, func() bool { return a.Has(L2, "v3") })
	t.Logf("実際: A の L1=%q、B に届いた=%v、知らせた誤り=%d 件、書けるようになって L2 に届いた=%v", mustRead(a, L1), ok, len(warns), healed)
	if !a.Has(L1, "v3") || !ok || len(warns) == 0 || !healed {
		t.Fatal("書けない置き場所が 1 つあるせいで、項目の同期全体が止まりました")
	}
}
