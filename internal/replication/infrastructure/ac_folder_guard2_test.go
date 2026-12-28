package infrastructure_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// INV-0127・POL-0148：除外の記載は選ばせず、時刻で決める。やめている間に、ほかの PC が除外を外していても止まらない。
func TestExcludeNeverPends(t *testing.T) {
	w, a, b := excludedPair(t, []string{"*.key"}, "a.md", "a")
	if err := b.Engine.Leave(false); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	unexclude(t, a, "*.key")
	w.Step(time.Minute)
	if err := b.Join(); err != nil {
		t.Fatal(err)
	}
	w.Step(80 * time.Second)
	if asked(b) != "" {
		choose(t, b, application.Choice{Location: F1})
	}
	a.Write(F1+"/a.md", "a2")
	_, ok := w.Until(2*time.Minute, func() bool { return b.Has(F1+"/a.md", "a2") })
	t.Logf("実際: 加え直した PC に届いた=%v、除外=%v/%v、PC B の状態=%q", ok, excludesOf(t, a), excludesOf(t, b), lines(b))
	check(t, ok && len(excludesOf(t, a)) == len(excludesOf(t, b)), "除外の記載が決まらず、止まったままです")
}

// INV-0127・POL-0148：切れている間に、同じ指定を両側で足し外ししても、時刻で決まって続く。
func TestExcludeBothSides(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a")
	b.Offline()
	w.Settle()
	exclude(t, a, "*.key")
	w.Step(time.Minute)
	exclude(t, b, "*.key")
	w.Step(10 * time.Second)
	unexclude(t, b, "*.key")
	w.Step(10 * time.Second)
	b.Online()
	w.Step(time.Minute)
	a.Write(F1+"/a.md", "a2")
	_, ok := w.Until(2*time.Minute, func() bool { return b.Has(F1+"/a.md", "a2") })
	t.Logf("実際: 届いた=%v、除外=%v/%v、PC B の状態=%q", ok, excludesOf(t, a), excludesOf(t, b), lines(b))
	check(t, ok && len(excludesOf(t, a)) == len(excludesOf(t, b)), "除外の記載が決まらず、止まったままです")
}

// INV-0148：覚えを読めない項目の置き場所を、端末（別のプロセス）で指定し直しても、同期が始まる。
func TestResetFromTerminal(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a")
	spoil(t, w, b, nil)
	a.Write(F1+"/a.md", "a2")
	w.Step(time.Minute)
	term := w.Terminal(b)
	term.Engine.Store = &rinfra.StateFile{Path: b.Engine.Store.(*rinfra.StateFile).Path}
	b.List.TellUnset(func(name string) error { return term.Engine.PlacesChanged(domain.ItemName(name)) })
	if _, err := b.List.UnsetLocation("skills", F1); err != nil {
		t.Fatal(err)
	}
	if err := b.SetLocation("skills", F1); err != nil {
		t.Fatal(err)
	}
	_, ok := w.Until(2*time.Minute, func() bool { return asked(b) == "違う：a.md｜無い：" })
	t.Logf("実際: 比べ直した=%v、PC B の状態=%q", ok, lines(b))
	check(t, ok, "指定し直しても、同期が始まりません")
}

// REQ-0011-09：書かれ続ける大きなファイルがあっても、待たずに、外したことと比べる（後の書き換えが勝つ）。
func TestUnreadFirst(t *testing.T) {
	w, a, b := folderPair(t, "0.bin", "0", "a.md", "a", "b.md", "b")
	b.Stopped = true
	removeItem(t, a, "skills")
	w.Step(time.Minute)
	b.Stopped = false
	w.Restart(b)
	b.FS.OnRead = func(p string) {
		if strings.HasSuffix(p, "0.bin") {
			time.Sleep(1100 * time.Millisecond)
		}
	}
	n := 0
	for ; n < 12 && listed(t, a) != listed(t, b); n++ {
		b.Write(F1+"/0.bin", fmt.Sprint("書きかけ", n))
		w.Step(500 * time.Millisecond)
	}
	b.FS.OnRead = nil
	t.Logf("実際: 比べ終えるまでの見回り=%d 回、一覧にある=%v/%v", n, listed(t, a), listed(t, b))
	check(t, n < 12 && listed(t, a) && listed(t, b), "外したことと比べないか、後の書き換えが負けました")
}

// REQ-0014-07：1 秒で読み切れないフォルダーで動かし直しても、並べられない間があっても、最初の分を送り終えるまで、ほかの PC は待つ。
func TestSlowBatchSurvivesRestart(t *testing.T) {
	for _, broken := range []bool{false, true} {
		w := rinfra.NewWorld()
		a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
		w.Settle()
		put(a, F1, numbered(16, "A")...)
		put(b, F1, "15.md", "B の 15")
		w.Step(10 * time.Second)
		a.AddFolder("skills", F1)
		a.Trouble.Latency = func(op, key string) time.Duration {
			if op == "put" && strings.HasPrefix(key, "m/") {
				return 3 * time.Second
			}
			return 0
		}
		w.Until(time.Minute, func() bool { return folderObjects(w)["m"] >= 2 })
		before := folderObjects(w)["m"]
		w.Restart(a)
		if broken {
			a.FS.WalkErr[F1] = errors.New("読めません")
		} else {
			a.FS.OnRead = func(string) { time.Sleep(260 * time.Millisecond) }
		}
		shareFolder(t, w, b, F1)
		w.Step(4 * time.Second)
		waiting := waitingFor(b)
		w.Step(4 * time.Second)
		delete(a.FS.WalkErr, F1)
		w.Until(2*time.Minute, func() bool { return asked(b) != "" || !b.Missing(F1+"/14.md") && waitingFor(b) == "" })
		a.FS.OnRead = nil
		w.Step(time.Minute)
		t.Logf("実際: 並べられない=%v：動かし直す前に送った数=%d、待っている相手=%q、PC B の一覧=%q、PC A の 15.md=%q", broken, before, waiting, asked(b), mustRead(a, F1+"/15.md"))
		check(t, before < 8 && waiting == "PC-A" && asked(b) == "違う：15.md｜無い：" && a.Has(F1+"/15.md", "A15"), "送り終える前に比べ終えました")
	}
}

// POL-0152・REQ-0014-07：初めの読み取りが 1 秒で終わらないフォルダーでも（途中で動かし直しても）、全部を送り終えるまで、ほかの PC は待つ。
func TestSlowFirstRead(t *testing.T) {
	for _, restart := range []bool{false, true} {
		w := rinfra.NewWorld()
		a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
		w.Settle()
		put(a, F1, numbered(8, "A")...)
		put(b, F1, "07.md", "B の 7")
		w.Step(10 * time.Second)
		a.FS.OnRead = func(string) { time.Sleep(260 * time.Millisecond) }
		a.AddFolder("skills", F1)
		shareFolder(t, w, b, F1)
		w.Until(time.Minute, func() bool { return folderObjects(w)["m"] >= 1 })
		before := folderObjects(w)["m"]
		if restart {
			w.Restart(a)
		}
		w.Until(2*time.Minute, func() bool { return asked(b) != "" || !b.Missing(F1+"/06.md") && waitingFor(b) == "" })
		a.FS.OnRead = nil
		w.Step(time.Minute)
		t.Logf("実際: 動かし直した=%v：そのとき送った数=%d、PC B の一覧=%q、PC A の 07.md=%q", restart, before, asked(b), mustRead(a, F1+"/07.md"))
		check(t, asked(b) == "違う：07.md｜無い：" && a.Has(F1+"/07.md", "A7"), "送り終える前に比べ終えました")
	}
}

// INV-0105：届いていない書き換えの後に消し、ほかの PC も書き換えていたら、勝ち負けによらず、その書き換えも戻せる。
func TestErasedUnsentIsKept(t *testing.T) {
	for _, erasedLast := range []bool{false, true} {
		w, a, b := folderPair(t, "a.md", "a")
		b.Offline()
		w.Settle()
		b.Write(F1+"/a.md", "v2")
		w.Step(time.Minute)
		if erasedLast {
			a.Write(F1+"/a.md", "v3")
			w.Step(time.Minute)
		}
		b.Remove(F1 + "/a.md")
		w.Step(time.Minute)
		if !erasedLast {
			a.Write(F1+"/a.md", "v3")
			w.Step(time.Minute)
		}
		b.Online()
		w.Step(80 * time.Second)
		got, err := keptKinds(t, a, "a.md"), error(nil)
		id := ""
		for _, v := range folderVersions(t, a, "a.md") {
			if v.Maker == "PC-B" {
				id = v.ID
			}
		}
		now := mustRead(a, F1+"/a.md")
		if id != "" {
			err = a.Engine.RestoreMember("skills", id)
		}
		t.Logf("実際: 消したのが最後=%v：勝った後の a.md=%q、戻せる版=%q、戻した結果=%v、a.md=%q", erasedLast, now, got, err, mustRead(a, F1+"/a.md"))
		check(t, id != "" && err == nil && a.Has(F1+"/a.md", "v2"), "書き換えた中身が残っていません")
	}
}

// POL-0110：同じファイルが 2 度負けても 1 つと数え、項目を外したら、後で古い知らせを出さない。
func TestLostCountedOnce(t *testing.T) {
	f := &domain.FolderReplica{Item: "skills"}
	f.Lose(domain.NoticeOverwritten, "a.md")
	f.Lose(domain.NoticeOverwritten, "a.md")
	f.Lose(domain.NoticeOverwritten, "b.md")
	n := len(f.Lost[domain.NoticeOverwritten])
	f.Leave(false)
	t.Logf("実際: 数=%d、外した後=%d", n, len(f.Lost))
	check(t, n == 2 && len(f.Lost) == 0, "数え方が違います")
}

// POL-0147：保管庫の 1 つの中身を読み出せなくても、ほかのファイルは届く。
func TestOneUnreadableMember(t *testing.T) {
	for _, late := range []bool{false, true} { // 加わったばかりの PC・そろった後の PC
		w, a, b := folderPair(t, "a.md", "a")
		c := w.AddDevice("PC-C", pass)
		c.Tolerant, b.Tolerant = true, true
		put(a, F1, "bad.md", "読み出せない", "c.md", "c")
		bad := ""
		c.Trouble.GetErr = func(k string) error {
			if k == bad {
				return errors.New("内部の誤り")
			}
			return nil
		}
		b.Trouble.GetErr = c.Trouble.GetErr
		seen := folderObjectKeys(w)
		b.Offline()
		w.Step(time.Minute)
		for _, k := range folderObjectKeys(w) {
			if strings.HasPrefix(k, "m/") && !strings.Contains(strings.Join(seen, " "), k) && bad == "" {
				bad = k
			}
		}
		d := b
		if late {
			d = c
			shareFolder(t, w, c, F1)
		}
		b.Online()
		_, ok := w.Until(2*time.Minute, func() bool { return !d.Missing(F1+"/bad.md") || !d.Missing(F1+"/c.md") })
		w.Step(time.Minute)
		t.Logf("実際: 加わったばかり=%v：届いた=%v、ファイル=%v", late, ok, d.FS.Snapshot())
		check(t, ok && d.Has(F1+"/a.md", "a"), "1 つ読めないと、ほかも届きません")
	}
}

func folderObjectKeys(w *rinfra.World) (out []string) {
	for k := range w.Cloud.Objects() {
		out = append(out, k)
	}
	return out
}

// REQ-0013-02：並べた後、読むまでの間に消えたファイルは、消したこととして届く。
func TestVanishedBeforeRead(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b")
	gone := false
	a.FS.OnRead = func(p string) {
		if strings.HasSuffix(p, "a.md") && !gone {
			gone = true
			a.Remove(p)
		}
	}
	a.Write(F1+"/a.md", "a2")
	w.Until(time.Minute, func() bool { return gone })
	b.Write(F1+"/b.md", "b2")
	w.Step(80 * time.Second)
	t.Logf("実際: 読む直前に消えた=%v、a.md が無い=%v/%v、後回し=%q", gone, a.Missing(F1+"/a.md"), b.Missing(F1+"/a.md"), skipsOf(a))
	check(t, gone && a.Missing(F1+"/a.md") && b.Missing(F1+"/a.md") && skipsOf(a) == "", "消したことが届かないか、書き戻しました")
}

// POL-0140：ロックを取っている間の読み取りが終わらなくても、印を読めなくなったら 1 分以内に打ち切る。
func TestLockedReadIsCut(t *testing.T) {
	w, a, _ := folderPair(t, "a.md", "a")
	a.Engine.HoldForUpdate = true
	a.Engine.OnMark = func(ev domain.RequiredVersionChanged) { _ = a.Engine.RequestRelease(ev.HoldNumber) }
	put(a, F1, "a.md", "a2")
	for range 20 {
		w.Clock.Advance(500 * time.Millisecond)
		_ = a.Engine.TickWith(application.Received{Done: true})
	}
	slow, cuts, start := false, a.Trouble.Cuts, w.Clock.Now()
	a.Trouble.Latency = func(op, key string) time.Duration {
		if op == "get" && strings.HasPrefix(key, "r/") {
			slow = true
			return 10 * time.Minute
		}
		return 0
	}
	a.Trouble.OnWait = func(string, string, time.Duration) {
		a.Trouble.MarkErr = errors.New("権限がありません")
		a.Trouble.Tick()
		a.Trouble.Tick()
	}
	for more := true; more && !slow; {
		more, _ = a.Engine.WorkFolders()
	}
	took := w.Clock.Now().Sub(start)
	t.Logf("実際: 読み取りが長引いた=%v、打ち切るまで=%s、打ち切り=%d", slow, took, a.Trouble.Cuts-cuts)
	check(t, slow && a.Trouble.Cuts > cuts && took <= time.Minute, "1 分以内に打ち切っていません")
}

// REQ-0011-15・POL-0148：覚えを読めない項目でも、復号できない除外の記載があることを、表示と通知で示す。
func TestSealedOnDamaged(t *testing.T) {
	w, _, b := excludedPair(t, []string{"*.key"}, "a.md", "a")
	spoil(t, w, b, nil)
	before := len(b.Events.Folders)
	unreadable(t, w, 0)
	steps(w, 3*time.Minute)
	told := len(b.Events.Folders) - before
	if err := b.Engine.Load(); err != nil { // 別のプロセスが状態のファイルを書き換えたときと同じ、読み直し
		t.Fatal(err)
	}
	steps(w, 3*time.Minute)
	v := b.Folder("skills")
	var notes []string
	for _, n := range v.Notes(false) {
		notes = append(notes, n.Text)
	}
	all := strings.Join(notes, "／")
	t.Logf("実際: 状態=%q、メニュー=%q、通知=%d 件、読み直した後=%d 件", all, lines(b), told, len(b.Events.Folders)-before)
	check(t, strings.Contains(all, "覚えを読めない") && strings.Contains(all, "除外") && strings.Contains(lines(b), "共有の中身から読めない") && len(b.Events.Folders)-before == 1, "除外の記載を読めないことが示されません")
}

// REQ-0013-01：書ける長さぎりぎりの名前のファイルも書ける。
func TestLongName(t *testing.T) {
	root := t.TempDir()
	name := strings.Repeat("n", 250)
	err := rinfra.OSFS{Home: root}.WriteIn(root, name, []byte("x"), time.Time{}, nil)
	files, _ := filepath.Glob(filepath.Join(root, "*"))
	t.Logf("実際: 誤り=%v、ファイルの数=%d", err, len(files))
	check(t, err == nil && len(files) == 1 && filepath.Base(files[0]) == name, "長い名前のファイルを書けません")
}

// REQ-0007-17：中のファイルの送りの途中で、印の読み取りに 1 回だけ応答が無くても、送りを打ち切らない。
func TestOneSilentMarkKeepsSend(t *testing.T) {
	w, a, _ := folderPair(t, "a.md", "a")
	cuts := 0
	v := stuckVault{Vault: a.Engine.Vault, started: make(chan struct{}, 1), cuts: &cuts}
	a.Engine.Vault, a.Engine.HoldForUpdate = v, true
	a.Engine.OnMark = func(ev domain.RequiredVersionChanged) { _ = a.Engine.RequestRelease(ev.HoldNumber) }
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
	a.Trouble.MarkHang = true
	gets, cut, silent := a.Trouble.MarkGets, false, 0
	for start := w.Clock.Now(); !cut && w.Clock.Now().Sub(start) < 2*time.Minute; {
		w.Clock.Advance(500 * time.Millisecond)
		_ = a.Engine.TickWith(application.Received{})
		if a.Trouble.MarkHang && a.Trouble.MarkGets > gets {
			a.Trouble.MarkHang, silent = false, silent+1
		}
		select {
		case <-worked:
			cut = true
		case <-time.After(time.Millisecond):
		}
	}
	t.Logf("実際: 応答の無かった読み取り=%d 回、打ち切った=%v", silent, cut)
	if !cut {
		_ = a.Engine.RequestHold("片付け")
		<-worked
	}
	check(t, silent == 1 && !cut, "1 回応答が無いだけで打ち切りました")
}

// REQ-0014-04・POL-0147：無くなっていたファイルの、保管庫の中身を続けて読み出せなくても、黙って書き戻さず、読めたときに選ばせる。
func TestMissingUnreadableIsAsked(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b")
	if err := b.Engine.Leave(false); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	b.Remove(F1 + "/a.md")
	w.Step(time.Minute)
	b.Tolerant = true
	b.Trouble.GetErr = func(k string) error {
		if strings.HasPrefix(k, "m/") {
			return errors.New("内部の誤り")
		}
		return nil
	}
	if err := b.Join(); err != nil {
		t.Fatal(err)
	}
	w.Step(time.Minute)
	b.Trouble.GetErr = nil
	w.Step(80 * time.Second)
	was, back := asked(b), !b.Missing(F1+"/a.md")
	choose(t, b, application.Choice{Missing: application.MissingDelete})
	_, gone := w.Until(2*time.Minute, func() bool { return a.Missing(F1 + "/a.md") })
	w.Step(80 * time.Second)
	t.Logf("実際: 読めるようになった後の一覧=%q、選ぶ前に書き戻した=%v、消すを選んだ後：PC A から消えた=%v、残りの選び待ち=%q", was, back, gone, asked(b))
	check(t, was == "違う：｜無い：a.md" && !back && gone && b.Missing(F1+"/a.md") && asked(b) == "", "選ばせずに書き戻しました")
}

// POL-0147・POL-0152：引き継いだ PC で 1 つを読み出せなくても、ほかを送り終えたら、最初の分は終わる。
func TestBatchEndsWithUnreadable(t *testing.T) {
	w := rinfra.NewWorld()
	a, b, c := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass), w.AddDevice("PC-C", pass)
	put(a, F1, "x.md", "x", "z.md", "z")
	put(b, F1, "x.md", "x", "y.md", "y")
	w.Step(10 * time.Second)
	stall(a, 1)
	a.AddFolder("skills", F1)
	w.Until(time.Minute, func() bool { return folderObjects(w)["m"] == 1 })
	sent := ""
	for _, k := range folderObjectKeys(w) {
		if strings.HasPrefix(k, "m/") {
			sent = k
		}
	}
	b.Tolerant = true
	b.Trouble.GetErr = func(k string) error {
		if k == sent {
			return errors.New("内部の誤り")
		}
		return nil
	}
	shareFolder(t, w, b, F1)
	w.Step(5 * time.Second)
	waited := waitingFor(b)
	if err := a.Engine.Leave(true); err != nil {
		t.Fatal(err)
	}
	steps(w, 5*time.Minute) // PC B が引き継いで、送れるものを送り終える
	put(c, F1, "c.md", "c")
	shareFolder(t, w, c, F1)
	_, ok := w.Until(2*time.Minute, func() bool { return c.Has(F1+"/y.md", "y") && waitingFor(c) == "" })
	t.Logf("実際: PC B が待っていた相手=%q、PC C に y.md が届いて待ち終えた=%v、残りの相手=%q", waited, ok, waitingFor(c))
	check(t, waited == "PC-A" && ok, "最初の分が終わらず、待ち続けています")
}

// INV-0105：残した書き換えには、実行権も付いている。
func TestErasedUnsentKeepsExec(t *testing.T) {
	w, a, b := folderPair(t, "run.sh", "v1")
	a.FS.SetExec(F1, "run.sh", true)
	w.Until(time.Minute, func() bool { return b.FS.IsExec(F1 + "/run.sh") })
	w.Settle()
	b.Offline()
	w.Settle()
	b.Write(F1+"/run.sh", "v2")
	w.Step(time.Minute)
	a.Write(F1+"/run.sh", "v3")
	w.Step(time.Minute)
	b.Remove(F1 + "/run.sh")
	w.Step(time.Minute)
	b.Online()
	w.Step(80 * time.Second)
	id := ""
	for _, v := range folderVersions(t, a, "run.sh") {
		if v.Maker == "PC-B" {
			id = v.ID
		}
	}
	err := a.Engine.RestoreMember("skills", id)
	w.Step(time.Minute)
	t.Logf("実際: 戻した結果=%v、run.sh=%q、実行権=%v/%v", err, mustRead(a, F1+"/run.sh"), a.FS.IsExec(F1+"/run.sh"), b.FS.IsExec(F1+"/run.sh"))
	check(t, err == nil && a.Has(F1+"/run.sh", "v2") && a.FS.IsExec(F1+"/run.sh") && b.FS.IsExec(F1+"/run.sh"), "実行権が外れました")
}

// REQ-0013-01：1 時間ごとの計り直しの途中でも、書き換えたファイルを先に読む。
func TestChangedReadBeforeRehash(t *testing.T) {
	w, a, _ := folderPair(t, append(numbered(12, "A"), "z.md", "z")...)
	a.FS.Mkdir(F2)
	if err := a.SetLocation("skills", F2); err != nil {
		t.Fatal(err)
	}
	w.Until(2*time.Minute, func() bool { return a.Has(F2+"/z.md", "z") })
	w.Settle()
	steps(w, 50*time.Minute)
	a.Write(F1+"/z.md", "z2") // いちばん後に読んだファイルになる
	w.Step(20 * time.Second)
	reads := 0
	a.FS.OnRead = func(string) { reads++; time.Sleep(1050 * time.Millisecond) } // 1 回の見回りに 1 つずつ読む
	w.Until(30*time.Minute, func() bool { return reads > 0 })
	before := reads
	a.Write(F1+"/z.md", "z3")
	took, ok := w.Until(20*time.Second, func() bool { return a.Has(F2+"/z.md", "z3") })
	a.FS.OnRead = nil
	t.Logf("実際: 計り直しで読んだ数=%d、その途中で書き換えてから、同じ PC の中で届くまで=%s（%v）", before, took, ok)
	check(t, ok && took <= 5*time.Second, "5 秒以内に届きません")
}

// AC-0011-41：中のファイルを読み終えるのに 1 分を超えても、待たずに、更新時刻で外したことと比べる。
func TestAC_0011_41_SlowRead(t *testing.T) {
	w, a, b := folderPair(t, append(numbered(5, "A"), "z.md", "z")...)
	b.Stopped = true
	removeItem(t, a, "skills")
	w.Step(time.Minute)
	b.Write(F1+"/z.md", "B の z")
	w.Step(time.Minute)
	b.Stopped = false
	w.Restart(b)
	reads := 0
	b.FS.OnRead = func(string) { reads++; time.Sleep(1050 * time.Millisecond) }
	start, back, unread := w.Clock.Now(), time.Duration(0), 0
	for range 4 { // 1 回の見回りに 1 つずつ、15 秒おきに読む
		w.Clock.Advance(15 * time.Second)
		_ = b.Engine.Tick(true)
		_ = a.Engine.Tick(true)
		if back == 0 && listed(t, a) {
			back, unread = w.Clock.Now().Sub(start), 6-reads
		}
	}
	b.FS.OnRead = nil
	w.Step(time.Minute)
	t.Logf("実際: PC A の一覧に戻るまで=%s（そのとき読んでいない数=%d）、一覧にある=%v/%v、PC A の z.md=%q", back, unread, listed(t, a), listed(t, b), mustRead(a, F1+"/z.md"))
	check(t, back > 0 && back <= time.Minute && unread > 0 && listed(t, a) && listed(t, b) && a.Has(F1+"/z.md", "B の z"), "外したことに負けたか、読み終えるのを待ちました")
}

// AC-0013-37：動き出した直後の、読むのに 1 分を超えるフォルダーでも、ほかの PC の書き換えは、ファイル 1 つあたり 1 分以内に届く。
func TestAC_0013_37_RestartSlow(t *testing.T) {
	w, a, b := folderPair(t, append(numbered(5, "A"), "z.md", "z")...)
	b.Stopped = true
	a.Write(F1+"/z.md", "z2")
	w.Step(time.Minute)
	b.Stopped = false
	w.Restart(b)
	b.FS.OnRead = func(string) { time.Sleep(1050 * time.Millisecond) } // 1 回の見回りに 1 つずつ読む
	took := time.Duration(0)
	for took < 6*time.Minute && !b.Has(F1+"/z.md", "z2") {
		w.Clock.Advance(15 * time.Second)
		took += 15 * time.Second
		_ = b.Engine.Tick(true)
	}
	b.FS.OnRead = nil
	t.Logf("実際: 6 個のうち 1 つが届くまで=%s、PC B の z.md=%q", took, mustRead(b, F1+"/z.md"))
	check(t, b.Has(F1+"/z.md", "z2"), "ファイルの数 × 1 分以内に届きません")
}

// AC-0016-14・REQ-0016-05：ほかの PC の最初の分を待っている間は、直し方を示して断り、何も変えない。
func TestAC_0016_14_RefusedWhileWaiting(t *testing.T) {
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	put(a, F1, numbered(6, "A")...)
	put(b, F1, "b.md", "b")
	w.Step(10 * time.Second)
	a.AddFolder("skills", F1)
	stall(a, 3)
	w.Until(time.Minute, func() bool { return folderObjects(w)["m"] == 3 })
	shareFolder(t, w, b, F1)
	w.Step(10 * time.Second)
	before := memberState(w)
	one := b.Engine.RestoreMember("skills", "どれか")
	_, all := b.Engine.RestoreTogether("skills", "どれか")
	t.Logf("実際: 待っている相手=%q、1 つ=%v、まとめて=%v", waitingFor(b), one, all)
	for _, err := range []error{one, all} {
		check(t, err != nil && strings.Contains(err.Error(), "PC-A が最初の分") && strings.Contains(err.Error(), "start-now"), "断られないか、直し方がありません")
	}
	check(t, before == memberState(w), "保管庫が変わりました")
}

// POL-0150：この OS では開けない名前のファイルは、理由を出して飛ばす。
func TestUnopenableName(t *testing.T) {
	w, a, _ := folderPair(t, "a.md", "a")
	a.FS.Windows = true
	a.FS.OnRead = func(p string) {
		if strings.HasSuffix(p, "memo.") {
			a.Remove(p)
		}
	}
	for range 8 {
		a.Write(F1+"/memo.", "x")
		w.Step(500 * time.Millisecond)
	}
	got := skipsOf(a)
	t.Logf("実際: 飛ばしたもの=%q", got)
	check(t, strings.Contains(got, "memo."), "状態に出ません")
}

// POL-0147・POL-0153：保管庫から読めないファイルがある間に、端末のコマンド（別のプロセス）で選んでも、無くなっていたファイルを選ばせずに書き戻さない。
func TestChooseFromTerminalWhileUnreadable(t *testing.T) {
	w, a, b := folderPair(t, "b.md", "b")
	old := w.Cloud.Objects()
	a.Write(F1+"/a.md", "a")
	w.Until(time.Minute, func() bool { return b.Has(F1+"/a.md", "a") })
	w.Settle()
	target := ""
	for k := range w.Cloud.Objects() {
		if _, was := old[k]; !was && strings.HasPrefix(k, "m/") {
			target = k
		}
	}
	if err := b.Engine.Leave(false); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	b.Remove(F1 + "/a.md")
	b.Write(F1+"/b.md", "b2")
	w.Step(time.Minute)
	b.Tolerant = true
	b.Trouble.GetErr = func(k string) error {
		if k == target {
			return errors.New("内部の誤り")
		}
		return nil
	}
	if err := b.Join(); err != nil {
		t.Fatal(err)
	}
	w.Step(time.Minute)
	before := asked(b)
	check(t, target != "", "a.md の置き場所が分かりません")
	choose(t, w.Terminal(b), application.Choice{Shared: true})
	w.Step(80 * time.Second)
	b.Trouble.GetErr = nil
	w.Step(80 * time.Second)
	was, back := asked(b), !b.Missing(F1+"/a.md")
	t.Logf("実際: 選ぶ前の一覧=%q、読めるようになった後の一覧=%q、選ばせずに書き戻した=%v、b.md は共有の中身=%v", before, was, back, b.Has(F1+"/b.md", "b"))
	check(t, before == "違う：b.md｜無い：" && was == "違う：｜無い：a.md" && !back && b.Has(F1+"/b.md", "b"), "選ばせずに書き戻しました")
}

// POL-0153：最初の分を送り始める間に読めるようになった、無くなっていたファイルも、選ばせずに書き戻さない。
func TestMissingReadableWhileMarking(t *testing.T) {
	w, a, b := folderPair(t, "b.md", "b")
	old := w.Cloud.Objects()
	a.Write(F1+"/a.md", "a")
	w.Until(time.Minute, func() bool { return b.Has(F1+"/a.md", "a") })
	w.Settle()
	target := ""
	for k := range w.Cloud.Objects() {
		if _, was := old[k]; !was && strings.HasPrefix(k, "m/") {
			target = k
		}
	}
	if err := b.Engine.Leave(false); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	for k := range w.Cloud.Objects() { // 最初の分の印を無くして、送る前に取らせる
		if strings.HasPrefix(k, "i/") {
			_ = a.Engine.Vault.Delete(k)
		}
	}
	b.Remove(F1 + "/a.md")
	b.Write(F1+"/new.md", "new")
	b.Tolerant = true
	readable, tries := false, 0
	b.Trouble.GetErr = func(k string) error {
		if k == target && !readable {
			return errors.New("内部の誤り")
		}
		return nil
	}
	b.Trouble.PutErr = func(k string) error {
		if strings.HasPrefix(k, "i/") {
			if readable, tries = true, tries+1; tries < 3 {
				return errors.New("内部の誤り")
			}
		}
		return nil
	}
	if err := b.Join(); err != nil {
		t.Fatal(err)
	}
	steps(w, 6*time.Minute)
	t.Logf("実際: 印を取ろうとした回数=%d、一覧=%q、選ばせずに書き戻した=%v、new.md が届いた=%v", tries, asked(b), !b.Missing(F1+"/a.md"), a.Has(F1+"/new.md", "new"))
	check(t, tries >= 3 && asked(b) == "違う：｜無い：a.md" && b.Missing(F1+"/a.md"), "選ばせずに書き戻しました")
}

// REQ-0012-16：復号できない除外の記載がほかにも残っている間は、再開すると示さない。
func TestDiscardedWhileAnotherSealed(t *testing.T) {
	w, a, _ := excludedPair(t, []string{"*.key"}, "a.md", "a")
	k := excludeObject(t, w)
	dir, n := k[:strings.LastIndex(k, "/")+1], len(k)-strings.LastIndex(k, "/")-1
	for _, c := range []string{"0", "1"} {
		overwrite(t, w, dir+strings.Repeat(c, n), "復号できない")
	}
	steps(w, 3*time.Minute)
	v := a.Folder("skills")
	if len(v.Sealed) != 2 {
		t.Fatalf("用意：%v", v.Sealed)
	}
	_ = a.Engine.Vault.Delete(dir + strings.Repeat(v.Sealed[0][:1], n)) // ほかの PC が捨てた
	err := a.Engine.DiscardSealed("skills", v.Sealed[0])
	t.Logf("実際: 文=%v", err)
	check(t, err != nil && strings.Contains(err.Error(), "すでに捨てられて") && !strings.Contains(err.Error(), "再開します"), "再開しないのに、再開すると示しました")
}

// rejoinTwo は、置き場所 F1 と EXT で skills を同期していた PC B が参加をやめ、F1 の a.md を消した場です。
func rejoinTwo(t *testing.T) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b")
	b.FS.Drives[EXT] = "ext"
	b.FS.Mkdir(EXT)
	if err := b.SetLocation("skills", EXT); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.Until(2*time.Minute, func() bool { return b.Has(EXT+"/a.md", "a") && b.Has(EXT+"/b.md", "b") }); !ok {
		t.Fatal("用意：そろいません")
	}
	w.Settle()
	if err := b.Engine.Leave(false); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	b.Remove(F1 + "/a.md")
	return w, a, b
}

// AC-0014-31・POL-0147・POL-0153：無くなっていたファイルを「消す」と選んでも、別の置き場所の書きかけの中身は消さずに、後で選ばせる。
func TestDeleteKeepsUnsettled(t *testing.T) {
	w, _, b := rejoinTwo(t)
	if err := b.Join(); err != nil {
		t.Fatal(err)
	}
	w.Until(2*time.Minute, func() bool { return asked(b) != "" })
	was := asked(b)
	b.Write(EXT+"/a.md", "a2 書きかけ")
	choose(t, b, application.Choice{Missing: application.MissingDelete})
	kept := b.Has(EXT+"/a.md", "a2 書きかけ")
	steps(w, 3*time.Minute)
	t.Logf("実際: 初めの一覧=%q、選んだ直後に残っている=%v、3 分後=%v、その後の一覧=%q", was, kept, b.Has(EXT+"/a.md", "a2 書きかけ"), asked(b))
	check(t, was == "違う：｜無い：a.md" && kept && b.Has(EXT+"/a.md", "a2 書きかけ") && asked(b) == "違う：a.md｜無い：", "書きかけの中身が消えました")
}

// POL-0147：ドライブが外れている間に選んでも、外れている置き場所の、まだ比べていないファイルは、戻ってから選ばせる。
func TestChooseWhileUnplugged(t *testing.T) {
	w, a, b := rejoinTwo(t)
	b.Write(EXT+"/a.md", "a2")
	w.Step(time.Minute)
	b.Tolerant = true
	b.Trouble.GetErr = func(k string) error {
		if strings.HasPrefix(k, "m/") {
			return errors.New("内部の誤り")
		}
		return nil
	}
	if err := b.Join(); err != nil {
		t.Fatal(err)
	}
	w.Step(time.Minute)
	unplug(b, true)
	w.Step(10 * time.Second)
	b.Trouble.GetErr = nil
	steps(w, 2*time.Minute)
	was := asked(b)
	choose(t, b, application.Choice{Missing: application.MissingRestore})
	w.Step(30 * time.Second)
	plug(b)
	steps(w, 3*time.Minute)
	t.Logf("実際: 外れている間の一覧=%q、F1 に戻った=%v、つなぎ直した後の一覧=%q、PC A の a.md=%q", was, b.Has(F1+"/a.md", "a"), asked(b), mustRead(a, F1+"/a.md"))
	check(t, was == "違う：｜無い：a.md" && b.Has(EXT+"/a.md", "a2") && a.Has(F1+"/a.md", "a") && asked(b) == "違う：a.md｜無い：", "選ばせずに、時刻で決めました")
}

// AC-0014-30（選んだ中身を消さない）・INV-0105・POL-0153：片方の置き場所で無くなり、もう片方で違う中身のファイルは、どちらを使うかだけを尋ね、選んだ中身を消さない。
func TestMissingAndDiffersAskOnce(t *testing.T) {
	w, a, b := rejoinTwo(t)
	b.Write(EXT+"/a.md", "a2")
	b.Remove(F1 + "/b.md")
	w.Step(time.Minute)
	if err := b.Join(); err != nil {
		t.Fatal(err)
	}
	w.Until(2*time.Minute, func() bool { return asked(b) != "" })
	was := asked(b)
	choose(t, b, application.Choice{Location: EXT})
	choose(t, b, application.Choice{Missing: application.MissingDelete})
	steps(w, 2*time.Minute)
	t.Logf("実際: 一覧=%q、選んだ a2 がそろった=%v・%v・%v、b.md は消えた=%v・%v、残りの一覧=%q", was, b.Has(F1+"/a.md", "a2"), b.Has(EXT+"/a.md", "a2"), a.Has(F1+"/a.md", "a2"), a.Missing(F1+"/b.md"), b.Missing(EXT+"/b.md"), asked(b))
	check(t, was == "違う：a.md｜無い：b.md" && b.Has(F1+"/a.md", "a2") && b.Has(EXT+"/a.md", "a2") && a.Has(F1+"/a.md", "a2") && a.Missing(F1+"/b.md") && asked(b) == "", "選んだ中身が消えました")
}

// AC-0014-30（共有か、無い置き場所を選ぶ）・POL-0153：違う中身があり、片方の置き場所で無くなっていたファイルで、共有のものを選ぶか、無くなった置き場所を選ぶと、尋ね直さずに共有の中身にそろう。
func TestMissingAndDiffersTakeShared(t *testing.T) {
	for name, pick := range map[string]application.Choice{"共有": {Shared: true}, "無い置き場所": {Location: F1}} {
		w, a, b := rejoinTwo(t)
		b.Write(EXT+"/a.md", "a2")
		w.Step(time.Minute)
		if err := b.Join(); err != nil {
			t.Fatal(err)
		}
		w.Until(2*time.Minute, func() bool { return asked(b) != "" })
		was := asked(b)
		choose(t, b, pick)
		steps(w, 2*time.Minute)
		same := b.Has(F1+"/a.md", "a") && b.Has(EXT+"/a.md", "a") && a.Has(F1+"/a.md", "a")
		t.Logf("実際: %sを選ぶ：初めの一覧=%q、すべて a にそろった=%v、残りの一覧=%q", name, was, same, asked(b))
		check(t, was == "違う：a.md｜無い：" && same && asked(b) == "", "決めたのに、もう一度尋ねました")
	}
}

// AC-0011-43：使用中で読めないファイルも、更新時刻で、外したことと比べる。後に書き換えていれば項目は戻り、前なら外れる。
func TestRemovedWhileBusy(t *testing.T) {
	for _, after := range []bool{true, false} {
		w, a, b := folderPair(t, "a.md", "a", "b.md", "b")
		b.Offline()
		rewrite := func() {
			b.Write(F1+"/a.md", "a2")
			b.FS.Busy[F1+"/a.md"] = true
			w.Step(10 * time.Second)
		}
		if !after {
			rewrite()
		}
		removeItem(t, a, "skills")
		w.Step(10 * time.Second)
		want := "removed"
		if after {
			rewrite()
			want = "listed"
		}
		b.Online()
		at, ok := w.Until(2*time.Minute, func() bool { return a.ItemState("skills") == want && b.ItemState("skills") == want })
		steps(w, 2*time.Minute)
		state := a.ItemState("skills") + "・" + b.ItemState("skills")
		delete(b.FS.Busy, F1+"/a.md")
		_, came := w.Until(2*time.Minute, func() bool { return a.Has(F1+"/a.md", "a2") })
		t.Logf("実際: 外した後に書き換えた=%v：そろうまで=%v（%v）、2 台の状態=%q、PC B の a.md=%q、読めた後に PC A へ届いた=%v", after, at, ok, state, mustRead(b, F1+"/a.md"), came)
		check(t, ok && state == want+"・"+want && b.Has(F1+"/a.md", "a2") && came == after, "使用中のファイルの更新時刻で決まっていません")
	}
}

// REQ-0011-09：更新時刻が未来のファイルが使用中でも、書き換えたことにならず、外した項目は戻らない。
func TestRemovedWhileBusyFuture(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b")
	b.WriteAt(F1+"/a.md", "a", w.Clock.Now().Add(24*time.Hour))
	w.Settle()
	b.FS.Busy[F1+"/a.md"] = true
	steps(w, time.Minute)
	removeItem(t, a, "skills")
	steps(w, 2*time.Minute)
	t.Logf("実際: 2 台の状態=%q・%q", a.ItemState("skills"), b.ItemState("skills"))
	check(t, a.ItemState("skills") == "removed" && b.ItemState("skills") == "removed", "書き換えていないのに、外した項目が戻りました")
}

// REQ-0011-09・E2E-0011：止まっている間に外されていて、動き出した直後にまだ読んでいないファイルがあるとき、
// 外した後に新しいファイルを作っていれば項目は戻り、何もしていなければ、外れて、通知もしない。
func TestUnreadAtStart(t *testing.T) {
	for _, made := range []bool{true, false} {
		w, a, b := folderPair(t, numbered(6, "A")...)
		b.Stopped = true
		removeItem(t, a, "skills")
		w.Step(time.Minute)
		if made {
			b.Write(F1+"/z-new.md", "新しい")
		}
		w.Step(time.Minute)
		b.Stopped = false
		w.Restart(b)
		b.FS.OnRead = func(string) { time.Sleep(1050 * time.Millisecond) } // 1 回の見回りに 1 つずつ読む
		_ = b.Engine.Tick(true)
		b.FS.OnRead = nil
		steps(w, 2*time.Minute)
		ended := b.Overwritten("skills", domain.NoticeSyncEnded)
		t.Logf("実際: 新しいファイルを作った=%v：一覧にある=%v/%v、PC A に届いた=%v、同期をやめた通知=%d", made, listed(t, a), listed(t, b), a.Has(F1+"/z-new.md", "新しい"), ended)
		check(t, listed(t, a) == made && listed(t, b) == made && a.Has(F1+"/z-new.md", "新しい") == made && ended == 0, "動き出した直後の扱いが違います")
	}
}

// AC-0011-44・E2E-0011：まだ送っていない新しいファイルがある間に、それより後に外されたら、同期をやめたことを 1 回知らせる。
func TestNewFileWhenRemoved(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		w, a, b := folderPair(t, "a.md", "a")
		if b.Stopped = stopped; !stopped {
			b.Offline()
		}
		b.Write(F1+"/new.md", "新しい")
		steps(w, time.Minute)
		removeItem(t, a, "skills")
		w.Step(10 * time.Second)
		if b.Stopped = false; stopped {
			w.Restart(b)
		} else {
			b.Online()
		}
		steps(w, 2*time.Minute)
		ended := b.Overwritten("skills", domain.NoticeSyncEnded)
		t.Logf("実際: 止まっていた=%v：2 台の状態=%q・%q、PC B の new.md=%q、同期をやめた通知=%d", stopped, a.ItemState("skills"), b.ItemState("skills"), mustRead(b, F1+"/new.md"), ended)
		check(t, b.ItemState("skills") == "removed" && b.Has(F1+"/new.md", "新しい") && ended == 1, "届いていない新しいファイルがあるのに、知らせません")
	}
}

// AC-0011-44：できて 1 秒たたない一時ファイルは、届いていない変更に数えず、外れても知らせない。
func TestTempFileWhenRemoved(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a")
	b.Stopped = true
	removeItem(t, a, "skills")
	w.Step(time.Minute)
	b.WriteAt(F1+"/tmp.123", "一時", w.Clock.Now().Add(-500*time.Millisecond))
	b.Stopped = false
	w.Restart(b)
	_ = b.Engine.Tick(true)
	b.Remove(F1 + "/tmp.123")
	steps(w, 2*time.Minute)
	ended := b.Overwritten("skills", domain.NoticeSyncEnded)
	t.Logf("実際: 2 台の状態=%q・%q、同期をやめた通知=%d", a.ItemState("skills"), b.ItemState("skills"), ended)
	check(t, a.ItemState("skills") == "removed" && b.ItemState("skills") == "removed" && ended == 0, "一時ファイルを、届いていない変更に数えました")
}
