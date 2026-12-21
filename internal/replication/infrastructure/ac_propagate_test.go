package infrastructure_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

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

// AC-0002-12-LOCAL-WSL
func TestAC_0002_12_LocalWSL(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	wsl, win := "/home/u/.claude/CLAUDE.md", "/mnt/c/Users/u/.claude/CLAUDE.md"
	a.Write(wsl, "x")
	a.AddItem("a", wsl, win)
	w.Settle()
	a.Write(wsl, "from-wsl")
	took1, ok1 := w.Until(5*time.Second, func() bool { return a.Has(win, "from-wsl") })
	a.Write(win, "from-win")
	took2, ok2 := w.Until(5*time.Second, func() bool { return a.Has(wsl, "from-win") })
	t.Logf("実際: WSL→Windows=%s（%v）、Windows→WSL=%s（%v）", took1, ok1, took2, ok2)
	if !ok1 || !ok2 {
		t.Fatalf("5 秒以内に写りません")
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
	w, a, b := twoPCs(t)
	a.Remove(L1)
	took, ok := w.Until(time.Minute, func() bool { return b.Missing(L1) })
	backups := countPrefix(w, "b/")
	t.Logf("実際: PC B で無くなるまで=%s（%v）、保管庫の消す前の版=%d 件", took, ok, backups)
	if !ok || backups != 1 {
		t.Fatalf("消したことが届かないか、消す前の版が残っていません")
	}
}

// AC-0002-07-OFFLINE
func TestAC_0002_07_Offline(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.AddDevice("laptop", "P1")
	pa, pb := "/home/u/a.txt", "/home/u/b.txt"
	a.Write(pa, "a1")
	a.Write(pb, "b1")
	a.AddItem("a", pa)
	a.AddItem("b", pb)
	w.Settle()
	_ = b.SetLocation("a", pa)
	_ = b.SetLocation("b", pb)
	w.Until(time.Minute, func() bool { return b.Has(pa, "a1") && b.Has(pb, "b1") })
	a.Offline()
	a.Write(pa, "a2")
	w.Settle()
	a.Remove(pb)
	w.Settle()
	a.Online()
	took, ok := w.Until(time.Minute, func() bool { return b.Has(pa, "a2") && b.Missing(pb) })
	t.Logf("実際: つないでから PC B で a=新しい中身・b=無し になるまで=%s（%v）、消す前の版=%d 件", took, ok, countPrefix(w, "b/"))
	if !ok || countPrefix(w, "b/") != 1 {
		t.Fatalf("つないだ後に届かないか、消す前の版がありません")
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
	a.Offline()
	b.Remove(L1)
	w.Settle()
	w.Step(29*24*time.Hour - 20*time.Second)
	a.Remove(L1)
	deletedAtA := w.Clock.Now()
	w.Settle()
	w.Step(2 * 24 * time.Hour)
	a.Online()
	w.Settle()
	stopped := a.IsStopped("a") || b.IsStopped("a")
	notes := len(a.Events.Detected) + len(b.Events.Detected)
	backups := countPrefix(w, "b/")
	bothMissing := a.Missing(L1) && b.Missing(L1)
	elapsedFromA := w.Clock.Now().Sub(deletedAtA)
	err := b.Engine.Restore("a")
	t.Logf("実際: ぶつかり=%v、ぶつかりの知らせ=%d、両方の PC で無い=%v、消す前の版=%d 件、A で消してから %s で戻す→誤り=%v",
		stopped, notes, bothMissing, backups, elapsedFromA, err)
	if stopped || notes != 0 || !bothMissing || backups < 1 || err != nil {
		t.Fatalf("両方で消したときに黙ってそろわないか、A の消す前の版が残っていません")
	}
}

// AC-0002-11-BOTH-DELETED-LATE
func TestAC_0002_11_BothDeletedLate(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Offline()
	b.Remove(L1)
	w.Settle()
	a.Remove(L1)
	w.Settle()
	w.Step(31 * 24 * time.Hour)
	a.Online()
	w.Settle()
	stopped := a.IsStopped("a") || b.IsStopped("a")
	f, bk := countPrefix(w, "f/"), countPrefix(w, "b/")
	t.Logf("実際: ぶつかり=%v、A に無い=%v、B に無い=%v、保管庫の版と消した印=%d、消す前の版=%d", stopped, a.Missing(L1), b.Missing(L1), f, bk)
	if stopped || !a.Missing(L1) || !b.Missing(L1) || f != 0 || bk != 0 {
		t.Fatalf("31 日後に黙ってそろわないか、保管庫に残っています")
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

// AC-0002-07-OFFLINE（ネットが切れている間に、消す→作り直す→消すをしたとき、最後の中身と時刻だけを残す）
func TestAC_0002_07_OfflineDeleteRecreate(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Offline()
	a.Remove(L1)
	w.Settle()
	a.Write(L1, "Z")
	w.Settle()
	a.Remove(L1)
	second := w.Clock.Now()
	w.Settle()
	a.Online()
	w.Until(time.Minute, func() bool { return b.Missing(L1) })
	var contents []string
	var at []time.Time
	for k, o := range w.Cloud.Objects() {
		if strings.HasPrefix(k, "b/") {
			plain, _ := a.Engine.Cipher.Open(o.Data)
			var rec struct {
				D time.Time `json:"d"`
				C []byte    `json:"c"`
			}
			_ = json.Unmarshal(plain, &rec)
			contents = append(contents, string(rec.C))
			at = append(at, rec.D)
		}
	}
	t.Logf("実際: 消す前の版=%q、消した時刻=%v（2 回目に消したのは %v ごろ）", contents, at, second)
	if len(contents) != 1 || contents[0] != "Z" || at[0].Before(second.Add(-5*time.Second)) {
		t.Fatal("最後の中身と時刻の消す前の版だけが残りません")
	}
}

// AC-0003-15-FETCH（同期している項目に、この PC で置き場所を後から足す）
func TestAC_0003_15_AddLocationLater(t *testing.T) {
	w, a, b := twoPCs(t)
	if err := a.SetLocation("a", L2); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	t.Logf("実際: 足した置き場所=%q、A の元の置き場所=%q、B=%q、保管庫=%q、止まった=%v", mustRead(a, L2), mustRead(a, L1), mustRead(b, L1), vaultContent(w, a, "a"), a.IsStopped("a"))
	if !a.Has(L2, "v1") || !a.Has(L1, "v1") || !b.Has(L1, "v1") || vaultContent(w, a, "a") != "v1" || a.IsStopped("a") {
		t.Fatal("後から足した置き場所に版が置かれないか、ほかが変わりました")
	}
	// 違う中身があるところを後から足すと、止まる。
	a.Write("/home/u/other.md", "different")
	_ = a.SetLocation("a", "/home/u/other.md")
	w.Settle()
	t.Logf("実際: 違う中身の置き場所を足したとき止まった=%v、B=%q", a.IsStopped("a"), mustRead(b, L1))
	if !a.IsStopped("a") || !b.Has(L1, "v1") {
		t.Fatal("違う中身の置き場所を足したのに止まりません")
	}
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
