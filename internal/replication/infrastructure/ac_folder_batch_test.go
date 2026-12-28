package infrastructure_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"
)

// stall は、中のファイルを n 個まで送ったところで、続きを送れなくします。返す関数で、また送れるようにします。
func stall(d *rinfra.Device, n int) (sent func() int, release func()) {
	c := 0
	d.Tolerant = true
	d.Trouble.PutErr = func(k string) error {
		if strings.HasPrefix(k, "m/") {
			if c >= n {
				return errors.New("一時的な誤り")
			}
			c++
		}
		return nil
	}
	return func() int { return c }, func() { d.Trouble.PutErr = nil }
}

// waitingFor は、d の置き場所が待っている PC の名前です。
func waitingFor(d *rinfra.Device) string {
	for _, p := range d.Folder("skills").Places {
		if p.Waiting != "" {
			return p.Waiting
		}
	}
	return ""
}

func numbered(n int, body string) []string {
	var out []string
	for i := range n {
		out = append(out, fmt.Sprintf("%02d.md", i), fmt.Sprint(body, i))
	}
	return out
}

// AC-0011-01：足したフォルダーの項目は、ほかの PC の一覧にフォルダーとして出る。
func TestAC_0011_01_Add(t *testing.T) {
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	w.Settle()
	a.AddFolder("skills")
	took, ok := w.Until(time.Minute, func() bool { return listed(t, b) })
	_, kind := itemOf(t, b, "skills")
	t.Logf("実際: 出るまで=%s（%v）、種類=%s", took, ok, kind)
	if !ok || kind != ssdomain.FolderItem {
		t.Fatal("フォルダーの項目として出ていません")
	}
}

// AC-0011-06：同じ名前を別の種類で足したら、後の方になり、負けた種類の中身は保管庫に残らない。
func TestAC_0011_06_Conflict(t *testing.T) {
	const L = "/home/u/a.txt"
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	w.Settle()
	a.Offline()
	b.Offline()
	a.Write(L, "ファイル")
	a.AddItem("a", L)
	w.Step(time.Minute)
	put(b, F1, "x.md", "x")
	b.AddFolder("a", F1)
	w.Settle()
	a.Online()
	b.Online()
	files := func() (n int) {
		for k := range w.Cloud.Objects() {
			if strings.HasPrefix(k, "f/") {
				n++
			}
		}
		return n
	}
	took, ok := w.Until(2*time.Minute, func() bool {
		_, ka := itemOf(t, a, "a")
		_, kb := itemOf(t, b, "a")
		return ka == ssdomain.FolderItem && kb == ssdomain.FolderItem && files() == 0 && folderObjects(w)["m"] == 1
	})
	w.Step(time.Minute)
	t.Logf("実際: そろうまで=%s（%v）、ファイルの項目の中身=%d、フォルダーの中身=%d、PC A の手元=%q", took, ok, files(), folderObjects(w)["m"], mustRead(a, L))
	if !ok || files() != 0 || !a.Has(L, "ファイル") {
		t.Fatal("種類のぶつかりの扱いが違います")
	}
}

// AC-0014-16：後回しの間は同じ PC の中でも写さず、つながってから比べて尋ねる。
func TestAC_0014_16_LaterOffline(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("PC-A", pass)
	put(a, F1, "a.md", "a", "b.md", "b")
	a.AddFolder("skills", F1)
	w.Step(30 * time.Second)
	c := w.AddDevice("PC-C", pass)
	c.Tolerant = true
	put(c, F1, "a.md", "Ca")
	c.FS.Busy[F1+"/a.md"] = true
	shareFolder(t, w, c, F1)
	put(c, F2, "a.md", "a")
	if err := c.SetLocation("skills", F2); err != nil {
		t.Fatal(err)
	}
	_, ready := w.Until(2*time.Minute, func() bool { return c.Has(F2+"/b.md", "b") })
	w.Settle()
	c.Offline()
	w.Settle()
	delete(c.FS.Busy, F1+"/a.md")
	w.Step(time.Minute)
	still := c.Has(F1+"/a.md", "Ca") && c.Has(F2+"/a.md", "a")
	c.Online()
	took, ok := w.Until(time.Minute, func() bool { return asked(c) != "" })
	t.Logf("実際: 用意=%v、切れている間は変わらない=%v、選び待ちまで=%s（%v）、一覧=%q", ready, still, took, ok, asked(c))
	if !ready || !still || !ok || asked(c) != "違う：a.md｜無い：" || !a.Has(F1+"/a.md", "a") {
		t.Fatal("後回しの扱いが違います")
	}
}

// AC-0014-18：最初の分を送り終えるまで、ほかの PC は比べずに待ち、空の置き場所には届いた分から写す。
func TestAC_0014_18_FirstBatch(t *testing.T) {
	w := rinfra.NewWorld()
	a, b, c := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass), w.AddDevice("PC-C", pass)
	w.Settle()
	put(a, F1, numbered(20, "A")...)
	put(b, F1, numbered(3, "B")...)
	sent, release := stall(a, 10)
	a.AddFolder("skills", F1)
	w.Until(time.Minute, func() bool { return sent() == 10 })
	shareFolder(t, w, b, F1)
	shareFolder(t, w, c, F1)
	w.Step(time.Minute)
	waits, early := waitingFor(b), asked(b)
	text := lines(b)
	files, _ := c.FS.List(F1)
	release()
	took, ok := w.Until(3*time.Minute, func() bool { return asked(b) != "" && same(c, F1, numbered(20, "A")...) })
	w.Step(time.Minute)
	t.Logf("実際: 途中：PC B が待つ相手=%q、選び待ち=%q、PC C に写った=%d 個、状態=%q。送り終えて選び待ちまで=%s（%v）、一覧=%q、通知=%d", waits, early, len(files), text, took, ok, asked(b), b.PendingNotices())
	if waits != "PC-A" || early != "" || len(files) != 10 || !strings.Contains(text, "PC-A") || !ok || asked(b) != "違う：00.md,01.md,02.md｜無い：" || b.PendingNotices() != 1 {
		t.Fatal("最初の分の扱いが違います")
	}
}

// AC-0014-19：待たずに始めると、いま届いている分と比べ、後から来た PC が違う分だけ尋ねる。
func TestAC_0014_19_StartNow(t *testing.T) {
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	w.Settle()
	put(a, F1, "a.md", "A", "b.md", "b", "c.md", "c", "d.md", "d", "e.md", "e", "z.md", "Az")
	sent, release := stall(a, 5)
	a.AddFolder("skills", F1)
	w.Until(time.Minute, func() bool { return sent() == 5 })
	a.Stopped = true
	put(b, F1, "a.md", "B")
	shareFolder(t, w, b, F1)
	w.Step(time.Minute)
	waits := waitingFor(b)
	if err := b.Engine.StartNow("skills", F1); err != nil {
		t.Fatal(err)
	}
	took, ok := w.Until(5*time.Minute, func() bool { return asked(b) != "" })
	first := asked(b)
	choose(t, b, application.Choice{Shared: true})
	w.Until(2*time.Minute, func() bool { return same(b, F1, "a.md", "A", "e.md", "e") })
	w.Settle()
	b.Write(F1+"/z.md", "Bz")
	w.Step(time.Minute)
	again, z := asked(b), folderObjects(w)["m"]
	before := memberState(w)
	release()
	a = w.Restart(a)
	a.Stopped = false
	took2, ok2 := w.Until(2*time.Minute, func() bool { return asked(a) != "" })
	w.Step(time.Minute)
	t.Logf("実際: 待つ相手=%q、選び待ちまで=%s（%v）=%q、その後の PC B=%q、保管庫=%d 個、PC A の選び待ちまで=%s（%v）=%q、通知=%d、保管庫が同じ=%v", waits, took, ok, first, again, z, took2, ok2, asked(a), a.PendingNotices(), memberState(w) == before)
	if waits != "PC-A" || !ok || first != "違う：a.md｜無い：" || again != "" || z != 6 || !ok2 || asked(a) != "違う：z.md｜無い：" || a.PendingNotices() != 1 || !a.Has(F1+"/z.md", "Az") || memberState(w) != before {
		t.Fatal("待たずに始めたときの扱いが違います")
	}
}

// AC-0014-21：最初の分を送っている PC がいなくなれば、待っている PC のどれか 1 台が引き継ぐ。
func TestAC_0014_21_Handover(t *testing.T) {
	for _, c := range []struct {
		name string
		gone func(t *testing.T, w *rinfra.World, a, b *rinfra.Device)
	}{
		{"やめる", func(t *testing.T, _ *rinfra.World, a, _ *rinfra.Device) {
			a.Engine.SendWait = 10 * time.Millisecond
			if err := a.Engine.Leave(true); err != nil {
				t.Fatal(err)
			}
		}},
		{"外される", func(t *testing.T, _ *rinfra.World, _, b *rinfra.Device) {
			if err := b.Engine.RemoveOther("PC-A"); err != nil {
				t.Fatal(err)
			}
		}},
		{"指定を外す", func(t *testing.T, _ *rinfra.World, a, _ *rinfra.Device) {
			if _, err := a.List.UnsetLocation("skills", F1); err != nil {
				t.Fatal(err)
			}
		}},
		{"切れている間に指定を外す", func(t *testing.T, _ *rinfra.World, a, b *rinfra.Device) {
			a.Offline()
			if _, err := a.List.UnsetLocation("skills", F1); err != nil {
				t.Fatal(err)
			}
			_ = a.Engine.Tick(true)
			a.Online()
		}},
		{"ドライブが外れる", func(_ *testing.T, _ *rinfra.World, a, _ *rinfra.Device) {
			a.FS.RemoveAll(F1)
			delete(a.FS.Drives, F1)
		}},
		{"ドライブが外れ、印を取り下げられないまま指定を外す", func(t *testing.T, w *rinfra.World, a, _ *rinfra.Device) {
			a.FS.RemoveAll(F1)
			delete(a.FS.Drives, F1)
			tried := 0
			a.Trouble.GetErr = func(k string) error {
				if strings.HasPrefix(k, "i/") {
					tried++
					return errors.New("応答が無い")
				}
				return nil
			}
			w.Until(time.Minute, func() bool { return tried > 0 })
			check(t, tried > 0, "用意：取り下げを試していません")
			if _, err := a.List.UnsetLocation("skills", F1); err != nil {
				t.Fatal(err)
			}
			w.Step(5 * time.Second)
			w.Restart(a)
			w.Step(5 * time.Second)
			a.Trouble.GetErr = nil
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := rinfra.NewWorld()
			a, b, d := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass), w.AddDevice("PC-C", pass)
			w.Settle()
			a.FS.Drives[F1] = "ext"
			put(a, F1, numbered(6, "A")...)
			put(b, F1, "b.md", "b")
			put(d, F1, "c.md", "c")
			stall(a, 2)
			sentB, freeB := stall(b, 0)
			sentC, freeC := stall(d, 0)
			_, _ = sentB, sentC
			a.AddFolder("skills", F1)
			w.Step(20 * time.Second)
			shareFolder(t, w, b, F1)
			shareFolder(t, w, d, F1)
			w.Step(20 * time.Second)
			was := waitingFor(b) + "・" + waitingFor(d)
			c.gone(t, w, a, b)
			took, ok := w.Until(time.Minute, func() bool {
				wb, wd := waitingFor(b), waitingFor(d)
				return wb == "PC-C" && wd == "" || wd == "PC-B" && wb == ""
			})
			now := waitingFor(b) + "・" + waitingFor(d)
			freeB()
			freeC()
			_, end := w.Until(3*time.Minute, func() bool { return b.Has(F1+"/c.md", "c") && d.Has(F1+"/b.md", "b") })
			t.Logf("実際: %s：待つ相手 前=%s、引き継ぐまで=%s（%v）、後=%s、最後までそろった=%v", c.name, was, took, ok, now, end)
			if was != "PC-A・PC-A" || !ok || !end {
				t.Fatal("引き継いでいません")
			}
		})
	}
}

// AC-0014-22：送っている PC が状態を失って加え直しても、待ち続ける PC は残らない。
func TestAC_0014_22_HandoverRejoin(t *testing.T) {
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	w.Settle()
	put(a, F1, numbered(6, "A")...)
	put(b, F1, "b.md", "b")
	stall(a, 2)
	a.AddFolder("skills", F1)
	w.Step(20 * time.Second)
	shareFolder(t, w, b, F1)
	w.Step(20 * time.Second)
	was := waitingFor(b)
	a.Stopped = true
	if err := b.Engine.RemoveOther("PC-A"); err != nil {
		t.Fatal(err)
	}
	n := w.AddDevice("PC-A", pass) // 同じ名前の、状態の無い PC
	put(n, F1, numbered(6, "A")...)
	shareFolder(t, w, n, F1)
	all := append(numbered(6, "A"), "b.md", "b")
	took, ok := w.Until(time.Minute, func() bool { return waitingFor(b) == "" || waitingFor(n) == "" })
	_, end := w.Until(4*time.Minute, func() bool { return same(b, F1, all...) && same(n, F1, all...) })
	t.Logf("実際: 前=%q、始めるまで=%s（%v）、最後までそろった=%v、待つ相手=%q/%q", was, took, ok, end, waitingFor(b), waitingFor(n))
	if was != "PC-A" || !ok || !end || waitingFor(b)+waitingFor(n) != "" {
		t.Fatal("待ち続けています")
	}
}

// AC-0014-27：最初の分を送っている間に、同じ PC に足した置き場所は、送り終えてから比べる。
func TestAC_0014_27_FirstBatchSamePC(t *testing.T) {
	w := rinfra.NewWorld()
	b := w.AddDevice("PC-B", pass)
	put(b, F1, numbered(20, "1:")...)
	put(b, F2, numbered(3, "2:")...)
	sent, release := stall(b, 10)
	b.AddFolder("skills", F1)
	w.Until(time.Minute, func() bool { return sent() == 10 })
	if err := b.SetLocation("skills", F2); err != nil {
		t.Fatal(err)
	}
	w.Step(time.Minute)
	files, _ := b.FS.List(F2)
	still := len(files) == 3 && same(b, F2, numbered(3, "2:")...) && asked(b) == ""
	release()
	took, ok := w.Until(3*time.Minute, func() bool { return asked(b) != "" })
	w.Step(time.Minute)
	t.Logf("実際: 送っている間は変わらない=%v、選び待ちまで=%s（%v）、一覧=%q、通知=%d", still, took, ok, asked(b), b.PendingNotices())
	if !still || !ok || asked(b) != "違う：00.md,01.md,02.md｜無い：" || b.PendingNotices() != 1 || !same(b, F2, numbered(3, "2:")...) {
		t.Fatal("足した置き場所の扱いが違います")
	}
}

// AC-0014-28：待たずに始めた後のぶつかりは、選ばせずに時刻で決める。
func TestAC_0014_28_StartNowLater(t *testing.T) {
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	w.Settle()
	put(a, F1, "a.md", "a", "b.md", "b")
	sent, release := stall(a, 1)
	a.AddFolder("skills", F1)
	w.Until(time.Minute, func() bool { return sent() == 1 })
	put(b, F1, "k.md", "k")
	shareFolder(t, w, b, F1)
	w.Step(30 * time.Second)
	if err := b.Engine.StartNow("skills", F1); err != nil {
		t.Fatal(err)
	}
	w.Step(time.Minute)
	b.Offline()
	goTo(w, 10, 0)
	b.Write(F1+"/w.md", "B の w")
	goTo(w, 10, 5)
	a.Write(F1+"/w.md", "A の w")
	release()
	w.Step(time.Minute)
	b.Online()
	took, ok := w.Until(time.Minute, func() bool { return b.Has(F1+"/w.md", "A の w") })
	w.Settle()
	vs := folderVersions(t, b, "w.md")
	t.Logf("実際: そろうまで=%s（%v）、選び待ち=%q/%q、PC A=%q、版=%d 件", took, ok, asked(a), asked(b), mustRead(a, F1+"/w.md"), len(vs))
	if !ok || asked(a)+asked(b) != "" || !a.Has(F1+"/w.md", "A の w") || len(vs) != 1 || vs[0].Kind != domain.Overwritten || vs[0].Maker != "PC-B" {
		t.Fatal("時刻で決まっていません")
	}
}

// AC-0016-09 の (2)：選び待ちの間は戻せない。
func TestAC_0016_09_RefusePending(t *testing.T) {
	w, a, b := folderPair(t, three...)
	a.Remove(F1 + "/b.md")
	w.Until(time.Minute, func() bool { return b.Missing(F1 + "/b.md") })
	w.Settle()
	b.FS.Mkdir(F2)
	b.Write(F2+"/a.md", "違う")
	if err := b.SetLocation("skills", F2); err != nil {
		t.Fatal(err)
	}
	w.Until(time.Minute, func() bool { return asked(b) != "" })
	id, before := versionOf(t, b, "b.md"), memberState(w)
	one := b.Engine.RestoreMember("skills", id)
	_, all := b.Engine.RestoreTogether("skills", id)
	t.Logf("実際: 選び待ち=%q：1 つ=%v、まとめて=%v、保管庫が同じ=%v", asked(b), one, all, memberState(w) == before)
	if asked(b) == "" || one == nil || all == nil || !strings.Contains(one.Error(), "選") || memberState(w) != before || !b.Missing(F1+"/b.md") {
		t.Fatal("断られないか、変わりました")
	}
}
