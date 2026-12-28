package infrastructure_test

import (
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

const (
	F1 = "/home/u/skills"
	F2 = "/home/u/skills2"
)

// folderPair は、skills を同期している PC A と PC B です。files は、足すときに PC A にある中のファイル（パスと中身の組）です。
func folderPair(t *testing.T, files ...string) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", "correct horse battery"), w.AddDevice("PC-B", "correct horse battery")
	a.FS.Mkdir(F1)
	for i := 0; i+1 < len(files); i += 2 {
		a.Write(F1+"/"+files[i], files[i+1])
	}
	a.AddFolder("skills", F1)
	shareFolder(t, w, b, F1)
	if took, ok := w.Until(5*time.Minute, func() bool {
		for i := 0; i+1 < len(files); i += 2 {
			if !b.Has(F1+"/"+files[i], files[i+1]) {
				return false
			}
		}
		return a.Folder("skills").Left == 0
	}); !ok {
		t.Fatalf("用意：そろいません（%s）。PC A：%+v PC B：%+v", took, a.Folder("skills"), b.Folder("skills"))
	}
	w.Settle()
	return w, a, b
}

// shareFolder は、d の一覧に skills が出るのを待って、loc を置き場所に指定します。
func shareFolder(t *testing.T, w *rinfra.World, d *rinfra.Device, loc string) {
	t.Helper()
	if _, ok := w.Until(2*time.Minute, func() bool { return d.ItemState("skills") != "" }); !ok {
		t.Fatalf("%s の一覧に skills が出ません", d.Name)
	}
	d.FS.Mkdir(loc)
	if err := d.SetLocation("skills", loc); err != nil {
		t.Fatal(err)
	}
}

func skipsOf(d *rinfra.Device) string {
	var out []string
	for _, p := range d.Folder("skills").Places {
		for _, s := range p.Skipped {
			out = append(out, s.Path+"："+string(s.Reason))
		}
	}
	return strings.Join(out, "、")
}

func memberVersions(d *rinfra.Device, path string) string {
	vs, err := d.Engine.Versions(domain.MemberName("skills", path))
	if err != nil {
		return "誤り：" + err.Error()
	}
	return kinds(vs)
}

// AC-0013-01：新しいサブフォルダーと一緒に作ったファイルが、同じ PC の別の置き場所と、ほかの PC に届く。
func TestAC_0013_01_AddFile(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "はじめ")
	if err := a.SetLocation("skills", F2); err != nil {
		t.Fatal(err)
	}
	w.Until(2*time.Minute, func() bool { return a.Has(F2+"/a.md", "はじめ") })
	w.Settle()
	body := "新しい\x00\xff中身\n"
	a.Write(F1+"/x/y/new.md", body)
	local, ok1 := w.Until(5*time.Second, func() bool { return a.Has(F2+"/x/y/new.md", body) })
	far, ok2 := w.Until(time.Minute, func() bool { return b.Has(F1+"/x/y/new.md", body) })
	t.Logf("実際: L2 に写るまで=%s（%v）、PC B に届くまで=%s（%v）", local, ok1, local+far, ok2)
	if !ok1 || !ok2 {
		t.Fatal("届いていません")
	}
}

// AC-0013-02：別のファイルの書き換えは、どちらも残る。
func TestAC_0013_02_EditTwo(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a0", "b.md", "b0")
	a.Write(F1+"/a.md", "a1")
	b.Write(F1+"/b.md", "b1")
	took, ok := w.Until(2*time.Minute, func() bool { return b.Has(F1+"/a.md", "a1") && a.Has(F1+"/b.md", "b1") })
	t.Logf("実際: そろうまで=%s、通知=%s", took, notices(a, b))
	if !ok || a.OverwriteNotices()+b.OverwriteNotices() != 0 {
		t.Fatal("両方の書き換えがそろっていないか、通知が頼まれました")
	}
}

// AC-0013-03：中のファイルを rm で消しても消したとはみなさず、2 秒より後、10 秒以内に、途中のフォルダーごと元の中身で写し直す。
func TestAC_0013_03_AbsentRestore(t *testing.T) {
	w, a, b := folderPair(t, "x/a.md", "消す前", "k.md", "k")
	kept, notes := backupObjects(w), a.OverwriteNotices()
	a.FS.RemoveAll(F1 + "/x")
	early := stepWatch(w, 2*time.Second, func() bool { return a.Has(F1+"/x/a.md", "消す前") })
	took, ok := w.Until(8*time.Second, func() bool { return a.Has(F1+"/x/a.md", "消す前") && a.FS.HasDir(F1+"/x") })
	w.Settle()
	t.Logf("実際: 2 秒までに写し直した=%v、写し直すまで=2s+%s（%v）、PC B=%q、消した印=%d、消す前の版=%d→%d、通知=%d", early, took, ok, mustRead(b, F1+"/x/a.md"), erasedMembers(w), kept, backupObjects(w), a.OverwriteNotices()-notes)
	if early || !ok || !b.Has(F1+"/x/a.md", "消す前") || erasedMembers(w) != 0 || backupObjects(w) != kept || a.OverwriteNotices() != notes {
		t.Fatal("写し直し方が違います")
	}
}

// AC-0013-04：置き場所のフォルダーの名前を変えても消したとはみなさず、置き場所のフォルダーを作り直して、元の中身を置く。
func TestAC_0013_04_FolderRenamed(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b", "x/c.md", "c")
	a.FS.RenameAll(F1, F1+"-old")
	took, ok := w.Until(time.Minute, func() bool { return same(a, F1, "a.md", "a", "b.md", "b", "x/c.md", "c") })
	w.Settle()
	t.Logf("実際: 作り直すまで=%s、PC B=%v、skills-old が残る=%v、消した印=%d", took, same(b, F1, "a.md", "a", "b.md", "b", "x/c.md", "c"), same(a, F1+"-old", "a.md", "a", "b.md", "b", "x/c.md", "c"), erasedMembers(w))
	if !ok || !same(b, F1, "a.md", "a", "b.md", "b", "x/c.md", "c") || !same(a, F1+"-old", "a.md", "a", "b.md", "b", "x/c.md", "c") || erasedMembers(w) != 0 {
		t.Fatal("名前を変えたときの扱いが違います")
	}
}

// AC-0013-05：ほかのプログラムが名前を付け替えて無くし、1 秒後に新しい中身を置いたら、作り直さずに新しい中身を届ける。
func TestAC_0013_05_RenameGap(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "k.md", "k")
	a.FS.RenameAll(F1+"/a.md", "/home/u/a.md.bak")
	w.Step(time.Second)
	a.Write(F1+"/a.md", "新しい")
	took, ok := w.Until(time.Minute, func() bool { return b.Has(F1+"/a.md", "新しい") })
	w.Settle()
	t.Logf("実際: 届くまで=%s、PC A の a.md=%q、消した印=%d", took, mustRead(a, F1+"/a.md"), erasedMembers(w))
	if !ok || !a.Has(F1+"/a.md", "新しい") || erasedMembers(w) != 0 {
		t.Fatal("置き直されたファイルの扱いが違います")
	}
}

// AC-0013-06：ぶつかりはファイルごとに時刻で決まり、負けた PC だけに 1 回知らせる。
func TestAC_0013_06_Conflict(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a0", "c.md", "c0")
	a.Offline()
	b.Offline()
	goTo(w, 10, 0)
	a.Write(F1+"/a.md", "A の a")
	a.Write(F1+"/c.md", "A の c")
	goTo(w, 10, 5)
	b.Write(F1+"/a.md", "B の a")
	w.Settle()
	a.Online()
	b.Online()
	took, ok := w.Until(2*time.Minute, func() bool {
		return a.Has(F1+"/a.md", "B の a") && b.Has(F1+"/a.md", "B の a") && a.Has(F1+"/c.md", "A の c") && b.Has(F1+"/c.md", "A の c")
	})
	w.Settle()
	t.Logf("実際: そろうまで=%s、戻せる版=%s、選び待ち=%v/%v、通知 A=%s B=%s", took, memberVersions(a, "a.md"), a.IsPending("skills"), b.IsPending("skills"), notices(a), notices(b))
	if !ok || !strings.Contains(memberVersions(a, "a.md"), string(domain.Overwritten)+":PC-A") || a.IsPending("skills") || b.IsPending("skills") ||
		a.OverwriteNotices() != 1 || b.OverwriteNotices() != 0 {
		t.Fatal("ぶつかりの扱いが違います")
	}
}

// AC-0013-08：消す操作で消したファイルを、ほかの PC で新しく作れば届く。
func TestAC_0013_08_Recreate(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a0", "k.md", "k")
	erase(t, a, "a.md")
	w.Until(time.Minute, func() bool { return b.Missing(F1 + "/a.md") })
	w.Settle()
	b.Write(F1+"/a.md", "作り直した")
	took, ok := w.Until(time.Minute, func() bool { return a.Has(F1+"/a.md", "作り直した") })
	t.Logf("実際: 届くまで=%s", took)
	if !ok {
		t.Fatal("届いていません")
	}
}

// AC-0013-10：いくつものファイルが上書きされても、通知は 1 回で、数が入る。
func TestAC_0013_10_Notify(t *testing.T) {
	names := []string{"1.md", "2.md", "3.md", "4.md", "x/5.md"}
	var files []string
	for _, n := range names {
		files = append(files, n, "0")
	}
	w, a, b := folderPair(t, files...)
	a.Offline()
	b.Offline()
	for _, n := range names {
		a.Write(F1+"/"+n, "A"+n)
	}
	w.Step(time.Minute)
	for _, n := range names {
		b.Write(F1+"/"+n, "B"+n)
	}
	w.Step(10 * time.Second)
	b.Online()
	w.Step(30 * time.Second)
	a.Online()
	_, ok := w.Until(2*time.Minute, func() bool { return a.Has(F1+"/x/5.md", "Bx/5.md") && a.Has(F1+"/1.md", "B1.md") })
	w.Step(time.Minute)
	t.Logf("実際: PC A の通知=%+v、PC B の通知=%d", a.Events.Overwrites, b.OverwriteNotices())
	if !ok || a.OverwriteNotices() != 1 || a.Events.Overwrites[0].Files != 5 || string(a.Events.Overwrites[0].Item) != "skills" {
		t.Fatal("通知が 1 回・5 つになっていません")
	}
}
