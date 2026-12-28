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

// REQ-0011-09：書かれ続ける大きなファイルがあっても、ほかのファイルを読み終えて、外したことと比べる（後の書き換えが勝つ）。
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
	check(t, n < 12, "読み終えるのを待ったまま、外したことと比べません")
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
	v := b.Folder("skills")
	var notes []string
	for _, n := range v.Notes(false) {
		notes = append(notes, n.Text)
	}
	all := strings.Join(notes, "／")
	t.Logf("実際: 状態=%q、メニュー=%q、通知=%d 件", all, lines(b), len(b.Events.Folders)-before)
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
