package infrastructure_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

func erasedMembers(w *rinfra.World) (n int) {
	for k, o := range w.Cloud.Objects() {
		if strings.HasPrefix(k, "m/") && len(o.Tags) > 0 {
			n++
		}
	}
	return n
}

// AC-0011-41・REQ-0011-08：常駐が止まっている間の書き換えも、動き出したときに数え、外したことに勝つ。
func TestRewriteWhileStopped(t *testing.T) {
	for _, after := range []bool{true, false} {
		w, a, b := folderPair(t, "a.md", "a", "b.md", "b")
		b.Stopped = true
		edit := func() { b.Write(F1+"/a.md", "B の a") }
		if !after {
			edit()
			w.Step(time.Minute)
		}
		removeItem(t, a, "skills")
		w.Step(time.Minute)
		if after {
			edit()
			w.Step(time.Minute)
		}
		b.Stopped = false
		w.Restart(b)
		for range 6 {
			w.Step(30 * time.Second)
		}
		t.Logf("実際: 外した後の書き換え=%v：一覧にある=%v/%v、PC A の a.md=%q", after, listed(t, a), listed(t, b), mustRead(a, F1+"/a.md"))
		check(t, listed(t, a) == after && listed(t, b) == after && a.Has(F1+"/a.md", "B の a") == after, "止まっている間の書き換えの扱いが違います")
	}
}

// REQ-0011-09：つながり直した直後の突き合わせが途中で失敗しても、切れる前の除外で記載に映さない。
func TestStaleExcludeAfterReconnect(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "secret.key", "鍵")
	b.Offline()
	goTo(w, 10, 0)
	exclude(t, a, "*.key")
	goTo(w, 10, 1)
	removeItem(t, a, "skills")
	goTo(w, 10, 5)
	b.Write(F1+"/secret.key", "B の鍵")
	goTo(w, 10, 10)
	b.Tolerant = true
	failed := 0
	b.Trouble.GetErr = func(k string) error {
		if strings.HasPrefix(k, "r/") && failed < 3 {
			failed++
			return errors.New("一時的な誤り")
		}
		return nil
	}
	b.Online()
	came := false
	for range 12 {
		w.Step(20 * time.Second)
		came = came || listed(t, a)
	}
	t.Logf("実際: 誤りの回数=%d、一覧に戻った=%v、一覧にある=%v/%v", failed, came, listed(t, a), listed(t, b))
	check(t, failed > 0 && !came && !listed(t, b), "外した項目が一覧に戻りました")
}

// REQ-0012-05・REQ-0011-15：覚えを読めずに止まっている PC で足した除外も、ほかの PC に届く。
func TestAC_0011_40_ExcludeFromDamaged(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a")
	spoil(t, w, b, nil)
	sent := watchSends(a, b)
	exclude(t, b, "*.key")
	took, ok := w.Until(time.Minute, func() bool { return has(t, a, "*.key") })
	a.Write(F1+"/secret.key", "A の鍵")
	exclude(t, a, "*.tmp")
	back, ok2 := w.Until(time.Minute, func() bool { return has(t, b, "*.tmp") })
	w.Step(2 * time.Minute)
	t.Logf("実際: 止まっている PC の除外が届くまで=%s（%v）、ほかの PC の除外が出るまで=%s（%v）、鍵を送ろうとした回数=%d、PC B の状態=%q", took, ok, back, ok2, sent("A の鍵"), lines(b))
	check(t, ok && ok2 && sent("A の鍵") == 0 && strings.Contains(lines(b), "覚えを読めない"), "除外が届かないまま送りました")
}

// POL-0147：停止の間に消したファイルの時刻は、常駐を動かし直しても、見つけたときのまま。
func TestGoneSurvivesRestart(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b")
	store := &rinfra.StateFile{Path: filepath.Join(t.TempDir(), "state.json")}
	st := a.Engine.State().Clone()
	st.FolderIDs = map[domain.ItemName]string{}
	if err := store.Save(st); err != nil {
		t.Fatal(err)
	}
	a.Engine.Store = store
	w.Restart(a)
	w.Settle()
	if err := a.Engine.RequestHold("新しい版への入れ替えを待っている"); err != nil {
		t.Fatal(err)
	}
	w.Step(time.Minute)
	a.Remove(F1 + "/a.md")
	steps(w, 5*time.Minute)
	b.Write(F1+"/a.md", "b2")
	steps(w, 20*time.Minute)
	a.Engine.Store = &rinfra.StateFile{Path: store.Path}
	w.Restart(a)
	_ = a.Engine.RequestRelease(1 << 40)
	w.Step(80 * time.Second)
	w.Step(80 * time.Second)
	t.Logf("実際: PC A の a.md=%q、PC B の a.md=%q", mustRead(a, F1+"/a.md"), mustRead(b, F1+"/a.md"))
	check(t, a.Has(F1+"/a.md", "b2") && b.Has(F1+"/a.md", "b2"), "後の書き換えが、先に消したことに負けました")
}

// REQ-0007-17・POL-0155：印を比べている間に受け取り終えた新しいファイルも、続きで届く。
func TestLearnSurvivesUnsettled(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a")
	hit := false
	b.Trouble.GetErr = func(k string) error {
		if strings.HasPrefix(k, "m/") && !hit {
			hit = true
			b.Engine.State().MarkUnsettled = true
		}
		return nil
	}
	a.Write(F1+"/new.md", "新しい")
	for range 20 {
		w.Step(500 * time.Millisecond)
	}
	b.Engine.State().MarkUnsettled = false
	took, ok := w.Until(2*time.Minute, func() bool { return b.Has(F1+"/new.md", "新しい") })
	t.Logf("実際: 途中で比べ始めた=%v、届いた=%v（%s）", hit, ok, took)
	check(t, hit && ok, "新しいファイルが届きません")
}

// REQ-0015-01・POL-0151：たくさん消したことを届けている途中でドライブが外れたら、残りは消した印を置かない。
func TestDriveLostWhileErasing(t *testing.T) {
	files := numbered(30, "A")
	w, a, b := drivePair(t, false, files...)
	a.FS.RemoveAll(EXT)
	a.FS.Mkdir(EXT)
	at := 0
	a.Trouble.PutErr = func(k string) error { // 21 個目からは、同じ PC の中でそろえる前に届ける
		if n := erasedMembers(w); strings.HasPrefix(k, "m/") && n >= 21 && at == 0 {
			at = n
			a.FS.Drives[EXT] = "home"
		}
		return nil
	}
	for range 20 { // 常駐と同じく、見回りを待たずに、続きがある限り届ける
		w.Step(500 * time.Millisecond)
		for more := true; more; {
			more, _ = a.Engine.WorkFolders()
		}
	}
	steps(w, 5*time.Minute)
	_, left := b.Read(F1 + "/29.md")
	t.Logf("実際: 外れたときの印=%d、置いた印=%d、PC B に残った最後のファイル=%v", at, erasedMembers(w), left)
	check(t, at == 21 && erasedMembers(w) <= at+1 && left, "外れた後にも消した印を置きました")
}

// AC-0015-02・REQ-0015-01：同じ PC のほかの置き場所から消す前にも、消した側のドライブを確かめる。
func TestDriveLostBeforeLocalErase(t *testing.T) {
	w, a, _ := drivePair(t, false, three...)
	a.FS.Mkdir(F2)
	if err := a.SetLocation("skills", F2); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.Until(2*time.Minute, func() bool { return same(a, F2, three...) }); !ok {
		t.Fatal("用意：L2 にそろいません")
	}
	w.Settle()
	a.Offline()
	w.Settle()
	a.FS.RemoveAll(EXT)
	a.FS.Mkdir(EXT)
	calls := 0
	a.FS.OnDrive = func(root string, _ int) { // 並べる前後の 2 回は同じドライブ
		if root == EXT {
			if calls++; calls == 3 {
				a.FS.Drives[EXT] = "home"
			}
		}
	}
	w.Step(time.Minute)
	t.Logf("実際: 識別を取った回数=%d、L2=%v", calls, same(a, F2, three...))
	check(t, calls >= 3 && same(a, F2, three...), "ほかの置き場所から消えました")
}

// REQ-0016-06：まとめて戻す途中で版を読み出せなければ、止めて残りの数を示し、続きから戻せる。
func TestRestoreReadError(t *testing.T) {
	ten := numbered(10, "A")
	w, a, b := wiped(t, ten...)
	id := versionOf(t, b, "00.md")
	put := 0
	b.Trouble.PutErr = func(k string) error {
		if strings.HasPrefix(k, "m/") {
			put++
		}
		return nil
	}
	b.Trouble.GetErr = func(k string) error {
		if put == 4 && strings.HasPrefix(k, "k/") {
			return errors.New("503 SlowDown")
		}
		return nil
	}
	n1, err := b.Engine.RestoreTogether("skills", id)
	b.Trouble.GetErr = nil
	n2, err2 := b.Engine.RestoreTogether("skills", id)
	_, ok := w.Until(5*time.Minute, func() bool { return same(a, F1, ten...) && same(b, F1, ten...) })
	t.Logf("実際: 1 回目=%d 個（%v）、2 回目=%d 個（%v）、そろった=%v", n1, err, n2, err2, ok)
	check(t, n1 == 4 && err != nil && strings.Contains(err.Error(), "503") && n2 == 6 && err2 == nil && ok, "版が黙って落ちました")
}

// AC-0016-14・REQ-0016-05：この PC に写せる置き場所が無ければ、何も変えずに断り、直し方を示す。
func TestAC_0016_14_RefusedWhenDriveLost(t *testing.T) {
	w, a, b := drivePair(t, false, three...)
	b.Remove(F1 + "/a.md")
	if _, ok := w.Until(2*time.Minute, func() bool { return a.Missing(EXT + "/a.md") }); !ok {
		t.Fatal("用意：消えません")
	}
	w.Settle()
	id := versionOf(t, a, "a.md")
	unplug(a, false)
	w.Step(time.Minute)
	one := a.Engine.RestoreMember("skills", id)
	n, all := a.Engine.RestoreTogether("skills", id)
	plug(a)
	w.Step(80 * time.Second)
	w.Step(80 * time.Second)
	t.Logf("実際: 1 つ=%v、まとめて=%d 個 %v、つなぎ直した後の a.md：PC A=%v PC B=%v", one, n, all, !a.Missing(EXT+"/a.md"), !b.Missing(F1+"/a.md"))
	check(t, one != nil && all != nil && n == 0 && strings.Contains(one.Error(), "つなぎ直") && strings.Contains(all.Error(), "つなぎ直"), "断られないか、直し方がありません")
	check(t, a.Missing(EXT+"/a.md") && b.Missing(F1+"/a.md"), "断ったのに、後で戻りました")
}

// REQ-0007-17：印の読み取りに応答が無いまま時間がたったら、進んでいる中のファイルの送りを打ち切る。
func TestSilentMarkCutsSend(t *testing.T) {
	w, a, _ := folderPair(t, "a.md", "a")
	cuts := 0
	v := stuckVault{Vault: a.Engine.Vault, started: make(chan struct{}, 1), cuts: &cuts}
	a.Engine.Vault, a.Engine.HoldForUpdate = v, true
	a.Engine.OnMark = func(ev domain.RequiredVersionChanged) { _ = a.Engine.RequestRelease(ev.HoldNumber) } // 印は、いつも問題無い
	put(a, F1, "a.md", "a2")
	for range 20 {
		w.Clock.Advance(500 * time.Millisecond)
		_ = a.Engine.TickWith(application.Received{Done: true})
	}
	worked := make(chan struct{})
	go func() { defer close(worked); _, _ = a.Engine.WorkFolders() }()
	select {
	case <-v.started:
	case <-time.After(10 * time.Second):
		t.Fatal("用意：送り始めません")
	}
	a.Offline()
	start, cut := w.Clock.Now(), false
	for !cut && w.Clock.Now().Sub(start) < 2*time.Minute {
		w.Clock.Advance(500 * time.Millisecond)
		_ = a.Engine.TickWith(application.Received{})
		select {
		case <-worked:
			cut = true
		case <-time.After(time.Millisecond):
		}
	}
	t.Logf("実際: 打ち切った=%v（%s）、打ち切りの数=%d", cut, w.Clock.Now().Sub(start), cuts)
	if !cut {
		_ = a.Engine.RequestHold("片付け")
		<-worked
	}
	check(t, cut && w.Clock.Now().Sub(start) <= time.Minute, "1 分以内に打ち切っていません")
}

// AC-0012-47・E2E-0012：1 つの項目の除外のフォルダーを開けなくても、ほかの項目は写し続ける。
func TestExcludeFolderUnreadable(t *testing.T) {
	w, a, b := excludedPair(t, []string{"*.key"}, "a.md", "a")
	a.AddItem("other", "/home/u/other")
	w.Until(time.Minute, func() bool { return b.ItemState("other") != "" })
	if err := b.SetLocation("other", "/home/u/other"); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	b.Tolerant = true
	b.FS.ListErr = func(dir string) error {
		if strings.HasSuffix(dir, "/skills") {
			return errors.New("permission denied")
		}
		return nil
	}
	a.Write("/home/u/other", "新しい")
	a.Write(F1+"/a.md", "a2")
	_, ok := w.Until(90*time.Second, func() bool { return b.Has("/home/u/other", "新しい") })
	held := b.Has(F1+"/a.md", "a")
	b.FS.ListErr = nil
	_, back := w.Until(2*time.Minute, func() bool { return b.Has(F1+"/a.md", "a2") })
	t.Logf("実際: ほかの項目が届いた=%v、skills は止まっている=%v、直すと届く=%v", ok, held, back)
	check(t, ok && held && back, "ほかの項目まで止まったか、続きが届きません")
}
