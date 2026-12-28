package infrastructure_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

const EXT = "/mnt/ext/skills" // 外付けドライブの上の置き場所

// drivePair は、外付けドライブの上の EXT（unknown なら見分けられない）と PC B が files を同期している場です。
func drivePair(t *testing.T, unknown bool, files ...string) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	a.FS.Drives[EXT], a.FS.NoDrive[EXT] = "ext", unknown
	put(a, EXT, files...)
	a.AddFolder("skills", EXT)
	shareFolder(t, w, b, F1)
	if _, ok := w.Until(5*time.Minute, func() bool { return same(b, F1, files...) }); !ok {
		t.Fatalf("用意：そろいません。PC A：%+v PC B：%+v", a.Folder("skills"), b.Folder("skills"))
	}
	w.Settle()
	return w, a, b
}

// unplug は、ドライブが外れたことを表します。gone なら置き場所ごと無くなり、そうでなければ空のフォルダーが残ります。
func unplug(d *rinfra.Device, gone bool) {
	d.FS.RenameAll(EXT, "/unplugged")
	d.FS.Drives[EXT] = "home"
	if !gone {
		d.FS.Mkdir(EXT)
	}
}

func plug(d *rinfra.Device) {
	d.FS.RemoveAll(EXT)
	d.FS.RenameAll("/unplugged", EXT)
	d.FS.Drives[EXT] = "ext"
}

func lines(d *rinfra.Device) string {
	out, _ := d.Folder("skills").Lines(false)
	return strings.Join(out, "\n")
}

var three = []string{"a.md", "a", "b.md", "b", "x/c.md", "c"}

// AC-0015-01：ドライブが外れても、ほかでは消えない。外れた場所には書かない。
func TestAC_0015_01_Unmount(t *testing.T) {
	for _, gone := range []bool{false, true} {
		w, a, b := drivePair(t, false, three...)
		a.FS.Mkdir(F2)
		if err := a.SetLocation("skills", F2); err != nil {
			t.Fatal(err)
		}
		w.Until(2*time.Minute, func() bool { return same(a, F2, three...) })
		w.Settle()
		unplug(a, gone)
		w.Step(3 * time.Minute)
		b.Write(F1+"/a.md", "a2")
		_, ok := w.Until(time.Minute, func() bool { return a.Has(F2+"/a.md", "a2") })
		w.Step(time.Minute)
		names, _ := a.FS.List(EXT)
		t.Logf("実際: 場所ごと無い=%v：L2 に写った=%v、PC B=%v、L1 の中=%v（フォルダー=%v）、状態=%q", gone, ok, same(b, F1, "a.md", "a2", "b.md", "b", "x/c.md", "c"), names, a.FS.HasDir(EXT), lines(a))
		if !ok || !same(b, F1, "a.md", "a2", "b.md", "b", "x/c.md", "c") || !same(a, F2, "a.md", "a2", "b.md", "b", "x/c.md", "c") || len(names) != 0 || gone && a.FS.HasDir(EXT) {
			t.Fatal("ドライブが外れたときの扱いが違います")
		}
	}
}

// AC-0015-02：並べ始めた後に外れても、消した印を置かない。
func TestAC_0015_02_UnmountMidway(t *testing.T) {
	w, a, b := drivePair(t, false, three...)
	before := memberState(w)
	a.FS.RemoveAll(EXT)
	a.FS.Mkdir(EXT)
	start := 0
	a.FS.OnDrive = func(root string, call int) { // 並べる間は同じドライブで、送る直前に確かめたときだけ外れている
		if root != EXT {
			return
		}
		if start++; start == 5 {
			a.FS.Drives[EXT] = "home"
		}
	}
	w.Step(5 * time.Minute)
	erased := 0
	for k, o := range w.Cloud.Objects() {
		if strings.HasPrefix(k, "m/") && len(o.Tags) > 0 {
			erased++
		}
	}
	t.Logf("実際: 識別を取った回数=%d、消した印=%d、PC B の 3 つ=%v、保管庫=%s→%s", start, erased, same(b, F1, three...), before, memberState(w))
	if erased != 0 || !same(b, F1, three...) {
		t.Fatal("消したことになりました")
	}
}

// AC-0015-03：つなぎ直すと、外れていた間の変更を取り込む。
func TestAC_0015_03_Back(t *testing.T) {
	w, a, b := drivePair(t, false, three...)
	unplug(a, false)
	w.Step(time.Minute)
	b.Write(F1+"/a.md", "a2")
	b.Remove(F1 + "/b.md")
	w.Step(time.Minute)
	told := lines(a)
	a = w.Restart(a)
	w.Step(time.Minute)
	plug(a)
	took, ok := w.Until(2*time.Minute, func() bool { return a.Has(EXT+"/a.md", "a2") && a.Missing(EXT+"/b.md") })
	w.Settle()
	t.Logf("実際: そろうまで=%s、選び待ち=%q、外れている間の状態=%q、戻した後=%q", took, asked(a), told, lines(a))
	if !ok || asked(a) != "" || !strings.Contains(told, "外れている") || strings.Contains(lines(a), "外れている") {
		t.Fatal("つなぎ直した後の扱いが違います")
	}
}

// AC-0015-04：違うドライブには書かず、指定し直したら選ばせる。
func TestAC_0015_04_OtherDrive(t *testing.T) {
	w, a, b := drivePair(t, false, three...)
	unplug(a, false)
	w.Step(time.Minute)
	a.FS.Drives[EXT] = "other"
	a.Write(EXT+"/a.md", "別のドライブ")
	w.Step(time.Minute)
	names, _ := a.FS.List(EXT)
	kept := a.Has(EXT+"/a.md", "別のドライブ") && len(names) == 1 && same(b, F1, three...)
	if _, err := a.List.UnsetLocation("skills", EXT); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	if err := a.SetLocation("skills", EXT); err != nil {
		t.Fatal(err)
	}
	w.Step(time.Minute)
	t.Logf("実際: 指定し直すまで変わらない=%v、一覧=%q", kept, asked(a))
	if !kept || asked(a) != "違う：a.md｜無い：" || !b.Has(F1+"/a.md", "a") {
		t.Fatal("違うドライブの扱いが違います")
	}
}

// AC-0015-05：ドライブがつながったままフォルダーを消したら、ほかでも消える。
func TestAC_0015_05_Deleted(t *testing.T) {
	w, a, b := drivePair(t, false, three...)
	a.FS.RemoveAll(EXT)
	took, ok := w.Until(3*time.Minute, func() bool {
		return b.Missing(F1+"/a.md") && b.Missing(F1+"/b.md") && b.Missing(F1+"/x/c.md")
	})
	w.Settle()
	vs := memberVersions(b, "a.md") + memberVersions(b, "b.md") + memberVersions(b, "x/c.md")
	t.Logf("実際: 消えるまで=%s、戻せる版=%s", took, vs)
	if !ok || strings.Count(vs, string(domain.BeforeDelete)) != 3 {
		t.Fatal("消したことが届いていません")
	}
}

// AC-0015-06：読めないだけなら、消したとはみなさない。
func TestAC_0015_06_CannotRead(t *testing.T) {
	for _, how := range []string{"権限", "読み取りの誤り"} {
		w, a, b := drivePair(t, false, three...)
		a.Tolerant = true
		if how == "権限" {
			a.FS.Denied[EXT] = true
		} else {
			a.FS.WalkErr[EXT] = errors.New("入出力の誤り")
		}
		w.Step(3 * time.Minute)
		t.Logf("実際: %s：PC B の 3 つ=%v、状態=%q", how, same(b, F1, three...), lines(a))
		if !same(b, F1, three...) || !strings.Contains(lines(a), "読めない") {
			t.Fatal("読めないときの扱いが違います")
		}
	}
}

// AC-0015-07：加え直したときに外れていても、無くなっていたファイルとして尋ねない。
func TestAC_0015_07_Rejoin(t *testing.T) {
	w, a, b := drivePair(t, false, three...)
	if err := a.Engine.Leave(false); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	unplug(a, false)
	if err := a.Join(); err != nil {
		t.Fatal(err)
	}
	w.Step(time.Minute)
	first, told := asked(a), lines(a)
	b.Write(F1+"/new.md", "新")
	plug(a)
	took, ok := w.Until(2*time.Minute, func() bool { return a.Has(EXT+"/new.md", "新") })
	t.Logf("実際: 外れている間の選び待ち=%q、状態=%q、つないで合うまで=%s", first, told, took)
	if first != "" || !strings.Contains(told, "外れている") || !ok || !same(b, F1, three...) {
		t.Fatal("加え直したときの扱いが違います")
	}
}

// AC-0015-08・AC-0015-09：見分けられない置き場所で消しても、ほかでは消えず、書き戻さない。書き換えと追加は届く。
func TestAC_0015_08_09_Unknown(t *testing.T) {
	w, a, b := drivePair(t, true, "a.md", "a", "b.md", "b", "c.md", "c", "d.md", "d")
	a.Remove(EXT + "/a.md")
	a.Write(EXT+"/b.md", "b2")
	a.Write(EXT+"/e.md", "e")
	b.Remove(F1 + "/d.md")
	_, ok := w.Until(3*time.Minute, func() bool { return same(b, F1, "b.md", "b2", "e.md", "e") && a.Missing(EXT+"/d.md") })
	w.Step(3 * time.Minute)
	kept, gone := b.Has(F1+"/a.md", "a"), a.Missing(EXT+"/a.md")
	b.Write(F1+"/a.md", "a2")
	took, back := w.Until(time.Minute, func() bool { return a.Has(EXT+"/a.md", "a2") })
	t.Logf("実際: 届いた=%v、PC B の a.md が残った=%v、L1 では無いまま=%v、書き換えると写るまで=%s（%v）", ok, kept, gone, took, back)
	if !ok || !kept || !gone || !back {
		t.Fatal("見分けられない置き場所の扱いが違います")
	}
}

// AC-0015-10：見分けられない置き場所のファイルがすべて見えなくなったら、書くのも止める。
func TestAC_0015_10_AllGone(t *testing.T) {
	w, a, b := drivePair(t, true, "a.md", "a", "b.md", "b")
	unplug(a, false)
	w.Step(time.Minute)
	b.Write(F1+"/a.md", "a2")
	w.Step(2 * time.Minute)
	names, _ := a.FS.List(EXT)
	told := lines(a)
	a.Write(EXT+"/b.md", "b")
	took, ok := w.Until(time.Minute, func() bool { return a.Has(EXT+"/a.md", "a2") })
	t.Logf("実際: 見えない間の L1=%v、PC B=%v、状態=%q、戻ってから写るまで=%s（%v）", names, same(b, F1, "a.md", "a2", "b.md", "b"), told, took, ok)
	if len(names) != 0 || !same(b, F1, "a.md", "a2", "b.md", "b") || !strings.Contains(told, "書き込みを止めて") || !ok {
		t.Fatal("すべて見えなくなったときの扱いが違います")
	}
}

// AC-0015-11：見分けられない空の置き場所でも、初めは受け取る。
func TestAC_0015_11_EmptyStart(t *testing.T) {
	w, a, _ := folderPair(t, "a.md", "a")
	c := w.AddDevice("PC-C", pass)
	c.FS.NoDrive[EXT] = true
	shareFolder(t, w, c, EXT)
	took, ok := w.Until(time.Minute, func() bool { return c.Has(EXT+"/a.md", "a") })
	t.Logf("実際: 写るまで=%s、PC A=%v", took, a.Has(F1+"/a.md", "a"))
	if !ok {
		t.Fatal("写っていません")
	}
}

// AC-0015-12：ほかの PC が消してすべて無くなったときは、書くのを止めない。
func TestAC_0015_12_AllDeleted(t *testing.T) {
	w, a, b := drivePair(t, true, "a.md", "a")
	b.Remove(F1 + "/a.md")
	_, gone := w.Until(time.Minute, func() bool { return a.Missing(EXT + "/a.md") })
	w.Step(time.Minute)
	told := lines(a)
	b.Write(F1+"/b.md", "b")
	took, ok := w.Until(time.Minute, func() bool { return a.Has(EXT+"/b.md", "b") })
	t.Logf("実際: 消えた=%v、状態=%q、b.md が写るまで=%s（%v）", gone, told, took, ok)
	if !gone || strings.Contains(told, "書き込みを止めて") || !ok {
		t.Fatal("書くのを止めてしまいました")
	}
}

// AC-0015-17：見分けられない置き場所では、加え直しても、無くなっていたファイルとして尋ねず、書き戻さない。
func TestAC_0015_17_RejoinUnknown(t *testing.T) {
	w, a, b := drivePair(t, true, "a.md", "a", "b.md", "b")
	if err := a.Engine.Leave(false); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	a.Remove(EXT + "/a.md")
	if err := a.Join(); err != nil {
		t.Fatal(err)
	}
	w.Step(3 * time.Minute)
	t.Logf("実際: 選び待ち=%q、L1 の a.md は無い=%v、PC B の a.md=%v", asked(a), a.Missing(EXT+"/a.md"), b.Has(F1+"/a.md", "a"))
	if asked(a) != "" || !a.Missing(EXT+"/a.md") || !b.Has(F1+"/a.md", "a") {
		t.Fatal("加え直したときの扱いが違います")
	}
}

// AC-0015-18：見分けられない置き場所が、見分けられる空のフォルダーに変わったら、外れたとみなす。
func TestAC_0015_18_UnknownFalls(t *testing.T) {
	w, a, b := drivePair(t, true, "a.md", "a", "b.md", "b")
	unplug(a, false)
	delete(a.FS.NoDrive, EXT)
	w.Step(time.Minute)
	b.Write(F1+"/a.md", "a2")
	w.Step(2 * time.Minute)
	names, _ := a.FS.List(EXT)
	told, kept := lines(a), same(b, F1, "a.md", "a2", "b.md", "b")
	plug(a)
	a.FS.NoDrive[EXT] = true
	took, ok := w.Until(time.Minute, func() bool { return a.Has(EXT+"/a.md", "a2") })
	t.Logf("実際: 変わっている間の L1=%v、PC B=%v、状態=%q、戻ってから写るまで=%s（%v）", names, kept, told, took, ok)
	if len(names) != 0 || !kept || !strings.Contains(told, "外れている") || !ok {
		t.Fatal("外れたときの扱いが違います")
	}
}

// AC-0015-19：書くのを止めた置き場所は、指定し直すと、また受け取る。
func TestAC_0015_19_AllGoneReset(t *testing.T) {
	w, a, b := drivePair(t, true, "a.md", "a", "b.md", "b")
	a.Remove(EXT + "/a.md")
	a.Remove(EXT + "/b.md")
	w.Step(time.Minute)
	told := lines(a)
	if _, err := a.List.UnsetLocation("skills", EXT); err != nil {
		t.Fatal(err)
	}
	if err := a.SetLocation("skills", EXT); err != nil {
		t.Fatal(err)
	}
	took, ok := w.Until(2*time.Minute, func() bool { return same(a, EXT, "a.md", "a", "b.md", "b") })
	t.Logf("実際: 前の状態=%q、写るまで=%s（%v）、後の状態=%q、PC B=%v", told, took, ok, lines(a), same(b, F1, "a.md", "a", "b.md", "b"))
	if !strings.Contains(told, "書き込みを止めて") || !ok || strings.Contains(lines(a), "書き込みを止めて") {
		t.Fatal("指定し直した後の扱いが違います")
	}
}
