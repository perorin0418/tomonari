package infrastructure_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// ドライブが外れても消さない（FEAT-0015。POL-0151・POL-0161）。マウントは、試験のファイルの層のマウントの表で表します
// （spec/detail/features.md の STORY-0006 の change の段の「受入基準の検査のしかた」）。

const (
	extMount = "/mnt/ext"        // 外付けドライブのマウント先
	EXT      = "/mnt/ext/skills" // 外付けドライブの上の置き場所
)

// drivePair は、外付けドライブの上の EXT と PC B が files を同期している場です。
func drivePair(t *testing.T, files ...string) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	a.Tolerant = true
	a.FS.Mount(extMount, "ext4")
	put(a, EXT, files...)
	a.AddFolder("skills", EXT)
	shareFolder(t, w, b, F1)
	if _, ok := w.Until(5*time.Minute, func() bool { return same(b, F1, files...) }); !ok {
		t.Fatalf("用意：そろいません。PC A：%+v PC B：%+v", a.Folder("skills"), b.Folder("skills"))
	}
	w.Settle()
	return w, a, b
}

// unplug は、ドライブが外れたことを表します。gone なら、マウント先のフォルダーごと無くなります。
func unplug(d *rinfra.Device, gone bool) {
	d.FS.Unmount(extMount)
	if gone {
		d.FS.RemoveAll(extMount)
	}
}

// plug は、同じドライブを同じマウント先につなぎ直したことを表します（前の中身がまた見えます）。
func plug(d *rinfra.Device) { d.FS.Mount(extMount, "ext4") }

// underMount は、マウントが外れている間に、マウント先の下に作られたファイルです。
func underMount(d *rinfra.Device) []string {
	var out []string
	for p := range d.FS.Snapshot() {
		if strings.HasPrefix(p, extMount+"/") {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

func lines(d *rinfra.Device) string {
	out, _ := d.Folder("skills").Lines(false)
	return strings.Join(out, "\n")
}

var three = []string{"a.md", "a", "b.md", "b", "x/c.md", "c"}

// AC-0015-01：マウントが外れても、ほかでは消えない。外れた場所には書かない。
func TestAC_0015_01_Unmount(t *testing.T) {
	for _, gone := range []bool{false, true} {
		w, a, b := drivePair(t, three...)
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
		under := underMount(a)
		t.Logf("実際: 場所ごと無い=%v：L2 に写った=%v、PC B=%v、マウント先の下=%v（フォルダー=%v）、消した印=%d、状態=%q", gone, ok, same(b, F1, "a.md", "a2", "b.md", "b", "x/c.md", "c"), under, a.FS.HasDir(EXT), erasedMembers(w), lines(a))
		if !ok || !same(b, F1, "a.md", "a2", "b.md", "b", "x/c.md", "c") || !same(a, F2, "a.md", "a2", "b.md", "b", "x/c.md", "c") || len(under) != 0 || a.FS.HasDir(EXT) || erasedMembers(w) != 0 {
			t.Fatal("マウントが外れたときの扱いが違います")
		}
	}
}

// AC-0015-02：作り直すファイルに名前を付ける直前に外れても、マウント先の下に作らず、消した印も置かない。
func TestAC_0015_02_UnmountMidway(t *testing.T) {
	w, a, b := drivePair(t, three...)
	a.FS.Mkdir(F2)
	if err := a.SetLocation("skills", F2); err != nil {
		t.Fatal(err)
	}
	w.Until(2*time.Minute, func() bool { return same(a, F2, three...) })
	w.Settle()
	hit := false
	a.FS.BeforeLink = func(p string) {
		if p == EXT+"/a.md" && !hit {
			hit = true
			a.FS.Unmount(extMount)
		}
	}
	a.Remove(EXT + "/a.md")
	w.Step(time.Minute)
	under := underMount(a)
	t.Logf("実際: 名前を付ける直前に外した=%v、マウント先の下=%v、消した印=%d、L2=%v、PC B=%v", hit, under, erasedMembers(w), same(a, F2, three...), same(b, F1, three...))
	if !hit || len(under) != 0 || a.FS.HasDir(EXT) || erasedMembers(w) != 0 || !same(a, F2, three...) || !same(b, F1, three...) {
		t.Fatal("外れたマウント先の下に作ったか、消したことになりました")
	}
}

// AC-0015-03：つなぎ直すと、外れていた間の書き換えと、消す操作で消したことを取り込む。
func TestAC_0015_03_Back(t *testing.T) {
	w, a, b := drivePair(t, three...)
	unplug(a, false)
	w.Step(time.Minute)
	b.Write(F1+"/a.md", "a2")
	if ans := b.Engine.DeleteFile("skills", "", "b.md"); ans.Refused {
		t.Fatal("用意：消せません：", ans.Text)
	}
	w.Step(time.Minute)
	told := lines(a)
	a = w.Restart(a)
	a.Tolerant = true
	w.Step(time.Minute)
	plug(a)
	took, ok := w.Until(2*time.Minute, func() bool { return a.Has(EXT+"/a.md", "a2") && a.Missing(EXT+"/b.md") })
	w.Settle()
	t.Logf("実際: そろうまで=%s、選び待ち=%q、外れている間の状態=%q、戻した後=%q、同期できない場所=%q", took, asked(a), told, lines(a), rowOf(a, EXT))
	if !ok || asked(a) != "" || !strings.Contains(told, "外れている") || strings.Contains(lines(a), "外れている") || rowOf(a, EXT) != "" {
		t.Fatal("つなぎ直した後の扱いが違います")
	}
}

// AC-0015-04：別のマウントに替わったら書かず、同期できない場所に出し、指定し直したら選ばせる。
func TestAC_0015_04_MountMoved(t *testing.T) {
	w, a, b := drivePair(t, three...)
	unplug(a, false)
	a.FS.Mount("/mnt", "xfs") // 種類の違う別のドライブが、置き場所を含むところにマウントされた
	a.Write(EXT+"/a.md", "別のドライブ")
	writes := w.Cloud.Writes
	w.Step(70 * time.Second)
	names, _ := a.FS.List(EXT)
	before := rowOf(a, EXT)
	kept := a.Has(EXT+"/a.md", "別のドライブ") && len(names) == 1 && same(b, F1, three...) && w.Cloud.Writes == writes
	if _, err := a.List.UnsetLocation("skills", EXT); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	if err := a.SetLocation("skills", EXT); err != nil {
		t.Fatal(err)
	}
	cleared := stepWatch(w, 5*time.Second, func() bool { return rowOf(a, EXT) == "" })
	w.Step(time.Minute)
	t.Logf("実際: 指定し直すまで変わらない=%v、そのときの理由=%q、指定し直して 5 秒以内に消えた=%v、一覧=%q", kept, before, cleared, asked(a))
	if !kept || before != "マウントが外れている" || !cleared || asked(a) != "違う：a.md｜無い：" || !b.Has(F1+"/a.md", "a") {
		t.Fatal("別のマウントの扱いが違います")
	}
}

// AC-0015-05：マウントが外れていないのに置き場所のフォルダーごと無ければ、作り直して中のファイルを写し直す。
func TestAC_0015_05_FolderRecreate(t *testing.T) {
	w, a, b := drivePair(t, three...)
	kept := backupObjects(w)
	a.FS.RemoveAll(EXT)
	took, ok := w.Until(time.Minute, func() bool { return same(a, EXT, three...) })
	w.Settle()
	t.Logf("実際: 作り直すまで=%s、PC B=%v、消した印=%d、消す前の版=%d→%d", took, same(b, F1, three...), erasedMembers(w), kept, backupObjects(w))
	if !ok || !same(b, F1, three...) || erasedMembers(w) != 0 || backupObjects(w) != kept {
		t.Fatal("置き場所のフォルダーを作り直していません")
	}
}

// backupObjects は、保管庫にある、中のファイルの消す前の版・上書きされた版の数です。
func backupObjects(w *rinfra.World) int {
	n := 0
	for k := range w.Cloud.Objects() {
		if strings.HasPrefix(k, "k/") {
			n++
		}
	}
	return n
}

// AC-0015-06：読めないだけなら、消したとはみなさず、何も書かずに待ち、66 秒たつと同期できない場所に出す。
func TestAC_0015_06_CannotRead(t *testing.T) {
	for _, how := range []string{"権限", "読み取りの誤り"} {
		w, a, b := drivePair(t, three...)
		if how == "権限" {
			a.FS.Denied[EXT] = true
		} else {
			a.FS.WalkErr[EXT] = errors.New("入出力の誤り")
		}
		b.Write(F1+"/a.md", "a2")
		w.Step(66 * time.Second)
		_, _, shared := vaultMember(t, w, a, "a.md")
		t.Logf("実際: %s：PC B=%v、PC A の a.md=%q、保管庫の a.md=%q、同期できない場所=%q", how, same(b, F1, "a.md", "a2", "b.md", "b", "x/c.md", "c"), mustRead(a, EXT+"/a.md"), shared, rowOf(a, EXT))
		if !same(b, F1, "a.md", "a2", "b.md", "b", "x/c.md", "c") || !a.Has(EXT+"/a.md", "a") || shared != "a2" || rowOf(a, EXT) != "読めない" {
			t.Fatal("読めないときの扱いが違います")
		}
	}
}

// vaultMember は、保管庫の skills の中のファイル path の今の版（あるか・中身）を返します。
func vaultMember(t *testing.T, w *rinfra.World, d *rinfra.Device, path string) (found, exists bool, content string) {
	t.Helper()
	for k, o := range w.Cloud.Objects() {
		if !strings.HasPrefix(k, "m/") {
			continue
		}
		plain, err := d.Engine.Cipher.Open(o.Data)
		if err != nil {
			continue
		}
		var env struct {
			N string `json:"n"`
			Q string `json:"q"`
			E bool   `json:"e"`
			C []byte `json:"c"`
		}
		if json.Unmarshal(plain, &env) == nil && env.N == "skills" && env.Q == path {
			return true, env.E, string(env.C)
		}
	}
	return false, false, ""
}

// AC-0015-07：加え直したときにマウントが外れていても、選び待ちにせず、マウント先の下に書かずに待つ。
func TestAC_0015_07_Rejoin(t *testing.T) {
	w, a, b := drivePair(t, three...)
	if err := a.Engine.Leave(false); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	unplug(a, false)
	if err := a.Join(); err != nil {
		t.Fatal(err)
	}
	w.Step(66 * time.Second)
	first, row, under := asked(a), rowOf(a, EXT), underMount(a)
	b.Write(F1+"/new.md", "新")
	plug(a)
	took, ok := w.Until(2*time.Minute, func() bool { return a.Has(EXT+"/new.md", "新") })
	t.Logf("実際: 外れている間の選び待ち=%q、同期できない場所=%q、マウント先の下=%v、つないで合うまで=%s", first, row, under, took)
	if first != "" || row != "マウントが外れている" || len(under) != 0 || !ok || !same(b, F1, three...) {
		t.Fatal("加え直したときの扱いが違います")
	}
}

// AC-0015-13：フォルダーの置き場所も、マウントが外れている・読めない・書けないを、1 分を過ぎたら同期できない場所として出す。
func TestAC_0015_13_Shown(t *testing.T) {
	const F3 = "/home/u/skills3"
	w, a, b := drivePair(t, three...)
	for _, l := range []string{F2, F3} {
		a.FS.Mkdir(l)
		if err := a.SetLocation("skills", l); err != nil {
			t.Fatal(err)
		}
	}
	w.Until(2*time.Minute, func() bool { return same(a, F2, three...) && same(a, F3, three...) })
	w.Settle()
	unplug(a, false)
	a.FS.Denied[F2] = true
	a.FS.FailWrite = map[string]bool{F3 + "/new.md": true}
	b.Write(F1+"/new.md", "新")
	w.Step(66 * time.Second)
	got := map[string]string{}
	words := ""
	for _, r := range rows(a) {
		got[r.Path] = r.Reason
		words += r.Reason + r.Fix + r.Menu
		if r.Item != "skills" || r.Fix == "" || !strings.HasPrefix(r.Menu, "同期できない場所：skills（") {
			t.Errorf("行の形が違います：%+v", r)
		}
	}
	t.Logf("実際: 行=%v、メニューの文=%q、通知=%d", got, menus(a), a.BadNotes.Count())
	if got[EXT] != "マウントが外れている" || got[F2] != "読めない" || got[F3] != "書けない" || strings.Contains(words, "写す") || a.BadNotes.Count() != 0 ||
		!slices.Contains(menus(a), "同期できない場所：skills（skills、マウントが外れている。マウントし直すか、置き場所を指定し直してください）") {
		t.Fatal("同期できない場所の出し方が違います")
	}
}

func menus(d *rinfra.Device) []string {
	var out []string
	for _, r := range rows(d) {
		out = append(out, r.Menu)
	}
	return out
}

// AC-0015-14：マウントが外れてから 60 秒では出さず、66 秒では出し、マウントし直したら 5 秒以内に消す。
func TestAC_0015_14_ShownCleared(t *testing.T) {
	w, a, _ := drivePair(t, three...)
	unplug(a, false)
	w.Step(60 * time.Second)
	at60 := rowOf(a, EXT)
	w.Step(6 * time.Second)
	at66 := rowOf(a, EXT)
	plug(a)
	cleared := stepWatch(w, 5*time.Second, func() bool { return rowOf(a, EXT) == "" })
	t.Logf("実際: 60 秒=%q、66 秒=%q、マウントし直して 5 秒以内に消えた=%v", at60, at66, cleared)
	if at60 != "" || at66 != "マウントが外れている" || !cleared {
		t.Fatal("同期できない場所の出し入れが違います")
	}
}

// AC-0015-15：同じマウント先と種類なら、マウントの一覧の別の欄が違っても、外れたとはみなさない。
func TestAC_0015_15_MountStable(t *testing.T) {
	w, a, b := drivePair(t, three...)
	unplug(a, false)
	plug(a) // 装置の番号と名前だけが違う、同じマウント先と種類のマウント（試験の層は、マウント先と種類だけを持つ）
	b.Write(F1+"/a.md", "a2")
	took, ok := w.Until(time.Minute, func() bool { return a.Has(EXT+"/a.md", "a2") })
	t.Logf("実際: 写るまで=%s、同期できない場所=%q", took, rowOf(a, EXT))
	if !ok || rowOf(a, EXT) != "" {
		t.Fatal("同じマウントを、外れたとみなしました")
	}
}

// AC-0015-16：(1) いちばん近いマウントが / になる (2) 種類が違う、なら外れている。(3) 置き場所のフォルダーが無く、上のフォルダーを
// 含むマウントが同じなら、無いとして作り直す。
func TestAC_0015_16_MountChanged(t *testing.T) {
	for _, scene := range []string{"/ になる", "種類が違う", "フォルダーが無い"} {
		w, a, b := drivePair(t, three...)
		switch scene {
		case "/ になる":
			unplug(a, false)
		case "種類が違う":
			unplug(a, false)
			a.FS.Mount(extMount, "vfat")
		case "フォルダーが無い":
			a.FS.RemoveAll(EXT)
		}
		b.Write(F1+"/new.md", "新")
		w.Step(70 * time.Second)
		recreated, wrote := same(a, EXT, three...), a.Has(EXT+"/new.md", "新")
		t.Logf("実際: %s：同期できない場所=%q、元の中身がある=%v、PC B の新しいファイルを書いた=%v", scene, rowOf(a, EXT), recreated, wrote)
		if scene == "フォルダーが無い" {
			check(t, recreated && wrote && rowOf(a, EXT) == "", "無いフォルダーを作り直していません")
		} else {
			check(t, !wrote && rowOf(a, EXT) == "マウントが外れている", "外れたマウントに書きました")
		}
	}
}

// AC-0015-17：加え直したときに無くなっていたファイルは、選ばせずに保管庫の中身を写し、消した印は置かない。
func TestAC_0015_17_RejoinRestore(t *testing.T) {
	w, a, b := drivePair(t, three...)
	if err := a.Engine.Leave(false); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	a.Remove(EXT + "/a.md")
	if err := a.Join(); err != nil {
		t.Fatal(err)
	}
	pending := false
	took, ok := w.Until(2*time.Minute, func() bool {
		pending = pending || a.IsPending("skills")
		return a.Has(EXT+"/a.md", "a")
	})
	t.Logf("実際: 選び待ち=%v、写るまで=%s、PC B の a.md=%q、消した印=%d", pending, took, mustRead(b, F1+"/a.md"), erasedMembers(w))
	if pending || !ok || !b.Has(F1+"/a.md", "a") || erasedMembers(w) != 0 {
		t.Fatal("加え直したときに、無くなっていたファイルを写していません")
	}
}

// AC-0015-20：マウントの覚えは、項目を外して足し直す・参加をやめて加え直す・外されて加え直す、をまたいで残り、指定を外したときだけ忘れる。
func TestAC_0015_20_MountKept(t *testing.T) {
	for _, scene := range []string{"足し直す", "加え直す", "外されて加え直す", "指定し直す"} {
		t.Run(scene, func(t *testing.T) {
			w, a, b := drivePair(t, three...)
			switch scene {
			case "足し直す":
				if _, err := a.List.Remove("skills"); err != nil {
					t.Fatal(err)
				}
				w.Settle()
				unplug(a, false)
				a.AddFolder("skills")
			case "加え直す":
				if err := a.Engine.Leave(false); err != nil {
					t.Fatal(err)
				}
				w.Settle()
				unplug(a, false)
				if err := a.Join(); err != nil {
					t.Fatal(err)
				}
			case "外されて加え直す":
				if err := b.Engine.RemoveOther("PC-A"); err != nil {
					t.Fatal(err)
				}
				w.Settle()
				unplug(a, false)
				if err := a.Join(); err != nil {
					t.Fatal(err)
				}
			case "指定し直す":
				unplug(a, false)
				w.Step(10 * time.Second)
				if _, err := a.List.UnsetLocation("skills", EXT); err != nil {
					t.Fatal(err)
				}
				w.Settle()
				if err := a.SetLocation("skills", EXT); err != nil {
					t.Fatal(err)
				}
			}
			w.Step(70 * time.Second)
			under, row := underMount(a), rowOf(a, EXT)
			t.Logf("実際: %s：マウント先の下=%v、同期できない場所=%q", scene, under, row)
			if scene == "指定し直す" {
				check(t, row == "" && same(a, EXT, three...), "今のマウントで覚え直して、合わせ始めていません")
			} else {
				check(t, len(under) == 0 && row == "マウントが外れている", "マウントの覚えを忘れました")
			}
		})
	}
}

// AC-0015-21：Windows で、置き場所のフォルダーを作れないときは、書けない置き場所として待ち、作れるようになったら作り直す。
func TestAC_0015_21_WindowsDrive(t *testing.T) {
	const E = "/E:/skills"
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	a.Tolerant = true
	a.FS.NoMounts = true // Windows ではマウントを覚えない
	put(a, E, three...)
	a.AddFolder("skills", E)
	shareFolder(t, w, b, F1)
	w.Until(5*time.Minute, func() bool { return same(b, F1, three...) })
	w.Settle()
	a.FS.RemoveAll(E)
	took, recreated := w.Until(time.Minute, func() bool { return same(a, E, three...) })
	w.Settle()
	a.FS.RemoveAll(E)
	a.FS.RemoveAll("/E:")
	a.FS.FailMkdir = map[string]bool{"/E:": true} // ドライブ E: を外した
	w.Step(70 * time.Second)
	row, kept := rowOf(a, E), same(b, F1, three...)
	delete(a.FS.FailMkdir, "/E:")
	_, back := w.Until(time.Minute, func() bool { return same(a, E, three...) })
	t.Logf("実際: 作り直すまで=%s（%v）、外した後の同期できない場所=%q、PC B の 3 つ=%v、消した印=%d、つなぎ直して作り直した=%v", took, recreated, row, kept, erasedMembers(w), back)
	if !recreated || row != "書けない" || !kept || erasedMembers(w) != 0 || !back {
		t.Fatal("ドライブを外したときの扱いが違います")
	}
}
