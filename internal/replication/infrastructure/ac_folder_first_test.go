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

const pass = "correct horse battery"

// put は、フォルダー root に、パスと中身の組を書きます。
func put(d *rinfra.Device, root string, files ...string) {
	d.FS.Mkdir(root)
	for i := 0; i+1 < len(files); i += 2 {
		d.Write(root+"/"+files[i], files[i+1])
	}
}

// same は、フォルダー root の中のファイルが、どれも決まった中身かです。
func same(d *rinfra.Device, root string, files ...string) bool {
	for i := 0; i+1 < len(files); i += 2 {
		if !d.Has(root+"/"+files[i], files[i+1]) {
			return false
		}
	}
	return true
}

// asked は、選び待ちの一覧を「違う：…｜無い：」の形で並べます（無くなっていたファイルは、もう選ばせない。POL-0153）。
// 選び待ちでなければ空です。
func asked(d *rinfra.Device) string {
	p, ok := d.Pending("skills")
	if !ok || p.Folder == nil {
		return ""
	}
	var ds []string
	for _, x := range p.Folder.Differs {
		ds = append(ds, x.Path)
	}
	return "違う：" + strings.Join(ds, ",") + "｜無い："
}

func choose(t *testing.T, d *rinfra.Device, c application.Choice) {
	t.Helper()
	if err := d.Engine.Choose("skills", c); err != nil {
		t.Fatal("選べません：", err)
	}
}

// newcomer は、files を同期している PC A と、mine がフォルダーにある、加わったばかりの PC C です。
func newcomer(t *testing.T, files, mine []string) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w := rinfra.NewWorld()
	a := w.AddDevice("PC-A", pass)
	put(a, F1, files...)
	a.AddFolder("skills", F1)
	w.Step(30 * time.Second)
	c := w.AddDevice("PC-C", pass)
	put(c, F1, mine...)
	shareFolder(t, w, c, F1)
	return w, a, c
}

// AC-0014-01：片方にしか無いファイルは合わせ、同じ中身なら何も尋ねない。
func TestAC_0014_01_Merge(t *testing.T) {
	w, a, c := newcomer(t, []string{"a.md", "a", "same.md", "s"}, []string{"b.md", "b", "same.md", "s"})
	all := []string{"a.md", "a", "b.md", "b", "same.md", "s"}
	took, ok := w.Until(2*time.Minute, func() bool { return same(a, F1, all...) && same(c, F1, all...) })
	w.Settle()
	t.Logf("実際: そろうまで=%s、選び待ち=%q/%q、通知=%s", took, asked(a), asked(c), notices(a, c))
	if !ok || asked(a)+asked(c) != "" || a.OverwriteNotices()+c.OverwriteNotices()+c.PendingNotices() != 0 {
		t.Fatal("合わさっていません")
	}
}

// AC-0014-02：実行権だけの違いでは尋ねず、付いている方に合わせる。
func TestAC_0014_02_MergeExec(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("PC-A", pass)
	put(a, F1, "run.sh", "echo")
	a.FS.Chmod(F1+"/run.sh", true)
	a.AddFolder("skills", F1)
	w.Step(30 * time.Second)
	c := w.AddDevice("PC-C", pass)
	put(c, F1, "run.sh", "echo")
	shareFolder(t, w, c, F1)
	took, ok := w.Until(time.Minute, func() bool { return c.FS.IsExec(F1 + "/run.sh") })
	w.Settle()
	t.Logf("実際: 付くまで=%s、PC A の実行権=%v、選び待ち=%q", took, a.FS.IsExec(F1+"/run.sh"), asked(c))
	if !ok || !a.FS.IsExec(F1+"/run.sh") || asked(c) != "" {
		t.Fatal("実行権が合っていません")
	}
}

// threeDiffer は AC-0014-03 の場面で、選び待ちになったところまで進めます。
func threeDiffer(t *testing.T) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w, a, c := newcomer(t, []string{"a.md", "a", "b.md", "b", "c.md", "c"}, []string{"a.md", "Ca", "b.md", "Cb", "d.md", "Cd"})
	w.Step(time.Minute)
	return w, a, c
}

func memberObjects(w *rinfra.World) string {
	var out []string
	for k, o := range w.Cloud.Objects() {
		if strings.HasPrefix(k, "m/") {
			out = append(out, fmt.Sprintf("%s=%x", k, o.Data))
		}
	}
	return fmt.Sprint(len(out))
}

// AC-0014-03：違うファイルがあれば 1 回にまとめて尋ね、選ぶまでどこも変えない。
func TestAC_0014_03_Pending(t *testing.T) {
	w, a, c := threeDiffer(t)
	t.Logf("実際: 一覧=%q、保管庫の中のファイル=%s、PC C の c.md は無い=%v、PC A の d.md は無い=%v", asked(c), memberObjects(w), c.Missing(F1+"/c.md"), a.Missing(F1+"/d.md"))
	if asked(c) != "違う：a.md,b.md｜無い：" || !same(c, F1, "a.md", "Ca", "b.md", "Cb", "d.md", "Cd") || !c.Missing(F1+"/c.md") ||
		!same(a, F1, "a.md", "a", "b.md", "b", "c.md", "c") || !a.Missing(F1+"/d.md") || memberObjects(w) != "3" {
		t.Fatal("選び待ちの間に変わったか、一覧が違います")
	}
}

// AC-0014-04：共有では消してあるものが残っていれば尋ねる（30 日を過ぎていても）。
func TestAC_0014_04_PendingDeleted(t *testing.T) {
	_, _, c := deletedLeft(t)
	p, _ := c.Pending("skills")
	var why []string
	if p.Folder != nil {
		for _, d := range p.Folder.Differs {
			why = append(why, fmt.Sprintf("%s(%s)", d.Path, d.Reason))
		}
	}
	t.Logf("実際: 一覧=%q、理由=%v", asked(c), why)
	if asked(c) != "違う：x.md,y.md｜無い：" {
		t.Fatal("消してあるものが一覧に出ていません")
	}
}

func deletedLeft(t *testing.T) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w := rinfra.NewWorld()
	a := w.AddDevice("PC-A", pass)
	put(a, F1, "x.md", "x", "y.md", "y", "k.md", "k")
	a.AddFolder("skills", F1)
	w.Step(time.Minute)
	erase(t, a, "y.md")
	w.Step(30 * 24 * time.Hour)
	erase(t, a, "x.md")
	w.Step(10 * 24 * time.Hour)
	c := w.AddDevice("PC-C", pass)
	put(c, F1, "x.md", "x", "y.md", "y")
	shareFolder(t, w, c, F1)
	w.Step(time.Minute)
	return w, a, c
}

// AC-0014-05：まだだれも送っていなければ、共有は選べず、選ぶまで送らない。
func TestAC_0014_05_PendingLocal(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("PC-A", pass)
	put(a, F1, "a.md", "1")
	put(a, F2, "a.md", "2")
	a.AddFolder("skills", F1, F2)
	w.Step(time.Minute)
	p, _ := a.Pending("skills")
	err := a.Engine.Choose("skills", application.Choice{Shared: true})
	t.Logf("実際: 一覧=%q、選び待ち=%+v、共有を選ぶ=%v、保管庫の中のファイル=%s", asked(a), p.Folder, err, memberObjects(w))
	if asked(a) != "違う：a.md｜無い：" || !p.Folder.NoShared || len(p.Folder.Locations) != 2 || err == nil || memberObjects(w) != "0" {
		t.Fatal("選び方が違うか、選ぶ前に送りました")
	}
}

// AC-0014-06：この PC の置き場所を選ぶ。
func TestAC_0014_06_ChooseLocal(t *testing.T) {
	w, a, c := threeDiffer(t)
	choose(t, c, application.Choice{Location: F1})
	all := []string{"a.md", "Ca", "b.md", "Cb", "c.md", "c", "d.md", "Cd"}
	took, ok := w.Until(4*time.Minute, func() bool { return same(a, F1, all...) && same(c, F1, all...) })
	w.Settle()
	t.Logf("実際: そろうまで=%s、戻せる版 a=%s b=%s", took, memberVersions(a, "a.md"), memberVersions(a, "b.md"))
	if !ok || !strings.Contains(memberVersions(a, "a.md"), ":PC-A") || !strings.Contains(memberVersions(a, "b.md"), ":PC-A") {
		t.Fatal("選んだとおりになっていません")
	}
}

// AC-0014-07：共有を選ぶ。
func TestAC_0014_07_ChooseShared(t *testing.T) {
	w, a, c := threeDiffer(t)
	before := w.Cloud.Objects()
	choose(t, c, application.Choice{Shared: true})
	all := []string{"a.md", "a", "b.md", "b", "c.md", "c", "d.md", "Cd"}
	took, ok := w.Until(4*time.Minute, func() bool { return same(a, F1, all...) && same(c, F1, all...) })
	w.Settle()
	kept := 0
	for k, o := range w.Cloud.Objects() {
		if b, was := before[k]; was && strings.HasPrefix(k, "m/") && string(b.Data) == string(o.Data) {
			kept++
		}
	}
	t.Logf("実際: そろうまで=%s、変わらない共有の版=%d、戻せる版 a=%s b=%s", took, kept, memberVersions(c, "a.md"), memberVersions(c, "b.md"))
	if !ok || kept != 3 || !strings.Contains(memberVersions(c, "a.md"), ":PC-C") || !strings.Contains(memberVersions(c, "b.md"), ":PC-C") {
		t.Fatal("選んだとおりになっていません")
	}
}

// AC-0014-08：共有で消してあるものを選ぶと、この PC からも消える。
func TestAC_0014_08_ChooseSharedDeleted(t *testing.T) {
	w, a, c := deletedLeft(t)
	choose(t, c, application.Choice{Shared: true})
	took, ok := w.Until(2*time.Minute, func() bool { return c.Missing(F1+"/x.md") && c.Missing(F1+"/y.md") })
	w.Step(time.Minute)
	t.Logf("実際: 消えるまで=%s、戻せる版 x=%s y=%s、PC A に無い=%v/%v", took, memberVersions(c, "x.md"), memberVersions(c, "y.md"), a.Missing(F1+"/x.md"), a.Missing(F1+"/y.md"))
	if !ok || !strings.Contains(memberVersions(c, "x.md"), ":PC-C") || !strings.Contains(memberVersions(c, "y.md"), ":PC-C") || !a.Missing(F1+"/x.md") || !a.Missing(F1+"/y.md") {
		t.Fatal("選んだとおりになっていません")
	}
}

// AC-0014-09：選んだ置き場所に無いファイルは、共有の中身にそろう。
func TestAC_0014_09_ChooseAbsent(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("PC-A", pass)
	put(a, F1, "a.md", "a", "b.md", "b")
	a.AddFolder("skills", F1)
	w.Step(30 * time.Second)
	c := w.AddDevice("PC-C", pass)
	put(c, F1, "a.md", "C1")
	put(c, F2, "b.md", "C2")
	shareFolder(t, w, c, F1)
	if err := c.SetLocation("skills", F2); err != nil {
		t.Fatal(err)
	}
	w.Step(time.Minute)
	was := asked(c)
	choose(t, c, application.Choice{Location: F1})
	all := []string{"a.md", "C1", "b.md", "b"}
	took, ok := w.Until(4*time.Minute, func() bool { return same(a, F1, all...) && same(c, F1, all...) && same(c, F2, all...) })
	w.Settle()
	t.Logf("実際: 一覧=%q、そろうまで=%s、b の戻せる版=%s", was, took, memberVersions(c, "b.md"))
	if !ok || !strings.Contains(memberVersions(c, "b.md"), ":PC-C") {
		t.Fatal("選んだとおりになっていません")
	}
}

// AC-0014-10：見せた後に共有が変わったら、見せ直す。
func TestAC_0014_10_Stale(t *testing.T) {
	w, a, c := threeDiffer(t)
	p, _ := c.Pending("skills")
	a.Write(F1+"/a.md", "a2")
	w.Step(time.Minute)
	err := c.Engine.Choose("skills", application.Choice{Location: F1, Token: p.Token})
	still := asked(c)
	p, _ = c.Pending("skills")
	again := c.Engine.Choose("skills", application.Choice{Location: F1, Token: p.Token})
	_, ok := w.Until(4*time.Minute, func() bool { return a.Has(F1+"/a.md", "Ca") })
	t.Logf("実際: 1 回目=%v（見せ直す=%v）、残る一覧=%q、2 回目=%v、届いた=%v", err, application.IsStale(err), still, again, ok)
	if !application.IsStale(err) || still == "" || again != nil || !ok {
		t.Fatal("見せ直しになっていません")
	}
}

// AC-0014-11：当てはめる途中で止まっても、もう一度選ばせない。
func TestAC_0014_11_ApplyResume(t *testing.T) {
	var files, mine, want []string
	for i := range 10 {
		n := fmt.Sprintf("%d.md", i)
		files, mine, want = append(files, n, "共有"), append(mine, n, "C"), append(want, n, "C")
	}
	w, a, c := newcomer(t, files, mine)
	w.Step(time.Minute)
	sent := 0
	c.Trouble.PutErr = func(key string) error {
		if strings.HasPrefix(key, "m/") {
			if sent++; sent > 4 {
				return domain.ErrOffline
			}
		}
		return nil
	}
	choose(t, c, application.Choice{Location: F1})
	w.Step(5 * time.Second)
	c.Stopped = true
	w.Step(time.Minute)
	n := 0
	for i := range 10 {
		if a.Has(fmt.Sprintf("%s/%d.md", F1, i), "C") {
			n++
		}
	}
	c.Trouble.PutErr = nil
	c = w.Restart(c)
	c.Stopped = false
	asks := ""
	took, ok := w.Until(4*time.Minute, func() bool { asks += asked(c); return same(a, F1, want...) })
	t.Logf("実際: 止まるまでに届いた数=%d、残りが届くまで=%s、動かした後の選び待ち=%q", n, took, asks)
	if n != 4 || !ok || asks != "" {
		t.Fatal("続きから当てはまっていません")
	}
}

// rejoined は AC-0014-12 の場面で、PC B を加え直して選び待ちになったところまで進めます。
func rejoined(t *testing.T) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b")
	if err := b.Engine.Leave(false); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	b.Remove(F1 + "/a.md")
	b.Write(F1+"/b.md", "Bb")
	w.Step(time.Minute)
	if err := b.Join(); err != nil {
		t.Fatal(err)
	}
	w.Step(time.Minute)
	return w, a, b
}

// AC-0014-12：やめている間に無くなったファイルは尋ねず、違うファイルを選んだ後に、共有の中身を写す。
func TestAC_0014_12_Missing(t *testing.T) {
	w, a, b := rejoined(t)
	was, kept := asked(b), b.Missing(F1+"/a.md") && a.Has(F1+"/a.md", "a") && b.Has(F1+"/b.md", "Bb")
	choose(t, b, application.Choice{Location: F1})
	took, ok := w.Until(2*time.Minute, func() bool {
		return b.Has(F1+"/a.md", "a") && a.Has(F1+"/b.md", "Bb") && b.Has(F1+"/b.md", "Bb")
	})
	t.Logf("実際: 一覧=%q、選ぶまで変わらない=%v、選んでからそろうまで=%s、PC A の a.md=%q", was, kept, took, mustRead(a, F1+"/a.md"))
	if was != "違う：b.md｜無い：" || !kept || !ok || !a.Has(F1+"/a.md", "a") {
		t.Fatal("無くなっていたファイルの扱いが違います")
	}
}

// AC-0014-13：やめている間に無くなったファイルは、選ばせずに共有の中身を写し、消した印は置かない。
func TestAC_0014_13_MissingRestore(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b")
	if err := b.Engine.Leave(false); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	b.Remove(F1 + "/a.md")
	w.Step(time.Minute)
	if err := b.Join(); err != nil {
		t.Fatal(err)
	}
	pending := false
	took, ok := w.Until(2*time.Minute, func() bool {
		pending = pending || b.IsPending("skills")
		return b.Has(F1+"/a.md", "a")
	})
	w.Settle()
	t.Logf("実際: 選び待ち=%v、写るまで=%s、PC A の a.md=%q、消した印=%d", pending, took, mustRead(a, F1+"/a.md"), erasedMembers(w))
	if pending || !ok || !a.Has(F1+"/a.md", "a") || erasedMembers(w) != 0 {
		t.Fatal("無くなっていたファイルを写していません")
	}
}

// AC-0014-14・AC-0014-15：読めないファイルは後回しにし、読めたときに違えば尋ねる。同じなら尋ねない。
func TestAC_0014_14_15_Later(t *testing.T) {
	for _, body := range []string{"Ca", "a"} {
		w := rinfra.NewWorld()
		a := w.AddDevice("PC-A", pass)
		put(a, F1, "a.md", "a", "b.md", "b")
		a.AddFolder("skills", F1)
		w.Step(30 * time.Second)
		c := w.AddDevice("PC-C", pass)
		c.Tolerant = true
		put(c, F1, "a.md", body)
		c.FS.Busy[F1+"/a.md"] = true
		shareFolder(t, w, c, F1)
		_, got := w.Until(2*time.Minute, func() bool { return c.Has(F1+"/b.md", "b") })
		early := asked(c)
		delete(c.FS.Busy, F1+"/a.md")
		took, ok := w.Until(time.Minute, func() bool { return asked(c) != "" })
		t.Logf("実際: PC C の中身=%q：b.md が先に写った=%v（そのときの選び待ち=%q）、選び待ちまで=%s（%v）、一覧=%q", body, got, early, took, ok, asked(c))
		if !got || early != "" || ok != (body == "Ca") || !a.Has(F1+"/a.md", "a") {
			t.Fatal("後回しの扱いが違います")
		}
	}
}

// AC-0014-17：消した印ももう無いほど長く止まっていた PC に残っていたファイルは、尋ねる。
func TestAC_0014_17_LongDeleted(t *testing.T) {
	w, a, b := folderPair(t, "x.md", "x", "y.md", "y", "k.md", "k")
	b.Stopped = true
	w.Step(5 * 24 * time.Hour)
	erase(t, a, "x.md", "y.md")
	w.Step(35 * 24 * time.Hour)
	b.Stopped = false
	took, ok := w.Until(2*time.Minute, func() bool { return asked(b) != "" })
	w.Step(time.Minute)
	t.Logf("実際: 選び待ちまで=%s、一覧=%q、保管庫の中のファイル=%s、PC A に無い=%v", took, asked(b), memberObjects(w), a.Missing(F1+"/x.md"))
	if !ok || asked(b) != "違う：x.md,y.md｜無い：" || !a.Missing(F1+"/x.md") || !a.Missing(F1+"/y.md") {
		t.Fatal("消したファイルが戻ったか、一覧に出ていません")
	}
}

// AC-0014-25：選び待ちの間に rm で消したファイルは、消したとはみなさず、選んだ後に元の中身で作り直す。
func TestAC_0014_25_PendingAbsent(t *testing.T) {
	w, a, c := newcomer(t, []string{"a.md", "a", "c.md", "c"}, []string{"a.md", "Ca", "c.md", "c"})
	w.Step(time.Minute)
	was := asked(c)
	c.Remove(F1 + "/c.md")
	w.Step(time.Minute)
	waited := c.Missing(F1+"/c.md") && a.Has(F1+"/c.md", "c")
	choose(t, c, application.Choice{Shared: true})
	took, ok := w.Until(time.Minute, func() bool { return c.Has(F1+"/c.md", "c") })
	w.Settle()
	t.Logf("実際: 一覧=%q、選ぶまで作り直さず PC A に残った=%v、作り直すまで=%s（%v）、PC A の c.md=%q、消した印=%d", was, waited, took, ok, mustRead(a, F1+"/c.md"), erasedMembers(w))
	if was != "違う：a.md｜無い：" || !waited || !ok || !a.Has(F1+"/c.md", "c") || erasedMembers(w) != 0 {
		t.Fatal("選び待ちの間に無くなったファイルの扱いが違います")
	}
}

// AC-0014-26：まだだれも送っていないとき、選んだ置き場所に無いファイルは、いちばん新しい中身にそろう。
func TestAC_0014_26_ChooseAbsentLocal(t *testing.T) {
	const F3 = "/home/u/skills3"
	w := rinfra.NewWorld()
	a := w.AddDevice("PC-A", pass)
	put(a, F1, "a.md", "1a")
	goTo(w, 10, 0)
	put(a, F2, "a.md", "2a", "b.md", "2b")
	goTo(w, 10, 5)
	put(a, F3, "b.md", "3b")
	w.Step(time.Minute)
	a.AddFolder("skills", F1, F2, F3)
	w.Step(time.Minute)
	was := asked(a)
	choose(t, a, application.Choice{Location: F1})
	all := []string{"a.md", "1a", "b.md", "3b"}
	took, ok := w.Until(2*time.Minute, func() bool {
		return same(a, F1, all...) && same(a, F2, all...) && same(a, F3, all...) && memberObjects(w) == "2"
	})
	w.Settle()
	t.Logf("実際: 一覧=%q、そろうまで=%s、戻せる版 a=%s b=%s", was, took, memberVersions(a, "a.md"), memberVersions(a, "b.md"))
	if !ok || memberVersions(a, "a.md") == "" || memberVersions(a, "b.md") == "" {
		t.Fatal("選んだとおりになっていません")
	}
}
