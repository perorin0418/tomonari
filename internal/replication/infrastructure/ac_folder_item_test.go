package infrastructure_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"
)

// itemOf は、一覧での項目です。無ければ State は空です。
func itemOf(t *testing.T, d *rinfra.Device, name string) (state ssdomain.EntryState, kind ssdomain.ItemKind) {
	t.Helper()
	items, _, err := d.List.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if string(it.Name) == name {
			return it.State, it.Kind
		}
	}
	return "", ""
}

func listed(t *testing.T, d *rinfra.Device) bool {
	t.Helper()
	s, _ := itemOf(t, d, "skills")
	return s == ssdomain.Listed
}

// folderObjects は、保管庫に残っている、中のファイルに関わるもの（版・残した版・配った印・最初の分の印）の数です。
func folderObjects(w *rinfra.World) map[string]int {
	out := map[string]int{}
	for k := range w.Cloud.Objects() {
		head, _, _ := strings.Cut(k, "/")
		if strings.Count(k, "/") > 1 && head != "x" || head == "i" {
			out[head]++
		}
	}
	return out
}

func removeItem(t *testing.T, d *rinfra.Device, name string) {
	t.Helper()
	if _, err := d.List.Remove(name); err != nil {
		t.Fatal("外せません：", err)
	}
}

// AC-0011-08：まだ無い置き場所を指定すると、作られて中のファイルが置かれる。
func TestAC_0011_08_Location(t *testing.T) {
	const P = "/home/u/new/deep/skills"
	w, _, b := folderPair(t, "x/a.md", "中身\r\n\x00")
	if err := b.SetLocation("skills", P); err != nil {
		t.Fatal(err)
	}
	took, ok := w.Until(time.Minute, func() bool { return b.Has(P+"/x/a.md", "中身\r\n\x00") })
	t.Logf("実際: 置かれるまで=%s（%v）、中身=%q", took, ok, mustRead(b, P+"/x/a.md"))
	if !ok {
		t.Fatal("置かれていません")
	}
}

// AC-0011-16：外すと、保管庫の中のファイルに関わるものが消え、手元は変わらない。
func TestAC_0011_16_Remove(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b", "x/c.md", "c", "old.md", "o")
	a.Remove(F1 + "/old.md")
	w.Until(time.Minute, func() bool { return b.Missing(F1 + "/old.md") })
	w.Settle()
	before := folderObjects(w)
	removeItem(t, a, "skills")
	took, ok := w.Until(4*time.Minute, func() bool { return len(folderObjects(w)) == 0 })
	t.Logf("実際: 外す前=%v、消えるまで=%s、後=%v、手元 A=%v B=%v", before, took, folderObjects(w), same(a, F1, three...), same(b, F1, three...))
	if before["m"] == 0 || !ok || !same(a, F1, three...) || !same(b, F1, three...) {
		t.Fatal("外したときの扱いが違います")
	}
}

// removedAt は、PC B が切れている間に、10:00 に PC A が外し、edit に PC B が書き換え、10:10 につないだ場です。
func removedAt(t *testing.T, minutes int) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w, a, b := folderPair(t, three...)
	b.Offline()
	if minutes < 60 {
		goTo(w, 9, minutes)
		b.Write(F1+"/a.md", "B の a")
	}
	goTo(w, 10, 0)
	removeItem(t, a, "skills")
	if minutes >= 60 {
		goTo(w, 10, minutes-60)
		b.Write(F1+"/a.md", "B の a")
	}
	goTo(w, 10, 10)
	b.Online()
	return w, a, b
}

// AC-0011-17：外した後の書き換えは、外したことに勝つ。
func TestAC_0011_17_RemoveLoses(t *testing.T) {
	w, a, b := removedAt(t, 65)
	took, ok := w.Until(4*time.Minute, func() bool { return listed(t, a) && listed(t, b) && a.Has(F1+"/a.md", "B の a") })
	b.Write(F1+"/b.md", "b2")
	a.Write(F1+"/x/c.md", "c2")
	_, rest := w.Until(time.Minute, func() bool { return a.Has(F1+"/b.md", "b2") && b.Has(F1+"/x/c.md", "c2") })
	t.Logf("実際: 戻って届くまで=%s（%v）、ほかの 2 つも同期=%v、選び待ち=%v/%v", took, ok, rest, a.IsPending("skills"), b.IsPending("skills"))
	if !ok || !rest {
		t.Fatal("一覧に戻っていないか、届いていません")
	}
}

// AC-0011-18：外す前の書き換えは、外したことに負ける。
func TestAC_0011_18_RemoveWins(t *testing.T) {
	w, a, b := removedAt(t, 55)
	w.Step(2 * time.Minute)
	w.Step(2 * time.Minute)
	t.Logf("実際: 一覧にある=%v/%v、PC B の a.md=%q、PC A の a.md=%q、保管庫=%v", listed(t, a), listed(t, b), mustRead(b, F1+"/a.md"), mustRead(a, F1+"/a.md"), folderObjects(w))
	if listed(t, a) || listed(t, b) || !b.Has(F1+"/a.md", "B の a") || !a.Has(F1+"/a.md", "a") || len(folderObjects(w)) != 0 {
		t.Fatal("外したままになっていません")
	}
}

// AC-0011-19：除外を送り終えていなくても、外した記載は待たずに届く。
func TestAC_0011_19_RemoveAfterExclude(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a")
	a.Tolerant = true
	a.Trouble.PutErr = func(k string) error {
		if strings.HasPrefix(k, "x/") {
			return errors.New("一時的な誤り")
		}
		return nil
	}
	if _, err := a.List.AddExcludes("skills", "*.log"); err != nil {
		t.Fatal(err)
	}
	w.Step(10 * time.Second)
	removeItem(t, a, "skills")
	took, ok := w.Until(time.Minute, func() bool { return !listed(t, b) })
	t.Logf("実際: PC B の一覧から外れるまで=%s（%v）", took, ok)
	if !ok {
		t.Fatal("待ってしまいました")
	}
}

// failExcludes は、除外の記載の読み取りを、fail が真の間、失敗させます。
func failExcludes(d *rinfra.Device, fail func() bool) {
	d.Tolerant = true
	d.Trouble.GetErr = func(k string) error {
		if strings.HasPrefix(k, "x/") && fail() {
			return errors.New("一時的な誤り")
		}
		return nil
	}
}

// AC-0011-20：置き場所の無い PC では、除外を読めなくても、一覧から外れる。
func TestAC_0011_20_NoLocation(t *testing.T) {
	w, a, _ := folderPair(t, "a.md", "a")
	c := w.AddDevice("PC-C", pass)
	w.Until(time.Minute, func() bool { return listed(t, c) })
	was := listed(t, c)
	failExcludes(c, func() bool { return true })
	removeItem(t, a, "skills")
	took, ok := w.Until(time.Minute, func() bool { return !listed(t, c) })
	t.Logf("実際: 前は一覧にある=%v、外れるまで=%s（%v）", was, took, ok)
	if !was || !ok {
		t.Fatal("外れていません")
	}
}

// AC-0011-21：除外を読めない間は 1 分まで待ち、その間も同じ PC の中は写す。過ぎたら状態に出して、外れる。
func TestAC_0011_21_WaitThenGo(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a")
	b.FS.Mkdir(F2)
	if err := b.SetLocation("skills", F2); err != nil {
		t.Fatal(err)
	}
	w.Until(time.Minute, func() bool { return b.Has(F2+"/a.md", "a") })
	goTo(w, 9, 50)
	b.Write(F1+"/a.md", "a2")
	goTo(w, 10, 0)
	failExcludes(b, func() bool { return true })
	removeItem(t, a, "skills")
	w.Step(30 * time.Second)
	before, sent := memberObjects(w), watchSends(b)
	_ = b.FS.WriteAt(F1+"/a.md", []byte("a3"), w.Clock.Now().Add(-5*time.Minute-30*time.Second))
	w.Step(20 * time.Second)
	still, wrote, quiet := listed(t, b), b.Has(F2+"/a.md", "a3"), sent("a3") == 0 && memberObjects(w) == before
	told := ""
	took, ok := w.Until(2*time.Minute, func() bool {
		if s := lines(b); strings.Contains(s, "読み出せない") {
			told = s
		}
		return !listed(t, b)
	})
	t.Logf("実際: 50 秒後：一覧にある=%v、L2 に写った=%v、保管庫に無い=%v（%s）、外れるまで=さらに %s（%v）、状態=%q", still, wrote, quiet, before, took, ok, told)
	if !still || !wrote || !quiet || !ok || told == "" {
		t.Fatal("待ち方が違います")
	}
}

// AC-0011-22：つないだ直後に除外を読めなくても、外した後の書き換えは負けない。
func TestAC_0011_22_WaitEditWins(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a")
	b.Offline()
	goTo(w, 10, 0)
	removeItem(t, a, "skills")
	goTo(w, 10, 5)
	b.Write(F1+"/a.md", "B の a")
	w.Settle()
	n := 0
	failExcludes(b, func() bool { n++; return n == 1 })
	b.Online()
	took, ok := w.Until(2*time.Minute, func() bool { return listed(t, a) && listed(t, b) && a.Has(F1+"/a.md", "B の a") })
	t.Logf("実際: 失敗=%v、戻って届くまで=%s（%v）", n > 0, took, ok)
	if n == 0 || !ok {
		t.Fatal("書き換えが負けました")
	}
}

// AC-0011-26：除外を読めない間が続いても、書き換えは負けず、読めてから届く。
func TestAC_0011_26_WaitFailsEditWins(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a")
	b.Offline()
	goTo(w, 10, 0)
	removeItem(t, a, "skills")
	goTo(w, 10, 5)
	b.Write(F1+"/a.md", "B の a")
	w.Settle()
	fail := true
	failExcludes(b, func() bool { return fail })
	b.Online()
	w.Step(90 * time.Second)
	w.Step(90 * time.Second)
	back, notYet, told := listed(t, a) && listed(t, b), a.Has(F1+"/a.md", "a"), lines(b)
	fail = false
	took, ok := w.Until(time.Minute, func() bool { return a.Has(F1+"/a.md", "B の a") })
	t.Logf("実際: 3 分後：一覧に戻った=%v（状態 %q）、まだ送られていない=%v、読めてから届くまで=%s（%v）", back, told, notYet, took, ok)
	if !back || !notYet || !ok {
		t.Fatal("外したことに負けたか、早く送りました")
	}
}

// AC-0011-27：同じ名前を別の種類で足したら、後の方が勝つ。負けた種類のものは保管庫から消え、手元は変わらない。
func TestAC_0011_27_ConflictFolderLoses(t *testing.T) {
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	b.Offline()
	put(a, F1, "a.md", "a", "b.md", "b")
	a.AddFolder("a", F1)
	w.Step(time.Minute)
	sent := folderObjects(w)
	b.Write("/home/u/a.txt", "ファイル")
	b.AddItem("a", "/home/u/a.txt")
	w.Settle()
	b.Online()
	took, ok := w.Until(3*time.Minute, func() bool {
		_, ka := itemOf(t, a, "a")
		_, kb := itemOf(t, b, "a")
		return ka == ssdomain.FileItem && kb == ssdomain.FileItem && len(folderObjects(w)) == 0
	})
	_, ka := itemOf(t, a, "a")
	_, kb := itemOf(t, b, "a")
	t.Logf("実際: 送り終えたもの=%v、そろうまで=%s（%v）、種類=%s/%s、残り=%v、PC A の手元=%v", sent, took, ok, ka, kb, folderObjects(w), same(a, F1, "a.md", "a", "b.md", "b"))
	if sent["m"] != 2 || !ok || !same(a, F1, "a.md", "a", "b.md", "b") {
		t.Fatal("種類のぶつかりの扱いが違います")
	}
}

// AC-0011-23：前の版が書いたファイルの項目の記載と保管庫は、この版で動かしても変わらない。
func TestAC_0011_23_EntrySame(t *testing.T) {
	w := rinfra.NewWorld()
	d := w.AddDevice("PC-A", pass)
	d.Write("/home/u/a.txt", "a")
	d.Write("/home/u/b.txt", "b")
	d.AddItem("a", "/home/u/a.txt")
	d.AddItem("b", "/home/u/b.txt")
	w.Step(time.Minute)
	removeItem(t, d, "b")
	w.Step(2 * time.Minute)
	w.Step(2 * time.Minute)
	files, _ := d.FS.List(rinfra.EntryDir)
	snap := func() (entries []string, vault map[string]string) {
		vault = map[string]string{}
		for _, f := range files {
			entries = append(entries, mustRead(d, rinfra.EntryPath(f)))
		}
		for k, o := range w.Cloud.Objects() {
			if !strings.HasPrefix(k, "d/") {
				vault[k] = o.Version
			}
		}
		return entries, vault
	}
	e1, v1 := snap()
	d = w.Restart(d)
	w.Step(90 * time.Second)
	w.Step(90 * time.Second)
	e2, v2 := snap()
	changed := 0
	for k := range v2 {
		if v1[k] != v2[k] {
			changed++
		}
	}
	t.Logf("実際: 記載=%q、同じ=%v、保管庫 %d 件のうち変わったもの=%d", e1, slices.Equal(e1, e2), len(v1), changed)
	for _, e := range e1 {
		if strings.Contains(e, "kind") {
			t.Fatal("ファイルの項目の記載に種類が書かれています：前の版と形が違います")
		}
	}
	if len(e1) != 2 || !slices.Equal(e1, e2) || changed != 0 || len(v1) != len(v2) {
		t.Fatal("変わりました")
	}
}
