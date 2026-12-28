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

// AC-0013-03：消すと、ほかの PC でも消え、空になったフォルダーも消える。前からある空のフォルダーは残る。
func TestAC_0013_03_Delete(t *testing.T) {
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", "correct horse battery"), w.AddDevice("PC-B", "correct horse battery")
	a.Write(F1+"/x/a.md", "消す前")
	a.FS.Mkdir(F1 + "/e")
	b.FS.Mkdir(F1 + "/e")
	a.AddFolder("skills", F1)
	shareFolder(t, w, b, F1)
	w.Until(2*time.Minute, func() bool { return b.Has(F1+"/x/a.md", "消す前") })
	w.Settle()
	a.Remove(F1 + "/x/a.md")
	took, ok := w.Until(time.Minute, func() bool { return b.Missing(F1 + "/x/a.md") })
	w.Settle()
	t.Logf("実際: 消えるまで=%s、PC B の x=%v、e=%v、置き場所=%v、戻せる版=%s", took, b.FS.HasDir(F1+"/x"), b.FS.HasDir(F1+"/e"), b.FS.HasDir(F1), memberVersions(b, "x/a.md"))
	if !ok || b.FS.HasDir(F1+"/x") || !b.FS.HasDir(F1+"/e") || !b.FS.HasDir(F1) || !strings.Contains(memberVersions(b, "x/a.md"), string(domain.BeforeDelete)) {
		t.Fatal("消え方が違います")
	}
}

// AC-0013-04：置き場所のフォルダーの名前を変えると、中のファイルがすべて消え、消す前の版が残る。
func TestAC_0013_04_DeleteAll(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b", "x/c.md", "c")
	a.FS.RenameAll(F1, "/home/u/other")
	took, ok := w.Until(3*time.Minute, func() bool {
		return b.Missing(F1+"/a.md") && b.Missing(F1+"/b.md") && b.Missing(F1+"/x/c.md")
	})
	w.Settle()
	vs := memberVersions(b, "a.md") + "｜" + memberVersions(b, "b.md") + "｜" + memberVersions(b, "x/c.md")
	t.Logf("実際: 消えるまで=%s、PC B の置き場所=%v、戻せる版=%s", took, b.FS.HasDir(F1), vs)
	if !ok || !b.FS.HasDir(F1) || strings.Count(vs, string(domain.BeforeDelete)) != 3 {
		t.Fatal("消え方が違います")
	}
}

// AC-0013-05：除外したファイルの入ったフォルダーは残る。
func TestAC_0013_05_DeleteKeepsExcluded(t *testing.T) {
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", "correct horse battery"), w.AddDevice("PC-B", "correct horse battery")
	a.Write(F1+"/x/a.md", "a")
	b.Write(F1+"/x/b.log", "記録")
	a.AddFolderWith("skills", []string{"*.log"}, F1)
	shareFolder(t, w, b, F1)
	w.Until(2*time.Minute, func() bool { return b.Has(F1+"/x/a.md", "a") })
	w.Settle()
	a.Remove(F1 + "/x/a.md")
	took, ok := w.Until(time.Minute, func() bool { return b.Missing(F1 + "/x/a.md") })
	w.Settle()
	t.Logf("実際: 消えるまで=%s、b.log=%q、PC A の b.log は無い=%v", took, mustRead(b, F1+"/x/b.log"), a.Missing(F1+"/x/b.log"))
	if !ok || !b.Has(F1+"/x/b.log", "記録") || !a.Missing(F1+"/x/b.log") {
		t.Fatal("除外したファイルの扱いが違います")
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

// AC-0013-08：消したファイルを、ほかの PC で新しく作れば届く。
func TestAC_0013_08_Recreate(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a0", "k.md", "k")
	a.Remove(F1 + "/a.md")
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
