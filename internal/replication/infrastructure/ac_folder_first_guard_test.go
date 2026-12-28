package infrastructure_test

import (
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

func keptKinds(t *testing.T, d *rinfra.Device, path string) string {
	t.Helper()
	var out []string
	for _, v := range folderVersions(t, d, path) {
		out = append(out, string(v.Kind)+":"+string(v.Maker))
	}
	return strings.Join(out, ",")
}

// REQ-0014-02：選び待ちの間に、ほかの PC が最初の分を送り終えたら、その中身と違うファイルも選ばせる。
func TestFirstMarkTakenWhileAsking(t *testing.T) {
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	put(b, F1, "a.md", "B1", "c.md", "B の c")
	put(b, F2, "a.md", "B2")
	b.AddFolder("skills", F1, F2)
	w.Step(time.Minute)
	was := asked(b)
	put(a, F1, "c.md", "A の c")
	shareFolder(t, w, a, F1)
	w.Until(time.Minute, func() bool { return strings.Contains(memberState(w), "") && len(folderObjects(w)) > 0 })
	w.Step(time.Minute)
	now := asked(b)
	choose(t, b, application.Choice{Location: F1})
	w.Step(80 * time.Second)
	t.Logf("実際: 初めの一覧=%q、送り終えた後の一覧=%q、選んだ後：PC A の c.md=%q", was, now, mustRead(a, F1+"/c.md"))
	check(t, was == "違う：a.md｜無い：" && now == "違う：a.md,c.md｜無い：" && a.Has(F1+"/c.md", "B の c"), "違うファイルが一覧に出ません")
}

// REQ-0014-07・REQ-0013-11：最初の分を送っている途中で動かし直しても、送り終えるまで、ほかの PC は待つ。
func TestFirstBatchSurvivesRestart(t *testing.T) {
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	w.Settle()
	put(a, F1, numbered(120, "A")...)
	put(b, F1, "99.md", "B の 99")
	w.Step(10 * time.Second)
	a.AddFolder("skills", F1)
	w.Step(1500 * time.Millisecond)
	before := len(folderObjects(w))
	w.Restart(a)
	shareFolder(t, w, b, F1)
	w.Until(5*time.Minute, func() bool { return asked(b) != "" || !b.Missing(F1+"/50.md") && waitingFor(b) == "" })
	w.Step(time.Minute)
	t.Logf("実際: 動かし直す前に送った数=%d、PC B の一覧=%q、PC A の 99.md=%q", before, asked(b), mustRead(a, F1+"/99.md"))
	check(t, before < 200 && asked(b) == "違う：99.md｜無い：" && a.Has(F1+"/99.md", "A99"), "送り終える前に比べ終えました")
}

// REQ-0013-02・INV-0105：届いていない書き換えの後に消し、ほかの PC も消していたら、その書き換えも戻せる。
func TestBothErasedKeepsUnsent(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a")
	b.Offline()
	w.Settle()
	b.Write(F1+"/a.md", "v2")
	w.Step(time.Minute)
	b.Remove(F1 + "/a.md")
	w.Step(time.Minute)
	a.Remove(F1 + "/a.md")
	w.Step(time.Minute)
	b.Online()
	w.Step(80 * time.Second)
	got := keptKinds(t, a, "a.md")
	id := ""
	for _, v := range folderVersions(t, a, "a.md") {
		if v.Maker == "PC-B" {
			id = v.ID
		}
	}
	err := a.Engine.RestoreMember("skills", id)
	t.Logf("実際: 戻せる版=%q、戻した結果=%v、a.md=%q", got, err, mustRead(a, F1+"/a.md"))
	check(t, id != "" && err == nil && a.Has(F1+"/a.md", "v2"), "書き換えた中身が残っていません")
}

// INV-0105・POL-0110：自分で外した項目が一覧に戻り、手元のファイルが消えるときは、中身を残して知らせる。
func TestRelistedEraseIsKept(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b")
	c := w.AddDevice("PC-C", pass)
	w.Settle()
	b.Offline()
	w.Settle()
	b.Remove(F1 + "/a.md")
	w.Step(time.Minute)
	b.Stopped = true
	removeItem(t, a, "skills")
	w.Until(time.Minute, func() bool { return !listed(t, c) && len(folderObjects(w)) == 0 })
	w.Settle()
	a.Offline()
	w.Step(time.Minute)
	c.AddFolder("skills")
	w.Step(time.Minute)
	b.Stopped = false
	b.Online()
	w.Step(80 * time.Second)
	a.Online()
	_, gone := w.Until(3*time.Minute, func() bool { return a.Missing(F1 + "/a.md") })
	w.Step(time.Minute)
	t.Logf("実際: PC A から消えた=%v、戻せる版=%q、通知=%d", gone, keptKinds(t, a, "a.md"), a.OverwriteNotices())
	check(t, !gone || keptKinds(t, a, "a.md") != "" && a.OverwriteNotices() > 0, "中身を残さずに消しました")
}

// REQ-0014-05・POL-0147：選んだときに使用中だった置き場所の中身は、読めるようになってから、また選ばせる。
func TestChooseWhileBusy(t *testing.T) {
	for _, shared := range []bool{true, false} {
		w := rinfra.NewWorld()
		a := w.AddDevice("PC-A", pass)
		put(a, F1, "a.md", "a", "b.md", "b")
		a.AddFolder("skills", F1)
		w.Step(30 * time.Second)
		c := w.AddDevice("PC-C", pass)
		c.Tolerant = true
		put(c, F1, "a.md", "C1")
		put(c, F2, "a.md", "C2")
		c.FS.Busy[F2+"/a.md"] = true
		shareFolder(t, w, c, F1)
		if err := c.SetLocation("skills", F2); err != nil {
			t.Fatal(err)
		}
		w.Until(2*time.Minute, func() bool { return asked(c) != "" })
		w.Settle()
		was, pick := asked(c), application.Choice{Location: F1}
		if shared {
			pick = application.Choice{Shared: true}
		}
		choose(t, c, pick)
		w.Step(30 * time.Second)
		empty := false
		for _, v := range folderVersions(t, a, "a.md") {
			empty = empty || v.Size == 0
		}
		c.WriteAt(F2+"/a.md", "C2 新しい", w.Clock.Now())
		delete(c.FS.Busy, F2+"/a.md")
		w.Step(80 * time.Second)
		w.Step(80 * time.Second)
		t.Logf("実際: 共有を選ぶ=%v：初めの一覧=%q、読めた後の一覧=%q、PC A の a.md=%q、空の版=%v", shared, was, asked(c), mustRead(a, F1+"/a.md"), empty)
		check(t, was != "" && asked(c) == "違う：a.md｜無い：" && !a.Has(F1+"/a.md", "C2 新しい") && !empty, "読めなかった中身が、選ばせずに広がりました")
	}
}

// POL-0110：切れている間に同じ PC の中で負けた変更は、動かし直した後でも知らせる。
func TestLostNoticeSurvivesRestart(t *testing.T) {
	w, _, b := folderPair(t, "a.md", "a")
	b.FS.Mkdir(F2)
	if err := b.SetLocation("skills", F2); err != nil {
		t.Fatal(err)
	}
	w.Until(time.Minute, func() bool { return b.Has(F2+"/a.md", "a") })
	w.Settle()
	b.Offline()
	b.Stopped = true
	b.Write(F1+"/a.md", "負け")
	w.Step(30 * time.Second)
	b.Write(F2+"/a.md", "勝ち")
	w.Step(30 * time.Second)
	b.Stopped = false
	w.Restart(b)
	w.Step(30 * time.Second)
	before := b.OverwriteNotices()
	w.Restart(b)
	b.Online()
	w.Step(80 * time.Second)
	t.Logf("実際: 動かし直す前の通知=%d、後の通知=%d、中身=%q", before, b.OverwriteNotices(), mustRead(b, F1+"/a.md"))
	check(t, b.OverwriteNotices() == 1 && b.Has(F1+"/a.md", "勝ち"), "負けたことを知らせていません")
}

// REQ-0013-12・POL-0155：受け取っている間に足した除外に当たるファイルは、書かない。
func TestExcludeWhileReceiving(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a")
	added := false
	b.Trouble.GetErr = func(k string) error {
		if strings.HasPrefix(k, "m/") && !added {
			added = true
			exclude(t, b, "*.log")
		}
		return nil
	}
	a.Write(F1+"/x.log", "記録")
	w.Step(time.Minute)
	t.Logf("実際: 受け取っている間に足した=%v、PC B に無い=%v、PC A に残る=%v", added, b.Missing(F1+"/x.log"), a.Has(F1+"/x.log", "記録"))
	check(t, added && b.Missing(F1+"/x.log") && a.Has(F1+"/x.log", "記録"), "除外したファイルを書きました")
}

// REQ-0012-16：知らせるまでの 1 分は、置き場所を指定するたびに数え直す。
func TestSealedMinuteStartsAtLocation(t *testing.T) {
	w, _, _ := excludedPair(t, []string{"*.key"}, "a.md", "a")
	c := w.AddDevice("PC-C", pass)
	w.Until(time.Minute, func() bool { return listed(t, c) })
	unreadable(t, w, 0)
	w.Settle()
	c.FS.Mkdir(F1)
	set := func() {
		if err := c.SetLocation("skills", F1); err != nil {
			t.Fatal(err)
		}
	}
	set()
	w.Step(30 * time.Second)
	if _, err := c.List.UnsetLocation("skills", F1); err != nil {
		t.Fatal(err)
	}
	steps(w, 10*time.Minute)
	set()
	w.Step(40 * time.Second)
	early := len(c.Events.Folders)
	w.Step(80 * time.Second)
	t.Logf("実際: 指定し直して 40 秒の通知=%d、2 分の通知=%d", early, len(c.Events.Folders))
	check(t, early == 0 && len(c.Events.Folders) == 1, "通知の時期が違います")
}
