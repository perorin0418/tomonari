package infrastructure_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// stuckSend は、次の送りを、release するまで戻らないようにします。
func stuckSend(d *rinfra.Device) (inside <-chan struct{}, release func()) {
	in, out := make(chan struct{}), make(chan struct{})
	var once, done sync.Once
	d.Trouble.PutErr = func(string) error {
		once.Do(func() { close(in) })
		<-out
		return nil
	}
	return in, func() { done.Do(func() { close(out) }) }
}

// doneWithin は、f が limit 以内に戻るかを返します。
func doneWithin(limit time.Duration, f func()) (time.Duration, bool) {
	start, done := time.Now(), make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
		return time.Since(start), true
	case <-time.After(limit):
		return time.Since(start), false
	}
}

func webObserver(d *rinfra.Device, link application.LinkStore, alive func() bool) *application.Observer {
	return d.Engine.NewObserver(application.ObserverConfig{Store: d.Engine.Store, Link: link, Alive: alive, BadEntries: d.List.PeekHasBadEntry})
}

// AC-0XFB3YT0-11-FOLLOW
func TestAC_0XFB3YT0_11_Follow(t *testing.T) {
	w := rinfra.NewWorld()
	d := w.AddDevice("A", "pass")
	d.AddItem("a", "/h/a")
	d.Write("/h/a", "1")
	w.Step(10 * time.Second)
	link := rinfra.LinkFile{Path: filepath.Join(t.TempDir(), "link.json")}
	d.Engine.LinkReport = link
	var mu sync.Mutex
	alive := true
	o := webObserver(d, link, func() bool { mu.Lock(); defer mu.Unlock(); return alive })
	inside, release := stuckSend(d)
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	d.Write("/h/a", "2")
	w.Clock.Advance(time.Minute)
	go func() { ended <- (&application.Daemon{Engine: d.Engine}).Run(ctx) }()
	stop := make(chan struct{})
	defer close(stop)
	go func() { // 書きかけの待ちを越えるように、試験の時計を進める
		for {
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
				w.Clock.Advance(500 * time.Millisecond)
			}
		}
	}()
	select {
	case <-inside:
	case <-time.After(10 * time.Second):
		t.Fatal("送りが始まりません")
	}
	d.Offline()
	took, ok := time.Duration(0), false
	for start := time.Now(); time.Since(start) < 5*time.Second; time.Sleep(100 * time.Millisecond) {
		if h := o.Health(); h.Offline {
			took, ok = time.Since(start), true
			break
		}
	}
	h := o.Health()
	t.Logf("実際: つながっていないになるまで=%s、理由=%q、動いている=%v", took, h.OfflineText, h.Running)
	if !ok || !h.Running || h.OfflineText == "" {
		t.Fatal("送りが止まっている間に、つながっていない様子を読めません")
	}
	mu.Lock()
	alive = false
	mu.Unlock()
	h = o.Health()
	t.Logf("実際: 止めた後の動いている=%v、つながっていない=%v、理由=%q", h.Running, h.Offline, h.OfflineText)
	if h.Running || h.Offline || h.OfflineText != "" || h.NoticesOnly {
		t.Fatal("常駐が止まっているのに、動いているか、保存されたつながりの様子を返しました")
	}
	cancel()
	release()
	<-ended
}

// AC-0XFB3YT0-12-NO-WAIT
func TestAC_0XFB3YT0_12_NoWait(t *testing.T) {
	for _, leftover := range []bool{false, true} {
		w := rinfra.NewWorld()
		d := w.AddDevice("A", "pass")
		d.AddItem("a", "/h/a")
		d.Write("/h/a", "1")
		w.Step(10 * time.Second)
		dir := t.TempDir()
		state := &rinfra.StateFile{Path: filepath.Join(dir, "state.json")}
		var release = func() {}
		ticked := make(chan struct{})
		if leftover { // 参加をやめた書き残し
			d.Offline()
			if err := d.Engine.Leave(true); err != nil {
				t.Logf("実際: やめた答え=%v", err)
			}
			d.Online()
		} else {
			d.Write("/h/a", "2")
			w.Clock.Advance(time.Minute)
		}
		cur, err := d.Engine.Store.Load()
		if err != nil {
			t.Fatal(err)
		}
		if err := state.Save(cur); err != nil {
			t.Fatal(err)
		}
		// 常駐の代わりに、状態のロックを持ったままにする。
		inside := make(chan struct{})
		if leftover {
			hold := make(chan struct{})
			lock := rinfra.FileLock(filepath.Join(dir, "state.lock"))
			unlock, err := lock()
			if err != nil {
				t.Fatal(err)
			}
			d.Engine.Lock = lock
			release = func() { unlock(); close(hold) }
			go func() { close(inside); <-hold; close(ticked) }()
		} else {
			var in <-chan struct{}
			in, release = stuckSend(d)
			go func() {
				defer close(ticked)
				_ = d.Engine.Tick(true)
				w.Clock.Advance(2 * time.Second)
				_ = d.Engine.Tick(true)
			}()
			go func() { <-in; close(inside) }()
		}
		select {
		case <-inside:
		case <-time.After(10 * time.Second):
			t.Fatal("ロックを持つ場面を作れません")
		}
		o := d.Engine.NewObserver(application.ObserverConfig{Store: state, Alive: func() bool { return true }, BadEntries: d.List.PeekHasBadEntry})
		ops, notes, events := len(w.Cloud.Ops), d.BadNotes.Count(), len(d.Events.Overwrites)+len(d.Events.Pendings)
		before := snapshot(t, dir)
		var queue int
		var joined bool
		took, ok := doneWithin(2*time.Second, func() {
			o.Health()
			joined = o.Membership().State == "joined"
			queue = o.QueueLength()
			o.LastFull()
			o.Troubles()
			o.PendingNames()
			_, _ = o.Folders()
			_, _, _ = d.List.Peek()
		})
		t.Logf("実際: 書き残し=%v、応答=%v（%s）、参加=%v、送り待ち=%d、保管庫の操作=%d、通知=%d、状態のファイルの変化=%v",
			leftover, ok, took, joined, queue, len(w.Cloud.Ops)-ops, d.BadNotes.Count()-notes+len(d.Events.Overwrites)+len(d.Events.Pendings)-events, before != snapshot(t, dir))
		if !ok {
			t.Fatal("ロックを持つ常駐に待たされました")
		}
		if joined == leftover || len(w.Cloud.Ops) != ops || d.BadNotes.Count() != notes || len(d.Events.Overwrites)+len(d.Events.Pendings) != events || before != snapshot(t, dir) {
			t.Fatal("読むだけで、保管庫・状態・通知が変わったか、参加の様子が違います")
		}
		release()
		<-ticked
	}
}

// POL-0XFATGNJ（読み込みに失敗したら直前に読めた値を返し、続けて失敗するときは理由を返す）
func TestObserverKeepsLastRead(t *testing.T) {
	w := rinfra.NewWorld()
	d := w.AddDevice("A", "pass")
	d.AddItem("a", "/h/a")
	d.Write("/h/a", "1")
	w.Step(10 * time.Second)
	store := &flakyStore{StateStore: d.Engine.Store}
	o := d.Engine.NewObserver(application.ObserverConfig{Store: store, Alive: func() bool { return true }})
	first := o.Membership()
	store.fail = true
	second, once := o.Membership(), o.Err()
	o.Membership()
	twice := o.Err()
	store.fail = false
	o.Membership()
	t.Logf("実際: 直前の値=%v、1 回目の理由=%v、続けての理由=%v、読めた後=%v", reflect.DeepEqual(first, second), once, twice, o.Err())
	if !reflect.DeepEqual(first, second) || once != nil || twice == nil || !strings.Contains(twice.Error(), "broken") || o.Err() != nil {
		t.Fatal("直前の値か理由が違います")
	}
}

type flakyStore struct {
	application.StateStore
	fail bool
}

func (f *flakyStore) Load() (*application.State, error) {
	if f.fail {
		return nil, fmt.Errorf("broken")
	}
	return f.StateStore.Load()
}

// snapshot は、dir の下のファイルの名前と中身です。
func snapshot(t *testing.T, dir string) string {
	var b strings.Builder
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || strings.HasSuffix(p, ".lock") {
			return err
		}
		data, err := os.ReadFile(p)
		fmt.Fprintf(&b, "%s=%x\n", p, sha256.Sum256(data))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// AC-0XFB3YT0-12-NO-WAIT（常駐が動いているときと画面の見直しの選び待ちは、ロックを取らず、何も書かず、フォルダーの
// 選び待ちも返す）
func TestAC_0XFB3YT0_12_PendingNoWrite(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("A", "pass")
	b := w.AddDevice("B", "pass")
	w.Settle()
	a.Write("/home/a/skills/x.md", "shared")
	a.AddFolder("skills", "/home/a/skills")
	w.Settle()
	b.Write("/home/u/skills/x.md", "local")
	if err := b.SetLocation("skills", "/home/u/skills"); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	dir := t.TempDir()
	state := &rinfra.StateFile{Path: filepath.Join(dir, "state.json")}
	cur, err := b.Engine.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := state.Save(cur); err != nil {
		t.Fatal(err)
	}
	locks := 0
	b.Engine.Lock = func() (func(), error) { locks++; return func() {}, nil }
	o := b.Engine.NewObserver(application.ObserverConfig{Store: state, Alive: func() bool { return true }, Items: b.List.PeekSync})
	ops, before := len(w.Cloud.Ops), snapshot(t, dir)
	rep, err := o.PendingChoices()
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := o.PendingRecorded(nil)
	t.Logf("実際: 選び待ち=%s、覚えだけ=%s、ロック=%d、保管庫への書き込み=%d、状態のファイルの変化=%v、err=%v",
		pendingNamesOf(rep), pendingNamesOf(recorded), locks, len(w.Cloud.Ops)-ops, before != snapshot(t, dir), err)
	if err != nil || pendingNamesOf(rep) != "[skills:x.md]" || pendingNamesOf(recorded) != "[skills:x.md]" {
		t.Fatal("フォルダーの選び待ちを返していません")
	}
	if locks != 0 || len(w.Cloud.Ops) != ops || before != snapshot(t, dir) {
		t.Fatal("読むだけで、ロックを取ったか書いています")
	}
}
