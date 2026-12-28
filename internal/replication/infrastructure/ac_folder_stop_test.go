package infrastructure_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"
)

// steps は、長い時間を、常駐が動き続けるように 90 秒以下に分けて進めます。
func steps(w *rinfra.World, d time.Duration) {
	for ; d > 0; d -= 90 * time.Second {
		w.Step(min(d, 90*time.Second))
	}
}

// malform は、保管庫の除外の記載を、形の誤った中身に置き換えます。
func malform(t *testing.T, w *rinfra.World, d *rinfra.Device) {
	t.Helper()
	if _, err := w.BreakExclude(d); err != nil {
		t.Fatal(err)
	}
}

// unreadable は、どの PC の記載とも対応しない、復号できない除外の記載を n 番目の名前で置き、その名前を返します。
func unreadable(t *testing.T, w *rinfra.World, n int) string {
	t.Helper()
	k := excludeObject(t, w)
	at := strings.LastIndex(k, "/") + 1
	k = k[:at] + strings.Repeat(fmt.Sprint(n), len(k)-at)
	overwrite(t, w, k, "復号できない")
	return k
}

// spoil は、d の skills の覚えのファイルを壊して、常駐を動かし直します。meanwhile は、止まっている間にすることです。
func spoil(t *testing.T, w *rinfra.World, d *rinfra.Device, meanwhile func()) {
	t.Helper()
	dir := t.TempDir()
	store := &rinfra.StateFile{Path: filepath.Join(dir, "state.json")}
	st := d.Engine.State().Clone()
	st.FolderIDs = map[domain.ItemName]string{}
	if err := store.Save(st); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "folders", "*.json"))
	if len(files) != 1 {
		t.Fatalf("用意：覚えのファイルが %d 個です", len(files))
	}
	if err := os.WriteFile(files[0], []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if meanwhile != nil {
		meanwhile()
	}
	d.Engine.Store = &rinfra.StateFile{Path: store.Path}
	bad := d.Engine.BadEntries
	w.Restart(d)
	d.Engine.BadEntries = bad
	w.Settle()
	if !strings.Contains(lines(d), "覚えを読めない") {
		t.Fatalf("用意：覚えを読めずに止まっていません：%q", lines(d))
	}
}

// AC-0011-31：まだ知らない除外に当たるファイルだけを書き換えていたら、外した項目は一覧に戻らない。
func TestAC_0011_31_UnknownExclude(t *testing.T) {
	for _, both := range []bool{false, true} {
		w, a, b := folderPair(t, "a.md", "a", "secret.key", "鍵")
		b.Offline()
		goTo(w, 10, 0)
		exclude(t, a, "*.key")
		goTo(w, 10, 1)
		removeItem(t, a, "skills")
		sent := watchSends(a, b)
		goTo(w, 10, 5)
		b.Write(F1+"/secret.key", "B の鍵")
		if both {
			b.Write(F1+"/a.md", "B の a")
		}
		goTo(w, 10, 10)
		b.Online()
		took, ok := w.Until(2*time.Minute, func() bool { return listed(t, a) == both && listed(t, b) == both })
		came := false
		for range 8 {
			w.Step(30 * time.Second)
			came = came || listed(t, a) != both || listed(t, b) != both
		}
		t.Logf("実際: a.md も書き換えた=%v → 2 分以内にそろった=%v（%s）、一覧にある=%v/%v、途中で変わった=%v、鍵を送ろうとした回数=%d", both, ok, took, listed(t, a), listed(t, b), came, sent("B の鍵"))
		check(t, ok && !came && sent("B の鍵") == 0, "外したことの扱いが違うか、鍵を送りました")
	}
}

// AC-0011-32：種類がほかの PC の指定にそろって同期をやめたら、届いていない変更のあった PC にだけ、そのことを知らせる。
func TestAC_0011_32_KindNotice(t *testing.T) {
	w := rinfra.NewWorld()
	b := w.AddDevice("PC-B", pass)
	b.Offline()
	a, c := w.AddDevice("PC-A", pass), w.AddDevice("PC-C", pass)
	put(a, F1, "a.md", "a")
	a.AddFolder("skills", F1)
	shareFolder(t, w, c, F1)
	_, ready := w.Until(3*time.Minute, func() bool { return same(c, F1, "a.md", "a") })
	a.Offline()
	goTo(w, 10, 0)
	a.Write(F1+"/a.md", "a2")
	goTo(w, 10, 5)
	b.Write("/home/u/a.txt", "ファイル")
	b.AddItem("skills", "/home/u/a.txt")
	b.Online()
	goTo(w, 10, 10)
	a.Online()
	steps(w, 3*time.Minute)
	_, kind := itemOf(t, a, "skills")
	var body string
	note := &rinfra.CountingNotifier{}
	for _, e := range a.Events.Overwrites {
		application.NoticeSender{Notify: note.Notify}.OverwriteNoticeRequested(e)
	}
	if n := len(note.Bodies); n > 0 {
		body = note.Bodies[n-1]
	}
	t.Logf("実際: 用意=%v、種類=%s、通知=A %d 回・C %d 回、文=%q、手元=%v", ready, kind, a.OverwriteNotices(), c.OverwriteNotices(), body, same(a, F1, "a.md", "a2"))
	check(t, ready && kind == ssdomain.FileItem && a.OverwriteNotices() == 1 && c.OverwriteNotices() == 0, "通知の回数が違います")
	check(t, strings.Contains(body, "種類") && !strings.Contains(body, "一覧から外され"), "文が事実と違います")
}

// AC-0011-33：覚えを読めない項目は、同じ PC の中も含めて何も写さず、ほかの項目は続ける。
func TestAC_0011_33_MemoryStops(t *testing.T) {
	const L = "/home/u/b.txt"
	w, a, b := folderPair(t, "a.md", "a", "c.md", "c", "d.md", "d")
	a.FS.Mkdir(F2)
	if err := a.SetLocation("skills", F2); err != nil {
		t.Fatal(err)
	}
	a.Write(L, "1")
	a.AddItem("b", L)
	_, ready := w.Until(3*time.Minute, func() bool { return same(a, F2, "a.md", "a", "c.md", "c", "d.md", "d") && b.ItemState("b") != "" })
	if err := b.SetLocation("b", L); err != nil {
		t.Fatal(err)
	}
	w.Until(time.Minute, func() bool { return b.Has(L, "1") })
	spoil(t, w, a, func() {
		a.Remove(F1 + "/a.md")
		a.Write(F1+"/d.md", "d2")
	})
	b.Write(F1+"/c.md", "c2")
	a.Write(L, "2")
	steps(w, 3*time.Minute)
	h := a.Engine.Health()
	kept := same(a, F2, "a.md", "a", "c.md", "c", "d.md", "d") && a.Has(F1+"/c.md", "c") && same(b, F1, "a.md", "a", "d.md", "d")
	t.Logf("実際: 用意=%v、何も写していない=%v、b は届いた=%v、状態=%q、メニュー=%q", ready, kept, b.Has(L, "2"), lines(a), h.Folders)
	check(t, ready && kept && b.Has(L, "2"), "止まり方が違います")
	check(t, strings.Contains(lines(a), "すべて外して"), "直し方が出ません")
	check(t, strings.Contains(h.Folders, "skills"), "メニューに出ません")
}

// AC-0011-34：覚えを読めない項目を外しても、保管庫の中身は残らない。
func TestAC_0011_34_MemoryRemoved(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b", "c.md", "c", "old.md", "古い")
	a.Remove(F1 + "/old.md")
	w.Until(time.Minute, func() bool { return b.Missing(F1 + "/old.md") })
	w.Settle()
	b.Offline()
	spoil(t, w, a, nil)
	before := folderObjects(w)
	removeItem(t, a, "skills")
	took, ok := w.Until(4*time.Minute, func() bool { return len(folderObjects(w)) == 0 })
	t.Logf("実際: 外す前=%v、残り=%v、かかった時間=%s（%v）、手元=%v", before, folderObjects(w), took, ok, same(a, F1, "a.md", "a", "b.md", "b", "c.md", "c"))
	check(t, sum(before) > 3 && ok && same(a, F1, "a.md", "a", "b.md", "b", "c.md", "c"), "保管庫に残ったか、手元が変わりました")
}

// AC-0011-35：置き場所をすべて外して指定し直すと、新しい置き場所として選ばせる。
func TestAC_0011_35_MemoryReset(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a")
	spoil(t, w, a, func() { a.Write(F1+"/a.md", "A の a") })
	if _, err := a.List.UnsetLocation("skills", F1); err != nil {
		t.Fatal(err)
	}
	if err := a.SetLocation("skills", F1); err != nil {
		t.Fatal(err)
	}
	took, ok := w.Until(time.Minute, func() bool { return strings.Contains(asked(a), "a.md") })
	steps(w, 2*time.Minute)
	t.Logf("実際: 選び待ち=%q（%s・%v）、A の手元はそのまま=%v、B はそのまま=%v", asked(a), took, ok, a.Has(F1+"/a.md", "A の a"), b.Has(F1+"/a.md", "a"))
	check(t, ok && a.Has(F1+"/a.md", "A の a") && b.Has(F1+"/a.md", "a"), "選ばせずに変えました")
}

// AC-0011-36：除外が読めずに止まっている PC では、書き換えを数えずに、外したことがすぐ届く。
func TestAC_0011_36_BadExcludeRemoved(t *testing.T) {
	for _, sealed := range []bool{false, true} {
		w, a, b := excludedPair(t, []string{"*.key"}, "a.md", "a")
		if sealed {
			unreadable(t, w, 0)
		} else {
			malform(t, w, a)
		}
		steps(w, 2*time.Minute)
		stopped := !strings.Contains(lines(b), "選ぶまで") && b.Engine.Health().BadEntry
		b.Offline()
		goTo(w, 10, 0)
		removeItem(t, a, "skills")
		goTo(w, 10, 5)
		b.Write(F1+"/a.md", "B の a")
		goTo(w, 10, 10)
		b.Online()
		took, ok := w.Until(time.Minute, func() bool { return !listed(t, b) })
		steps(w, 3*time.Minute)
		t.Logf("実際: 復号できない=%v：止まっていた=%v、外れるまで=%s（%v）、その後の一覧=%v/%v、手元=%v", sealed, stopped, took, ok, listed(t, a), listed(t, b), b.Has(F1+"/a.md", "B の a"))
		check(t, stopped && ok && !listed(t, a) && !listed(t, b) && b.Has(F1+"/a.md", "B の a"), "外したことの扱いが違います")
	}
}

// AC-0011-37：覚えを読めずに止まっている PC でも、ほかの PC で外したことがすぐ届き、保管庫が片付く。
func TestAC_0011_37_MemoryRemovedElsewhere(t *testing.T) {
	w, a, b := folderPair(t, three...)
	spoil(t, w, a, nil)
	a.Offline()
	goTo(w, 10, 0)
	removeItem(t, b, "skills")
	goTo(w, 10, 5)
	a.Write(F1+"/a.md", "A の a")
	goTo(w, 10, 10)
	a.Online()
	took, ok := w.Until(time.Minute, func() bool { return !listed(t, a) })
	steps(w, 3*time.Minute)
	t.Logf("実際: 外れるまで=%s（%v）、その後の一覧=%v/%v、残り=%v、手元=%v", took, ok, listed(t, a), listed(t, b), folderObjects(w), a.Has(F1+"/a.md", "A の a"))
	check(t, ok && !listed(t, a) && !listed(t, b) && len(folderObjects(w)) == 0 && a.Has(F1+"/a.md", "A の a"), "外したことの扱いが違います")
}

// AC-0011-39：覚えを読めない項目の種類が変わったら、覚えを捨てて片付ける。
func TestAC_0011_39_MemoryKind(t *testing.T) {
	w := rinfra.NewWorld()
	b := w.AddDevice("PC-B", pass)
	b.Offline()
	a, c := w.AddDevice("PC-A", pass), w.AddDevice("PC-C", pass)
	put(a, F1, "a.md", "a", "b.md", "b")
	a.AddFolder("skills", F1)
	shareFolder(t, w, c, F1)
	w.Until(3*time.Minute, func() bool { return same(c, F1, "a.md", "a", "b.md", "b") })
	w.Settle()
	c.Offline()
	spoil(t, w, a, nil)
	before := folderObjects(w)
	b.Write("/home/u/a.txt", "ファイル")
	b.AddItem("skills", "/home/u/a.txt")
	b.Online()
	took, ok := w.Until(3*time.Minute, func() bool { return len(folderObjects(w)) == 0 })
	items, _, err := a.List.List()
	marked := err == nil && len(items) == 1 && len(items[0].KindMismatched) == 1
	t.Logf("実際: 前=%v、残り=%v、かかった時間=%s（%v）、種類が合わない印=%v、状態=%q、手元=%v", before, folderObjects(w), took, ok, marked, lines(a), same(a, F1, "a.md", "a", "b.md", "b"))
	check(t, sum(before) > 0 && ok && marked && lines(a) == "" && same(a, F1, "a.md", "a", "b.md", "b"), "片付け方が違います")
}

// AC-0012-39：除外を読めないと気づいた後に置き場所を指定しても、止まって理由が出る。
func TestAC_0012_39_LaterLocation(t *testing.T) {
	for _, sealed := range []bool{false, true} {
		w, a, _ := excludedPair(t, []string{"*.key"}, "a.md", "a")
		c := w.AddDevice("PC-C", pass)
		w.Until(time.Minute, func() bool { return listed(t, c) })
		w.Settle()
		if sealed {
			unreadable(t, w, 0)
		} else {
			malform(t, w, a)
		}
		steps(w, 3*time.Minute)
		notes := func() int { return len(c.Events.Folders) + c.BadNotes.Count() }
		quiet := notes()
		c.FS.Mkdir(F1)
		if err := c.SetLocation("skills", F1); err != nil {
			t.Fatal(err)
		}
		w.Step(50 * time.Second)
		early := notes()
		steps(w, 2*time.Minute+10*time.Second)
		_, problems, _ := c.List.List()
		told := lines(c)
		for _, p := range problems {
			told += p.Reason
		}
		h := c.Engine.Health()
		t.Logf("実際: 復号できない=%v：指定の前の通知=%d、50 秒後=%d、3 分後=%d、中のファイルは無い=%v、状態=%q、形の誤りの印=%v、メニュー=%q", sealed, quiet, early, notes(), c.Missing(F1+"/a.md"), told, h.BadEntry, h.Folders)
		check(t, quiet == 0 && notes() == 1 && (!sealed || early == 0), "通知の回数か時期が違います")
		check(t, c.Missing(F1+"/a.md") && told != "" && h.BadEntry && strings.Contains(h.Folders, "skills") == sealed, "止まっている理由が出ません")
	}
}

// AC-0012-40・AC-0012-43：置き場所の無い PC では、形の誤りを状態に出すだけにし、復号できないことは状態にも出さない。
func TestAC_0012_40_43_NoLocation(t *testing.T) {
	for _, sealed := range []bool{false, true} {
		w, a, _ := excludedPair(t, []string{"*.key"}, "a.md", "a")
		c := w.AddDevice("PC-C", pass)
		w.Until(time.Minute, func() bool { return listed(t, c) })
		w.Settle()
		before := c.Engine.Health()
		if sealed {
			unreadable(t, w, 0)
		} else {
			malform(t, w, a)
		}
		steps(w, 3*time.Minute)
		_, problems, _ := c.List.List()
		after := c.Engine.Health()
		t.Logf("実際: 復号できない=%v：状態の誤り=%d 件・%q、様子が変わった=%v、通知=%d", sealed, len(problems), lines(c), !reflect.DeepEqual(before, after), len(c.Events.Folders)+c.BadNotes.Count())
		check(t, reflect.DeepEqual(before, after) && len(c.Events.Folders)+c.BadNotes.Count() == 0, "トレイか通知に出ました")
		check(t, lines(c) == "" && (len(problems) == 0) == sealed, "状態の出し方が違います")
	}
}

// AC-0012-41：復号できない記載は、1 つごとに 1 回だけ、見つけて 1 分たってから知らせる。
func TestAC_0012_41_OneOfTwo(t *testing.T) {
	w, a, _ := excludedPair(t, []string{"*.key"}, "a.md", "a")
	unreadable(t, w, 0)
	unreadable(t, w, 1)
	steps(w, 3*time.Minute)
	first := len(a.Events.Folders)
	if err := a.Engine.DiscardSealed("skills", a.Folder("skills").Sealed[0]); err != nil {
		t.Fatal(err)
	}
	steps(w, 3*time.Minute)
	second := len(a.Events.Folders)
	unreadable(t, w, 2)
	w.Step(50 * time.Second)
	early := len(a.Events.Folders)
	steps(w, 2*time.Minute+10*time.Second)
	t.Logf("実際: 2 つ見つけて=%d 回、1 つ捨てて=%d 回、増えて 50 秒=%d 回、3 分=%d 回", first, second, early, len(a.Events.Folders))
	check(t, first == 1 && second == 1 && early == 1 && len(a.Events.Folders) == 2, "通知の回数が違います")
}

// REQ-0012-16・POL-0148：1 分たつ前に直れば知らせない。切れる・停止・起動し直しのどれでも、1 分は数え直す。
func TestSealedNoticeCountsAgain(t *testing.T) {
	for what, cut := range map[string]func(w *rinfra.World, a *rinfra.Device){
		"直った": func(w *rinfra.World, a *rinfra.Device) {
			for k := range w.Cloud.Objects() {
				if strings.HasSuffix(k, "0000") {
					_ = rinfra.MemoryVault{Cloud: w.Cloud, Gate: &rinfra.NetGate{}, Clock: &rinfra.DeviceClock{Base: w.Clock}}.Delete(k)
				}
			}
		},
		"切れた": func(w *rinfra.World, a *rinfra.Device) { a.Offline(); w.Step(30 * time.Second); a.Online() },
		"止めた": func(w *rinfra.World, a *rinfra.Device) {
			if err := a.Engine.RequestHold("新しい版に入れ替えるため止めています"); err != nil {
				t.Fatal(err)
			}
			w.Step(30 * time.Second)
			if err := a.Engine.RequestRelease(1 << 40); err != nil {
				t.Fatal(err)
			}
		},
		"起動し直した": func(w *rinfra.World, a *rinfra.Device) { w.Restart(a) },
	} {
		w, a, _ := excludedPair(t, []string{"*.key"}, "a.md", "a")
		unreadable(t, w, 0)
		w.Step(45 * time.Second)
		cut(w, a)
		w.Step(45 * time.Second)
		early := len(a.Events.Folders)
		w.Step(90 * time.Second)
		late := len(a.Events.Folders)
		want := 1
		if what == "直った" {
			want = 0
		}
		t.Logf("実際: %s：45 秒後の通知=%d、さらに 90 秒後=%d", what, early, late)
		check(t, early == 0 && late == want, what+"：1 分の数え方が違います")
	}
}

// AC-0012-42：見せたときから変わった記載は、捨てずに、直ったこと・変わったことを示す。
func TestAC_0012_42_DiscardFixed(t *testing.T) {
	for _, fixed := range []bool{true, false} {
		w, a, b := excludedPair(t, []string{"*.key"}, "a.md", "a", "secret.key", "鍵")
		k := excludeObject(t, w)
		good := string(w.Cloud.Objects()[k].Data)
		unexclude(t, b, "*.key") // 外した印の記載しか無い PC B は、直せない
		w.Until(time.Minute, func() bool { return !has(t, a, "*.key") })
		w.Settle()
		a.Stopped = true
		overwrite(t, w, k, "復号できない")
		w.Settle()
		shown := b.Folder("skills").Sealed
		if len(shown) != 1 {
			t.Fatalf("用意：PC B が復号できないことに気づいていません：%v", shown)
		}
		sent := watchSends(a, b)
		if fixed {
			overwrite(t, w, k, good)
		} else {
			overwrite(t, w, k, "別の、復号できない")
		}
		err := b.Engine.DiscardSealed("skills", shown[0])
		_, there := w.Cloud.Objects()[k]
		again := b.Folder("skills").Sealed
		b.Write(F1+"/secret.key", "B の鍵")
		w.Step(time.Minute)
		t.Logf("実際: 直した=%v：断り=%v、記載が残っている=%v、見せ直す名前=%v（前 %v）、除外=%v", fixed, err, there, again, shown, excludesOf(t, b))
		check(t, err != nil && there, "消してしまいました")
		if fixed {
			check(t, strings.Contains(fmt.Sprint(err), "直って"), "直っていることが示されません")
		} else {
			check(t, len(again) == 1 && again[0] != shown[0] && strings.Contains(fmt.Sprint(err), again[0]) && sent("B の鍵") == 0, "変わった記載が見せ直されません")
		}
	}
}

// AC-0012-42：確かめてから消すまでのわずかな間に直った記載も、消さない。
func TestDiscardRace(t *testing.T) {
	w, a, b := excludedPair(t, []string{"*.key"}, "a.md", "a")
	k := excludeObject(t, w)
	good := string(w.Cloud.Objects()[k].Data)
	unexclude(t, b, "*.key")
	w.Until(time.Minute, func() bool { return !has(t, a, "*.key") })
	w.Settle()
	a.Stopped = true
	overwrite(t, w, k, "復号できない")
	w.Settle()
	name := b.Folder("skills").Sealed[0]
	b.Trouble.DeleteErr = func(string) error { overwrite(t, w, k, good); return nil }
	err := b.Engine.DiscardSealed("skills", name)
	_, there := w.Cloud.Objects()[k]
	t.Logf("実際: 断り=%v、直った記載が残っている=%v", err, there)
	check(t, there && strings.Contains(fmt.Sprint(err), "直って"), "直ったばかりの記載を消しました")
}

// AC-0012-42・POL-0148：ほかの PC が先に捨てていたら、すでに捨てられたことを示し、同期を再開する。
func TestDiscardTwice(t *testing.T) {
	w, a, b := excludedPair(t, []string{"*.key"}, "a.md", "a")
	unreadable(t, w, 0)
	steps(w, 2*time.Minute)
	name := a.Folder("skills").Sealed[0]
	first := a.Engine.DiscardSealed("skills", name)
	second := b.Engine.DiscardSealed("skills", name)
	left := b.Folder("skills").Sealed
	a.Write(F1+"/a.md", "a2")
	_, ok := w.Until(2*time.Minute, func() bool { return b.Has(F1+"/a.md", "a2") })
	t.Logf("実際: 1 台目=%v、2 台目=%v、残り=%v、再開した=%v", first, second, left, ok)
	check(t, first == nil && strings.Contains(fmt.Sprint(second), "すでに捨てられています") && len(left) == 0 && ok, "すでに捨てられたことが示されないか、再開しません")
}

// AC-0012-44：切れている・停止している・置き場所の無い PC では、捨てる操作を断る。
func TestAC_0012_44_DiscardRefused(t *testing.T) {
	w, a, b := excludedPair(t, []string{"*.key"}, "a.md", "a")
	c := w.AddDevice("PC-C", pass)
	w.Until(time.Minute, func() bool { return listed(t, c) })
	k := unreadable(t, w, 0)
	steps(w, 2*time.Minute)
	name := a.Folder("skills").Sealed[0]
	a.Offline()
	w.Settle()
	cut := a.Engine.DiscardSealed("skills", name)
	if err := b.Engine.RequestHold("新しい版に入れ替えるため止めています"); err != nil {
		t.Fatal(err)
	}
	held := b.Engine.DiscardSealed("skills", name)
	none := c.Engine.DiscardSealed("skills", name)
	_, there := w.Cloud.Objects()[k]
	t.Logf("実際: 切れている=%v、停止=%v、置き場所が無い=%v、記載が残っている=%v", cut, held, none, there)
	check(t, cut != nil && held != nil && none != nil && there, "断られません")
	check(t, strings.Contains(fmt.Sprint(none), "置き場所"), "置き場所が無いことが示されません")
}

// AC-0012-45：除外を読めるようになったら、選ぶものが残っていれば、同じ選び待ちに戻る。
func TestAC_0012_45_BackToChoice(t *testing.T) {
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	put(a, F1, "a.md", "a")
	a.AddFolderWith("skills", []string{"*.key"}, F1)
	w.Until(2*time.Minute, func() bool { return folderObjects(w)["m"] == 1 })
	put(b, F1, "a.md", "B の a")
	shareFolder(t, w, b, F1)
	w.Until(2*time.Minute, func() bool { return asked(b) != "" })
	was := asked(b)
	malform(t, w, a)
	steps(w, 3*time.Minute)
	stopped := asked(b)
	exclude(t, a, "*.key")
	took, ok := w.Until(2*time.Minute, func() bool { return asked(b) != "" })
	steps(w, 3*time.Minute)
	t.Logf("実際: 前の選び待ち=%q、止まっている間=%q、直した後=%q（%s・%v）、中身=%v/%v", was, stopped, asked(b), took, ok, a.Has(F1+"/a.md", "a"), b.Has(F1+"/a.md", "B の a"))
	check(t, was != "" && stopped == "" && ok && asked(b) == was && a.Has(F1+"/a.md", "a") && b.Has(F1+"/a.md", "B の a"), "選び待ちに戻りません")
}

// REQ-0016-05：覚えを読めずに止まっている項目では、前の版に戻す操作を断る。
func TestRestoreRefusedWhenMemoryBroken(t *testing.T) {
	w, a, b := folderPair(t, three...)
	erase(t, a, "a.md")
	w.Until(time.Minute, func() bool { return b.Missing(F1 + "/a.md") })
	w.Settle()
	id := versionOf(t, b, "a.md")
	spoil(t, w, b, nil)
	one := b.Engine.RestoreMember("skills", id)
	_, all := b.Engine.RestoreTogether("skills", id)
	t.Logf("実際: 1 つ=%v、まとめて=%v", one, all)
	check(t, one != nil && all != nil && b.Missing(F1+"/a.md"), "断られません")
}

// REQ-0012-10：形の誤った記載を捨てる操作は、了承の間に直っていれば断る。切れている間に捨てたときは、ほかの記載と同じく、
// 後から直した PC があれば直したほうが残る。
func TestDiscardMalformed(t *testing.T) {
	for _, fixedLater := range []bool{false, true} {
		w, a, b := excludedPair(t, []string{"*.key"}, "a.md", "a", "secret.key", "鍵")
		file, err := w.BreakExclude(a)
		if err != nil {
			t.Fatal(err)
		}
		steps(w, 2*time.Minute)
		if fixedLater {
			b.Offline()
			w.Step(time.Minute)
			_, err = b.List.DiscardExclude("skills", file)
			w.Step(time.Minute)
			exclude(t, a, "*.key")
			w.Step(time.Minute)
			b.Online()
		} else {
			exclude(t, a, "*.key")
			w.Until(time.Minute, func() bool { return has(t, b, "*.key") })
			_, err = b.List.DiscardExclude("skills", file)
		}
		sent := watchSends(a, b)
		b.Write(F1+"/secret.key", "B の鍵")
		steps(w, 3*time.Minute)
		t.Logf("実際: 切れている間に捨て、後で直した=%v：捨てる操作=%v、除外=%v/%v、鍵を送ろうとした回数=%d", fixedLater, err, excludesOf(t, a), excludesOf(t, b), sent("B の鍵"))
		check(t, (err == nil) == fixedLater && has(t, a, "*.key") && has(t, b, "*.key") && sent("B の鍵") == 0, "直した除外が失われました")
	}
}
