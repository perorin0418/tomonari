package infrastructure_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

const OUT = "/home/u/outside"

// memberState は、保管庫の中のファイルの版の並びです。置き直しがあれば変わります。
func memberState(w *rinfra.World) string {
	var out []string
	for k, o := range w.Cloud.Objects() {
		if strings.HasPrefix(k, "m/") {
			out = append(out, k[len(k)-6:]+"="+o.Version)
		}
	}
	slices.Sort(out)
	return fmt.Sprint(len(out), " 個：", strings.Join(out, " "))
}

// AC-0013-07：消す操作で消したパスに、消す操作より古い更新時刻のファイルを置いても届けず、その置き場所からも消して中身を残す。
func TestAC_0013_07_OldAfterDelete(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "k.md", "k")
	old := w.Clock.Now().Add(-time.Hour)
	erase(t, a, "a.md")
	w.Until(time.Minute, func() bool { return b.Missing(F1 + "/a.md") })
	w.Settle()
	b.WriteAt(F1+"/a.md", "バックアップから", old)
	took, ok := w.Until(time.Minute, func() bool { return b.Missing(F1 + "/a.md") })
	w.Settle()
	vs := memberVersions(b, "a.md")
	t.Logf("実際: PC B から消えるまで=%s（%v）、選び待ち=%v、PC A に無い=%v、戻せる版=%s", took, ok, b.IsPending("skills"), a.Missing(F1+"/a.md"), vs)
	if !ok || b.IsPending("skills") || !a.Missing(F1+"/a.md") || strings.Count(vs, string(domain.BeforeDelete)) != 2 {
		t.Fatal("時刻で決まっていません")
	}
}

// AC-0013-09：同じパスに違う中身を作っても、選ばせずに新しい方になる。書きかけは待つ。
func TestAC_0013_09_NewSamePath(t *testing.T) {
	w, a, b := folderPair(t, "k.md", "k")
	a.Offline()
	b.Offline()
	w.Settle()
	a.Write(F1+"/new.md", "A の new")
	w.Step(time.Minute)
	b.Write(F1+"/new.md", "B の new")
	b.FS.Busy[F1+"/new.md"] = true
	b.Tolerant = true
	a.Online()
	b.Online()
	w.Step(20 * time.Second)
	kept := b.Has(F1+"/new.md", "B の new") && !b.IsPending("skills")
	delete(b.FS.Busy, F1+"/new.md")
	took, ok := w.Until(time.Minute, func() bool { return a.Has(F1+"/new.md", "B の new") })
	w.Settle()
	t.Logf("実際: 読めない間はそのまま=%v、そろうまで=%s（%v）、PC B=%q、選び待ち=%v/%v", kept, took, ok, mustRead(b, F1+"/new.md"), a.IsPending("skills"), b.IsPending("skills"))
	if !kept || !ok || !b.Has(F1+"/new.md", "B の new") || a.IsPending("skills") || b.IsPending("skills") {
		t.Fatal("合わせ方が違います")
	}
}

// AC-0013-11：同じ名前のファイルとフォルダーは、時刻の新しい方になり、負けた中身を戻せる。
func TestAC_0013_11_FileFolder(t *testing.T) {
	for _, folderLater := range []bool{true, false} {
		w, a, b := folderPair(t, "k.md", "k")
		a.Offline()
		b.Offline()
		file := func() { a.Write(F1+"/x", "ファイル") }
		folder := func() { put(b, F1, "x/a.md", "a", "x/b.md", "b") }
		goTo(w, 10, 0)
		if folderLater {
			file()
		} else {
			folder()
		}
		goTo(w, 10, 5)
		if folderLater {
			folder()
		} else {
			file()
		}
		w.Settle()
		a.Online()
		b.Online()
		took, ok := w.Until(3*time.Minute, func() bool {
			for _, d := range []*rinfra.Device{a, b} {
				if folderLater && !same(d, F1, "x/a.md", "a", "x/b.md", "b") || !folderLater && (!d.Has(F1+"/x", "ファイル") || !d.Missing(F1+"/x/a.md")) {
					return false
				}
			}
			return true
		})
		w.Settle()
		var kept []string
		for _, v := range folderVersions(t, a, "") {
			kept = append(kept, v.Path)
		}
		slices.Sort(kept)
		t.Logf("実際: フォルダーが後=%v：そろうまで=%s（%v）、戻せる=%v、状態=%q/%q", folderLater, took, ok, kept, skipsOf(a), skipsOf(b))
		want := []string{"x"}
		if !folderLater {
			want = []string{"x/a.md", "x/b.md"}
		}
		if !ok || !slices.Equal(kept, want) {
			t.Fatal("合わせ方が違います")
		}
	}
}

// AC-0013-12：除外されたファイルが残ってフォルダーを消せなければ、飛ばしたものとして示す。
func TestAC_0013_12_FileFolderBlocked(t *testing.T) {
	w, a, b := excludedPair(t, []string{"*.log"}, "x/a.md", "a", "k.md", "k")
	b.Write(F1+"/x/b.log", "ログ")
	w.Settle()
	a.FS.RemoveAll(F1 + "/x")
	a.Write(F1+"/x", "ファイル")
	_, ok := w.Until(2*time.Minute, func() bool { return b.Missing(F1+"/x/a.md") && strings.Contains(skipsOf(b), "x：") })
	w.Step(time.Minute)
	t.Logf("実際: 消えて状態に出た=%v、b.log=%q、飛ばしたもの=%q、PC A の x=%q", ok, mustRead(b, F1+"/x/b.log"), skipsOf(b), mustRead(a, F1+"/x"))
	if !ok || !b.Has(F1+"/x/b.log", "ログ") || !a.Has(F1+"/x", "ファイル") {
		t.Fatal("扱いが違います")
	}
}

// AC-0013-13：リンクは、先がどこでも写さず、状態に示す。
func TestAC_0013_13_Symlink(t *testing.T) {
	w, a, b := folderPair(t, "k.md", "k")
	put(a, OUT, "secret.md", "外の中身")
	sent := watchSends(a)
	n := memberPuts(w)
	a.FS.Links[F1+"/l1"] = F1 + "/k.md"
	a.FS.Links[F1+"/l2"] = OUT
	a.Write(F1+"/a.md", "a")
	took, ok := w.Until(time.Minute, func() bool { return b.Has(F1+"/a.md", "a") })
	w.Settle()
	t.Logf("実際: 届くまで=%s（%v）、送ったファイル=%d、外の中身=%d 回、飛ばしたもの=%q", took, ok, memberPuts(w)-n, sent("外の中身"), skipsOf(a))
	s := skipsOf(a)
	if !ok || memberPuts(w)-n != 1 || sent("外の中身") != 0 || !strings.Contains(s, "l1：") || !strings.Contains(s, "l2：") || strings.Count(s, "リンク") != 2 {
		t.Fatal("リンクの扱いが違います")
	}
}

// replacedByLink は、PC A の x を外へのリンクに置き換え、PC B で x/a.md を書き換えた場です。
func replacedByLink(t *testing.T) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w, a, b := folderPair(t, "x/a.md", "a", "x/b.md", "b", "k.md", "k")
	put(a, OUT, "a.md", "外の a")
	a.FS.RemoveAll(F1 + "/x")
	a.FS.Links[F1+"/x"] = OUT
	w.Step(time.Minute)
	b.Write(F1+"/x/a.md", "a2")
	w.Step(time.Minute)
	return w, a, b
}

// AC-0013-14：フォルダーがリンクに置き換わっても、消したとみなさず、リンクの先に書かない。
func TestAC_0013_14_ReplacedByLink(t *testing.T) {
	_, a, b := replacedByLink(t)
	files, _ := a.FS.List(OUT)
	t.Logf("実際: PC B=%q %q、外=%v %q、飛ばしたもの=%q", mustRead(b, F1+"/x/a.md"), mustRead(b, F1+"/x/b.md"), files, mustRead(a, OUT+"/a.md"), skipsOf(a))
	if !same(b, F1, "x/a.md", "a2", "x/b.md", "b") || !a.Has(OUT+"/a.md", "外の a") || len(files) != 1 || !strings.Contains(skipsOf(a), "x：") {
		t.Fatal("扱いが違います")
	}
}

// AC-0013-15：リンクを消すと、ほかの PC の中身が写ってくる。
func TestAC_0013_15_LinkGone(t *testing.T) {
	w, a, b := replacedByLink(t)
	delete(a.FS.Links, F1+"/x")
	took, ok := w.Until(2*time.Minute, func() bool { return same(a, F1, "x/a.md", "a2", "x/b.md", "b") && skipsOf(a) == "" })
	w.Settle()
	t.Logf("実際: 写るまで=%s（%v）、飛ばしたもの=%q、PC B が同じ=%v", took, ok, skipsOf(a), same(b, F1, "x/a.md", "a2", "x/b.md", "b"))
	if !ok || !same(b, F1, "x/a.md", "a2", "x/b.md", "b") {
		t.Fatal("写っていません")
	}
}

// AC-0013-16：読めないフォルダーの中は、消したとみなさない。
func TestAC_0013_16_Unreadable(t *testing.T) {
	w, a, b := folderPair(t, "x/a.md", "a", "b.md", "b")
	a.FS.Denied[F1+"/x"] = true
	a.Write(F1+"/b.md", "b2")
	took, ok := w.Until(time.Minute, func() bool { return b.Has(F1+"/b.md", "b2") })
	w.Step(time.Minute)
	t.Logf("実際: 届くまで=%s（%v）、PC B の x/a.md=%q、飛ばしたもの=%q", took, ok, mustRead(b, F1+"/x/a.md"), skipsOf(a))
	if !ok || !b.Has(F1+"/x/a.md", "a") || !strings.Contains(skipsOf(a), "x：") || !strings.Contains(skipsOf(a), "読めない") {
		t.Fatal("扱いが違います")
	}
}

// AC-0013-17：別のファイルシステムのサブフォルダーは写さず、外れて空になっても、何も消さない。
func TestAC_0013_17_OtherFS(t *testing.T) {
	w, a, b := folderPair(t, "k.md", "k")
	sent := watchSends(a)
	a.FS.Mounts[F1+"/m"] = true
	a.Write(F1+"/m/a.md", "別の中身")
	w.Step(time.Minute)
	shown, n := skipsOf(a), sent("別の中身")
	a.FS.RemoveAll(F1 + "/m")
	a.FS.Mkdir(F1 + "/m")
	delete(a.FS.Mounts, F1+"/m")
	w.Step(time.Minute)
	t.Logf("実際: 飛ばしたもの=%q、送った回数=%d、外れた後の PC B=%q", shown, n, mustRead(b, F1+"/k.md"))
	if !strings.Contains(shown, "m：") || n != 0 || !b.Has(F1+"/k.md", "k") || !b.Missing(F1+"/m/a.md") {
		t.Fatal("扱いが違います")
	}
}

// AC-0013-18：この PC の OS で使えない名前は書かず、状態に示す。元の PC からは消さない。
func TestAC_0013_18_BadName(t *testing.T) {
	w, a, b := folderPair(t, "k.md", "k")
	b.FS.Windows = true
	bad := []string{"a:b.md", "CON", "c."}
	for _, n := range bad {
		a.Write(F1+"/"+n, n)
	}
	a.Write(F1+"/d.md", "d")
	took, ok := w.Until(4*time.Minute, func() bool { return b.Has(F1+"/d.md", "d") && strings.Count(skipsOf(b), "：") == 3 })
	w.Step(time.Minute)
	left := 0
	for _, n := range bad {
		if a.Has(F1+"/"+n, n) && b.Missing(F1+"/"+n) {
			left++
		}
	}
	t.Logf("実際: d.md が届いて状態に出るまで=%s（%v）、飛ばしたもの=%q、PC A に残り PC B に無い=%d", took, ok, skipsOf(b), left)
	if !ok || left != 3 {
		t.Fatal("扱いが違います")
	}
}

// AC-0013-19：綴りの大小だけが違うファイルは、区別しない PC では書かず、状態に示す。
func TestAC_0013_19_CaseClash(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "小文字")
	b.FS.Fold = true
	w.Settle()
	a.Write(F1+"/A.md", "大文字")
	_, ok := w.Until(time.Minute, func() bool { return strings.Contains(skipsOf(b), "A.md：") })
	w.Step(time.Minute)
	t.Logf("実際: 状態に出た=%v（%q）、PC B の a.md=%q、PC A=%q %q", ok, skipsOf(b), mustRead(b, F1+"/a.md"), mustRead(a, F1+"/a.md"), mustRead(a, F1+"/A.md"))
	if !ok || !b.Has(F1+"/a.md", "小文字") || !same(a, F1, "a.md", "小文字", "A.md", "大文字") {
		t.Fatal("扱いが違います")
	}
}

// AC-0013-21：綴りの大小だけを変えると、区別する PC としない PC のどちらから変えても、両方に新しい名前の中身がある（元の名前が
// 作り直されることはある。REQ-0013-08）。
func TestAC_0013_21_CaseRename(t *testing.T) {
	for _, fromA := range []bool{true, false} {
		w, a, b := folderPair(t, "Readme.md", "中身", "k.md", "k")
		b.FS.Fold = true
		w.Settle()
		d := b
		if fromA {
			d = a
		}
		d.FS.RenameAll(F1+"/Readme.md", F1+"/README.md")
		only := func(d *rinfra.Device) bool { // 区別しない置き場所では、README.md を開くと見える名前のファイル
			fs, _ := d.FS.List(F1)
			for _, n := range fs {
				if (n == "README.md" || d.FS.Fold && strings.EqualFold(n, "README.md")) && d.Has(F1+"/"+n, "中身") {
					return true
				}
			}
			return false
		}
		took, ok := w.Until(2*time.Minute, func() bool { return only(a) && only(b) })
		w.Step(time.Minute)
		fa, _ := a.FS.List(F1)
		fb, _ := b.FS.List(F1)
		t.Logf("実際: 区別する PC で変えた=%v：そろうまで=%s（%v）、PC A=%v、PC B=%v、飛ばしたもの=%q", fromA, took, ok, fa, fb, skipsOf(b))
		if !ok || !only(a) || !only(b) {
			t.Fatal("そろっていません")
		}
	}
}

// AC-0013-22：実行権を写す。実行権の無い PC で書き換えても、消えない。
func TestAC_0013_22_Exec(t *testing.T) {
	w, a, b := folderPair(t, "run.sh", "1")
	c := w.AddDevice("PC-W", pass)
	c.FS.NoExec = true
	shareFolder(t, w, c, F1)
	w.Until(2*time.Minute, func() bool { return c.Has(F1+"/run.sh", "1") })
	w.Settle()
	a.FS.Chmod(F1+"/run.sh", true)
	_, on := w.Until(time.Minute, func() bool { return b.FS.IsExec(F1 + "/run.sh") })
	w.Settle()
	c.Write(F1+"/run.sh", "2")
	_, ok := w.Until(time.Minute, func() bool { return a.Has(F1+"/run.sh", "2") && b.Has(F1+"/run.sh", "2") })
	w.Settle()
	t.Logf("実際: PC B に付いた=%v、書き換えが届いた=%v、実行権=%v/%v", on, ok, a.FS.IsExec(F1+"/run.sh"), b.FS.IsExec(F1+"/run.sh"))
	if !on || !ok || !a.FS.IsExec(F1+"/run.sh") || !b.FS.IsExec(F1+"/run.sh") {
		t.Fatal("実行権が違います")
	}
}

// AC-0013-23：実行権だけの変更は、中身の書き換えに勝たない。
func TestAC_0013_23_ExecOldContent(t *testing.T) {
	w, a, b := folderPair(t, "run.sh", "1")
	a.Offline()
	goTo(w, 10, 5)
	b.Write(F1+"/run.sh", "2")
	w.Settle()
	goTo(w, 10, 10)
	a.FS.Chmod(F1+"/run.sh", true)
	w.Settle()
	a.Online()
	took, ok := w.Until(time.Minute, func() bool {
		return a.Has(F1+"/run.sh", "2") && b.Has(F1+"/run.sh", "2") && a.FS.IsExec(F1+"/run.sh") && b.FS.IsExec(F1+"/run.sh")
	})
	w.Settle()
	n, vs := a.OverwriteNotices()+b.OverwriteNotices(), len(folderVersions(t, a, ""))
	t.Logf("実際: そろうまで=%s（%v）、通知=%d、版=%d", took, ok, n, vs)
	if !ok || n != 0 || vs != 0 {
		t.Fatal("合わせ方が違います")
	}
}

// AC-0013-24：実行権だけの変更は、外した項目を一覧に戻さない。
func TestAC_0013_24_ExecNotRelist(t *testing.T) {
	w, a, b := folderPair(t, "run.sh", "1")
	a.Offline()
	goTo(w, 10, 0)
	removeItem(t, b, "skills")
	goTo(w, 10, 5)
	a.FS.Chmod(F1+"/run.sh", true)
	w.Settle()
	a.Online()
	w.Step(2 * time.Minute)
	t.Logf("実際: 一覧にある=%v/%v", listed(t, a), listed(t, b))
	if listed(t, a) || listed(t, b) {
		t.Fatal("一覧に戻りました")
	}
}

// slowMembers は、中のファイルの 1 回の読み書きに時間がかかる保管庫にします。待つ間も、どの PC の手元の見回りも続きます。
func slowMembers(w *rinfra.World, per time.Duration, ds ...*rinfra.Device) {
	for _, d := range ds {
		d.Trouble.Latency = func(_, key string) time.Duration {
			if strings.HasPrefix(key, "m/") {
				return per
			}
			return 0
		}
		d.Trouble.OnWait = func(string, string, time.Duration) {
			for _, o := range ds {
				_ = o.Engine.TickWith(application.Received{})
			}
		}
	}
}

// AC-0013-25：多くのファイルを届けている間も、ほかの項目は遅れない。
func TestAC_0013_25_Bulk(t *testing.T) {
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	const A1, A2 = "/home/u/a1.txt", "/home/u/a2.txt"
	a.Write(A1, "0")
	a.AddItem("a", A1, A2)
	w.Until(time.Minute, func() bool { return b.ItemState("a") != "" })
	if err := b.SetLocation("a", A1); err != nil {
		t.Fatal(err)
	}
	w.Until(time.Minute, func() bool { return b.Has(A1, "0") })
	slowMembers(w, 200*time.Millisecond, a, b)
	var want []string
	for i := range 300 {
		want = append(want, fmt.Sprintf("d%d/%03d.md", i%7, i), fmt.Sprint("中身 ", i))
	}
	put(a, F1, want...)
	a.AddFolder("skills", F1, F2)
	shareFolder(t, w, b, F1)
	start := w.Clock.Now()
	since := func() time.Duration { return w.Clock.Now().Sub(start) }
	count := func(d *rinfra.Device, root string) (n int) {
		for i := 0; i < len(want); i += 2 {
			if d.Has(root+"/"+want[i], want[i+1]) {
				n++
			}
		}
		return n
	}
	var first, all, inPC, edited, near, far time.Duration
	for since() < 30*time.Minute && (all == 0 || far == 0) {
		w.Step(500 * time.Millisecond)
		n := count(b, F1)
		if first == 0 && n > 0 {
			first = since()
		}
		if n == 300 && all == 0 {
			all = since()
		}
		if inPC == 0 && count(a, F2) == 300 {
			inPC = since()
		}
		if edited == 0 && n >= 20 && n < 300 {
			edited = since()
			a.Write(A1, "届けている途中")
		}
		if edited > 0 && near == 0 && a.Has(A2, "届けている途中") {
			near = since() - edited
		}
		if edited > 0 && far == 0 && b.Has(A1, "届けている途中") {
			far = since() - edited
		}
	}
	t.Logf("実際: 最初の 1 つ=%s、すべて=%s、L2 にすべて=%s、途中の書き換え：同じ PC=%s、PC B=%s", first, all, inPC, near, far)
	if first == 0 || first > time.Minute || all == 0 || all > 300*time.Minute || inPC == 0 || inPC > 25*time.Minute {
		t.Fatal("フォルダーが遅れました")
	}
	if near == 0 || near > 5*time.Second || far == 0 || far > time.Minute {
		t.Fatal("ほかの項目が遅れました")
	}
}

// AC-0013-26：1 つの大きなファイルを送っている間も、同じ PC の中の写しは 5 秒以内。
func TestAC_0013_26_BigFile(t *testing.T) {
	w, a, b := folderPair(t, "k.md", "k")
	const A1, A2 = "/home/u/a1.txt", "/home/u/a2.txt"
	a.Write(A1, "0")
	a.AddItem("a", A1, A2)
	w.Until(time.Minute, func() bool { return a.Has(A2, "0") })
	w.Settle()
	var at time.Time
	var took time.Duration
	a.Trouble.Latency = func(op, key string) time.Duration {
		if op == "put" && strings.HasPrefix(key, "m/") {
			return 40 * time.Second
		}
		return 0
	}
	a.Trouble.OnWait = func(_, _ string, elapsed time.Duration) {
		if at.IsZero() && elapsed >= 5*time.Second {
			at = w.Clock.Now()
			a.Write(A1, "送っている途中")
		}
		_ = a.Engine.TickWith(application.Received{})
		if !at.IsZero() && took == 0 && a.Has(A2, "送っている途中") {
			took = w.Clock.Now().Sub(at)
		}
	}
	a.Write(F1+"/big.bin", "大きい")
	_, ok := w.Until(3*time.Minute, func() bool { return b.Has(F1+"/big.bin", "大きい") })
	t.Logf("実際: 途中で書き換えてから写るまで=%s、大きなファイルも届いた=%v", took, ok)
	if took == 0 || took > 5*time.Second || !ok {
		t.Fatal("待たされました")
	}
}

// AC-0013-27：途中で止めて動かし直しても、届け終えたものは送り直さない。
func TestAC_0013_27_Progress(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("PC-A", pass)
	for i := range 100 {
		a.Write(fmt.Sprintf("%s/%03d.md", F1, i), fmt.Sprint(i))
	}
	n := 0
	a.Trouble.PutErr = func(k string) error {
		if strings.HasPrefix(k, "m/") {
			if n++; n > 30 {
				return domain.ErrOffline
			}
		}
		return nil
	}
	a.AddFolder("skills", F1)
	w.Until(time.Minute, func() bool { return n > 30 })
	a.Stopped = true
	first := map[string]string{}
	for k, o := range w.Cloud.Objects() {
		if strings.HasPrefix(k, "m/") {
			first[k] = o.Version
		}
	}
	a.Trouble.PutErr = nil
	a = w.Restart(a)
	a.Stopped = false
	took, ok := w.Until(2*time.Minute, func() bool { return folderObjects(w)["m"] == 100 && a.Folder("skills").Left == 0 })
	again := 0
	for k, v := range first {
		if w.Cloud.Objects()[k].Version != v {
			again++
		}
	}
	t.Logf("実際: 止める前=%d 個、残りが届くまで=%s（%v）、置き直した=%d 個", len(first), took, ok, again)
	if len(first) != 30 || !ok || again != 0 {
		t.Fatal("続きから届けていません")
	}
}

// AC-0013-28：受け取っている途中に除外を足す・指定を外すと、受け取り終えても書かない。
func TestAC_0013_28_StopExclude(t *testing.T) {
	for _, unset := range []bool{false, true} {
		w, a, b := folderPair(t, "k.md", "k")
		b.Offline()
		put(a, F1, "a.log", "ログ", "b.md", "b")
		w.Settle()
		did := false
		b.Trouble.Latency = func(op, key string) time.Duration {
			if op == "get" && strings.HasPrefix(key, "m/") {
				return time.Second
			}
			return 0
		}
		b.Trouble.OnWait = func(string, string, time.Duration) {
			if did {
				return
			}
			did = true
			if unset {
				if _, err := b.List.UnsetLocation("skills", F1); err != nil {
					t.Error(err)
				}
			} else {
				exclude(t, b, "*.log")
			}
			_ = b.Engine.TickWith(application.Received{})
		}
		b.Online()
		w.Step(time.Minute)
		t.Logf("実際: 指定を外した=%v：途中だった=%v、a.log が無い=%v、b.md=%q", unset, did, b.Missing(F1+"/a.log"), mustRead(b, F1+"/b.md"))
		if !did || !b.Missing(F1+"/a.log") || b.Has(F1+"/b.md", "b") == unset {
			t.Fatal("止めた後に書いたか、続けていません")
		}
	}
}

// stuckVault は、中のファイルの送りが、打ち切られるまで終わらない保管庫です。
type stuckVault struct {
	domain.Vault
	ctx     context.Context
	started chan struct{}
	cuts    *int
}

func (v stuckVault) WithContext(ctx context.Context) domain.Vault {
	v.ctx = ctx
	if iv, ok := v.Vault.(domain.InterruptibleVault); ok {
		v.Vault = iv.WithContext(ctx)
	}
	return v
}

func (v stuckVault) Put(key string, b []byte, o domain.PutOptions) (string, error) {
	if !strings.HasPrefix(key, "m/") || v.ctx == nil {
		return v.Vault.Put(key, b, o)
	}
	select {
	case v.started <- struct{}{}:
	default:
	}
	<-v.ctx.Done()
	*v.cuts++
	return "", fmt.Errorf("%w：%w", domain.ErrOffline, v.ctx.Err())
}

// AC-0013-29：送りが終わらなくても、停止と、参加をやめることは 1 分以内に済み、その後は書かない。
func TestAC_0013_29_StopHold(t *testing.T) {
	for name, stop := range map[string]func(t *testing.T, d *rinfra.Device){
		"停止": func(t *testing.T, d *rinfra.Device) {
			if err := d.Engine.RequestHold("更新"); err != nil {
				t.Fatal(err)
			}
		},
		"やめて続ける": func(t *testing.T, d *rinfra.Device) {
			var pq application.ErrPendingQueue
			if err := d.Engine.Leave(false); !errors.As(err, &pq) || pq.Count != 2 {
				t.Fatalf("2 件が示されません：%v", err)
			}
			if err := d.Engine.Leave(true); err != nil {
				t.Fatal(err)
			}
			if d.Engine.Joined() {
				t.Fatal("やめていません")
			}
		},
		"続けない": func(t *testing.T, d *rinfra.Device) {
			var pq application.ErrPendingQueue
			if err := d.Engine.Leave(false); !errors.As(err, &pq) || pq.Count != 2 {
				t.Fatalf("2 件が示されません：%v", err)
			}
			if !d.Engine.Joined() || d.Folder("skills").Left != 2 {
				t.Fatalf("残っていません：%+v", d.Folder("skills"))
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, a, b := folderPair(t, "a.md", "a", "b.md", "b")
			cuts := 0
			v := stuckVault{Vault: a.Engine.Vault, started: make(chan struct{}, 1), cuts: &cuts}
			a.Engine.Vault, a.Engine.SendWait = v, 50*time.Millisecond
			put(a, F1, "a.md", "a2", "b.md", "b2")
			before := memberState(w)
			for range 20 { // 書き終えたと分かるまで。送り受けはまだ始めない
				w.Clock.Advance(500 * time.Millisecond)
				_ = a.Engine.TickWith(application.Received{})
			}
			worked := make(chan struct{})
			go func() { defer close(worked); _, _ = a.Engine.WorkFolders() }()
			select {
			case <-v.started:
			case <-time.After(10 * time.Second):
				t.Fatal("用意：送り始めません")
			}
			start := time.Now()
			stop(t, a)
			took := time.Since(start)
			if name == "続けない" {
				t.Logf("実際: %s：返るまで=%s、加わったまま、残り=%d", name, took.Round(time.Millisecond), a.Folder("skills").Left)
				_ = a.Engine.RequestHold("片付け") // 送りを終わらせる
				<-worked
				return
			}
			select {
			case <-worked:
			default:
				t.Error("進んでいる送り受けが済む前に返りました")
			}
			after := memberState(w)
			b.Write(F1+"/c.md", "後から")
			w.Settle()
			t.Logf("実際: %s：返るまで=%s、打ち切り=%d、保管庫が同じ=%v、後から届いた=%v", name, took.Round(time.Millisecond), cuts, after == before, !a.Missing(F1+"/c.md"))
			if took > time.Minute || cuts == 0 || after != before || !a.Missing(F1+"/c.md") || !b.Has(F1+"/a.md", "a") || !b.Has(F1+"/b.md", "b") {
				t.Fatal("止まった後に書きました")
			}
		})
	}
}

// AC-0013-30：危ないパスの版は書かない。ほかは届く。
func TestAC_0013_30_SafePath(t *testing.T) {
	w, a, b := folderPair(t, "k.md", "k")
	key := ""
	for k := range w.Cloud.Objects() {
		if strings.HasPrefix(k, "m/") {
			key = k
		}
	}
	plain, err := a.Engine.Cipher.Open(w.Cloud.Objects()[key].Data)
	if err != nil {
		t.Fatal(err)
	}
	was := b.FS.Snapshot()
	for i, p := range []string{"../out.md", "/etc/x", "a//b", "./a", "", "正しい.md"} {
		var env map[string]any
		if err := json.Unmarshal(plain, &env); err != nil {
			t.Fatal(err)
		}
		env["q"] = p
		data, _ := json.Marshal(env)
		id := fmt.Sprintf("%064d", i)
		if p != "正しい.md" && p != "" { // そのパスのための名前に置く（名前が合っても、書かない）
			id = string(a.Engine.Cipher.ObjectName(string(domain.FolderMember), string(domain.MemberName("skills", p))))
		}
		if err := w.PutSealed(a, key[:strings.LastIndex(key, "/")+1]+id, data); err != nil {
			t.Fatal(err)
		}
	}
	a.Write(F1+"/ok.md", "届く")
	b.Tolerant = true
	_, ok := w.Until(time.Minute, func() bool { return b.Has(F1+"/ok.md", "届く") })
	w.Step(time.Minute)
	var made []string
	for p := range b.FS.Snapshot() {
		if _, had := was[p]; !had {
			made = append(made, p)
		}
	}
	t.Logf("実際: ほかは届いた=%v、増えたファイル=%q", ok, made)
	if !ok || !slices.Equal(made, []string{F1 + "/ok.md"}) {
		t.Fatal("書いてしまいました")
	}
}

// AC-0013-31：置き場所の途中がリンクなら、その先に書かない。
func TestAC_0013_31_WriteThroughLink(t *testing.T) {
	w, a, b := folderPair(t, "k.md", "k")
	b.FS.Mkdir(OUT)
	b.FS.Links[F1+"/x"] = OUT
	a.Write(F1+"/x/new.md", "new")
	_, ok := w.Until(time.Minute, func() bool { return strings.Contains(skipsOf(b), "x：") })
	w.Step(time.Minute)
	files, _ := b.FS.List(OUT)
	t.Logf("実際: 状態に出た=%v（%q）、外=%v", ok, skipsOf(b), files)
	if !ok || len(files) != 0 || !a.Has(F1+"/x/new.md", "new") {
		t.Fatal("扱いが違います")
	}
}

// AC-0013-32：保管庫のどこにも、名前も中身も平文で出ない。
func TestAC_0013_32_NoPlaintext(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("PC-A", pass)
	put(a, F1, "secret-plan/token.md", "決まった文字列-0123456789", "secret-plan/old.md", "消す文字列-0123456789", "private-1.key", "鍵")
	a.AddFolderWith("skills", []string{"private-*.key"}, F1)
	w.Step(time.Minute)
	a.Remove(F1 + "/secret-plan/old.md")
	w.Step(time.Minute)
	var found []string
	for _, s := range []string{"secret-plan", "token.md", "private-", "skills", "決まった文字列-0123456789", "消す文字列-0123456789"} {
		if w.VaultHasPlain(s) {
			found = append(found, s)
		}
	}
	t.Logf("実際: 保管庫のもの=%v、平文で見つかった=%v", folderObjects(w), found)
	if folderObjects(w)["m"] != 2 || len(found) != 0 {
		t.Fatal("平文があるか、送られていません")
	}
}

// AC-0013-33：常駐が止まっていた PC への通知も、種類ごとに 1 回にまとまる。
func TestAC_0013_33_NotifyLater(t *testing.T) {
	names := []string{"1.md", "2.md", "3.md", "4.md", "5.md"}
	var files []string
	for _, n := range names {
		files = append(files, n, "0")
	}
	w, a, b := folderPair(t, files...)
	b.Offline()
	w.Settle()
	for _, n := range names[:3] {
		a.Write(F1+"/"+n, "A")
	}
	erase(t, a, names[3:]...)
	w.Step(time.Minute)
	a.Stopped = true
	for _, n := range names {
		b.Write(F1+"/"+n, "B")
	}
	w.Settle()
	b.Online()
	w.Step(time.Minute)
	a = w.Restart(a)
	a.Stopped = false
	_, ok := w.Until(2*time.Minute, func() bool { return same(a, F1, "1.md", "B", "3.md", "B", "5.md", "B") })
	w.Step(2 * time.Minute)
	var got []string
	for _, n := range a.Events.Overwrites {
		got = append(got, fmt.Sprintf("%s:%d", n.Kind, n.Files))
	}
	slices.Sort(got)
	t.Logf("実際: 届いた=%v、通知=%q", ok, got)
	if want := []string{string(domain.NoticeDeletionReverted) + ":2", string(domain.NoticeOverwritten) + ":3"}; !ok || !slices.Equal(got, want) {
		t.Fatalf("通知の数が違います：%v のはず", want)
	}
}

// AC-0013-34：使われていて読めなかったファイルが、読めるようになると同時に消えても、消したとはみなさず写し直す。
func TestAC_0013_34_BusyAbsent(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "k.md", "k")
	a.Tolerant = true
	a.FS.Busy[F1+"/a.md"] = true
	w.Step(time.Minute)
	kept := b.Has(F1+"/a.md", "a")
	delete(a.FS.Busy, F1+"/a.md")
	a.Remove(F1 + "/a.md")
	took, ok := w.Until(10*time.Second, func() bool { return a.Has(F1+"/a.md", "a") })
	w.Settle()
	t.Logf("実際: 使われている間は残る=%v、写し直すまで=%s（%v）、PC B の a.md=%q、消した印=%d", kept, took, ok, mustRead(b, F1+"/a.md"), erasedMembers(w))
	if !kept || !ok || !b.Has(F1+"/a.md", "a") || erasedMembers(w) != 0 {
		t.Fatal("扱いが違います")
	}
}

// AC-0013-35：綴りの大小だけが違う 2 つは、区別しない PC では決まった 1 つだけを写す。
func TestAC_0013_35_CaseBoth(t *testing.T) {
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	b.FS.Fold = true
	put(a, F1, "A.md", "大文字", "a.md", "小文字")
	a.AddFolder("skills", F1)
	w.Step(time.Minute)
	shareFolder(t, w, b, F1)
	took, ok := w.Until(2*time.Minute, func() bool { return b.Has(F1+"/A.md", "大文字") && strings.Contains(skipsOf(b), "a.md：") })
	w.Step(time.Minute)
	files, _ := b.FS.List(F1)
	t.Logf("実際: 写るまで=%s（%v）、PC B=%v、飛ばしたもの=%q", took, ok, files, skipsOf(b))
	if !ok || !slices.Equal(files, []string{"A.md"}) || !b.Has(F1+"/A.md", "大文字") || !same(a, F1, "A.md", "大文字", "a.md", "小文字") {
		t.Fatal("扱いが違います")
	}
}

// 保管庫の誤りが続いても、間を空けてやり直し（続けざまに送らない）、誤りになるものがほかのファイルを止めず、直れば届く。
func TestFolderVaultErrorsBackOff(t *testing.T) {
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	w.Settle()
	a.FS.Mkdir(F1)
	a.AddFolder("skills", F1)
	shareFolder(t, w, b, F1)
	w.Settle()
	a.Tolerant = true
	bad, tries, all := map[string]bool{}, 0, false
	a.Trouble.PutErr = func(k string) error {
		if !strings.HasPrefix(k, "m/") {
			return nil
		}
		if len(bad) < 5 {
			bad[k] = true
		}
		if all || bad[k] {
			tries++
			return errors.New("一時的な誤り")
		}
		return nil
	}
	for i := range 15 {
		a.Write(fmt.Sprintf("%s/%02d.md", F1, i), fmt.Sprint(i))
	}
	count := func() int { n, _ := b.FS.List(F1); return len(n) }
	took, ok := w.Until(2*time.Minute, func() bool { return count() == 10 })
	all, tries = true, 0
	a.Write(F1+"/z.md", "z")
	w.Step(2 * time.Minute)
	n := tries
	a.Trouble.PutErr = nil
	took2, ok2 := w.Until(time.Minute, func() bool { return count() == 16 })
	t.Logf("実際: いつも誤りになる 5 個のほかが届くまで=%s（%v）、すべて誤りになる 2 分間に試した回数=%d、直ってから届くまで=%s（%v）", took, ok, n, took2, ok2)
	if !ok || n > 12 || !ok2 {
		t.Fatal("誤りが続いたときのやり直し方が違います")
	}
}
