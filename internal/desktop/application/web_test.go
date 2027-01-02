package application_test

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/desktop/application"
	"github.com/perorin0418/tomonari/internal/desktop/domain"
	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	rpres "github.com/perorin0418/tomonari/internal/replication/presentation"
	sspres "github.com/perorin0418/tomonari/internal/syncset/presentation"
	uapp "github.com/perorin0418/tomonari/internal/update/application"
)

// output は、いくつもの goroutine から書ける端末の出力です。
type output struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.String()
}

// sameExe は、実行ファイルが同じかの答えを差し替えます。
type sameExe func() bool

func (f sameExe) Same() bool { return f() }

// browserPC は、PC の常駐と、同じ PC で動かす別のプロセス（gui-serve）です。
type browserPC struct {
	*rinfra.Device
	t       *testing.T
	w       *rinfra.World
	c       *application.Console
	out     *output
	mu      sync.Mutex
	same    bool
	picked  int
	opened  int
	logText func() (string, error)
	quit    func() error
}

// openBrowser は、d の PC で gui-serve を動かします（cmd/tomonari の組み立てと同じつなぎ方）。
// rereading は、PC の中の状態のファイルと同じに、ほかのプロセスが書き換えていれば読み直させます。
type rereading struct{ rapp.StateStore }

func (rereading) Changed() bool { return true }

func openBrowser(t *testing.T, w *rinfra.World, d *rinfra.Device) *browserPC {
	t.Helper()
	if !d.Settings.Set && d.Engine.Vault != nil {
		d.Settings.Saved, d.Settings.Set = rinfra.TestSettings(), true
	}
	p := &browserPC{Device: d, t: t, w: w, out: &output{}, same: true}
	p.logText = func() (string, error) { return "ログの行\n", nil }
	p.quit = func() error { return nil }
	alive := func() bool { return !d.Stopped }
	term := w.Terminal(d)
	term.Engine.Vault, term.Engine.Notices, term.Engine.Cipher = nil, nil, nil // 保管庫の部品は、gui-serve が自分で用意する
	term.Engine.DaemonRunning = alive
	term.Engine.Store = rereading{term.Engine.Store} // gui-serve は長く動くので、常駐が状態を書くたびに読み直す
	pick := func() (string, error) { p.picked++; return "/picked", nil }
	desk := &application.Desk{
		Engine: term.Engine, Vault: term.Vault, Items: d.List, Sleep: w.Step, LogPath: "/home/u/.config/tomonari/daemon.log",
		Hostname: func() (string, error) { return d.Name, nil },
		OpenFile: func(string) error { p.opened++; return nil }, PickFile: pick, PickFolder: pick,
		Update: func() uapp.Status {
			return uapp.Status{Version: "v1.0.0", Mark: "v1.0.0", Progress: "同期している"}
		},
		Browser: &application.Browser{
			Observe: term.Engine.NewObserver(rapp.ObserverConfig{Store: term.Engine.Store, Alive: alive, Items: d.List.PeekSync, BadEntries: d.List.PeekHasBadEntry}),
			Log:     func() (string, error) { return p.logText() },
			Quit:    func() error { return p.quit() },
		},
	}
	p.c = application.NewConsole(desk, sameExe(func() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.same }), p.out)
	p.c.Every, p.c.Linger = 20*time.Millisecond, 100*time.Millisecond
	if err := p.c.Serve(); err != nil {
		t.Fatal(err)
	}
	return p
}

func (p *browserPC) raw(op string, args map[string]any) string {
	b, _ := json.Marshal(map[string]any{"id": 3, "op": op, "args": args})
	return p.c.Handle(b)
}

func (p *browserPC) call(op string, args map[string]any) map[string]any {
	p.t.Helper()
	return decode(p.t, p.raw(op, args))
}

func (p *browserPC) do(op string, args map[string]any) any {
	p.t.Helper()
	r := p.call(op, args)
	if r["ok"] != true {
		p.t.Fatalf("ブラウザーの %s が断られました：%v", op, r["error"])
	}
	return r["data"]
}

func (p *browserPC) status() map[string]any { return p.do("status", nil).(map[string]any) }

// forbidden は、s にトレイの画面の言い方があれば返します。
func forbidden(s string) string {
	for _, w := range []string{"タスクトレイ", "tomonari.exe", `C:\`, `C:\\`} {
		if strings.Contains(s, w) {
			return w
		}
	}
	return ""
}

// AC-0XFB3YT0-04-ALL-OPS
func TestAC_0XFB3YT0_04_AllOps(t *testing.T) {
	w, _, b := sharing(t)
	p := openBrowser(t, w, b)
	want := slices.Clone(rpres.Commands())
	for _, c := range sspres.Commands() {
		want = append(want, "item "+c)
	}
	var missing []string
	for _, op := range append(want, "status", "log", "quit") {
		// 引数なしで呼ぶ。中身の不足で断るのはよいが、無い操作にはしない。
		if op == "leave" || op == "daemon" || op == "version" && !slices.Contains(application.Operations(), op) {
			continue
		}
		r := p.raw(op, nil)
		if !slices.Contains(application.Operations(), op) || strings.Contains(r, "知らない操作") {
			missing = append(missing, op)
		}
	}
	t.Logf("実際: 端末の操作=%v、画面から呼べないもの=%v", want, missing)
	check(t, len(want) >= 15 && len(missing) == 0 && slices.Contains(application.Operations(), "leave"), "画面から呼べない操作があります")
}

// AC-0XFB3YT0-05-SAME-REFUSAL
func TestAC_0XFB3YT0_05_SameRefusal(t *testing.T) {
	w, a, b := sharing(t)
	p := openBrowser(t, w, b)
	refused := func(p *browserPC, what, op string, args map[string]any, term ...string) {
		t.Helper()
		r := p.call(op, args)
		_, err := (&trayPC{Device: p.Device, t: t, w: w}).terminal("", term...)
		text := ""
		if err != nil {
			text = err.Error()
		}
		t.Logf("実際: %s：画面=%v %q、端末=%q", what, r["ok"], r["error"], text)
		check(t, r["ok"] == false && r["error"] == text && text != "", "%s の断り方が、画面と端末で違います", what)
	}
	refused(p, "名前の決まりに合わない項目", "item add", map[string]any{"name": "a b", "kind": "file"}, "item", "add", "a b")
	p.do("item add", map[string]any{"name": "b", "kind": "file"})
	refused(p, "同じファイルの置き場所", "item set-location", map[string]any{"name": "b", "path": L1}, "item", "set-location", "b", L1)

	c := openBrowser(t, w, w.NewBlankDevice("third"))
	c.do("setup", map[string]any{"bucket": "tomonari-test", "region": "ap-northeast-1", "passphrase": pass})
	refused(c, "使用中の PC の名前", "join", map[string]any{"name": "desk"}, "join", "--name", "desk")

	if err := w.PutOldTombstone(a, "a", w.Clock.Now(), w.Clock.Now(), "v1", "desk", w.Clock.Now()); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	vs := p.do("versions", map[string]any{"name": "a"}).([]any)
	id := vs[0].(map[string]any)["id"].(string)
	a.Stopped, b.Stopped, c.Stopped = true, true, true
	w.Step(30*24*time.Hour + time.Hour)
	refused(p, "30 日を過ぎた版", "restore", map[string]any{"name": "a", "version": id}, "restore", "a", "--version", id)
}

// AC-0XFB3YT0-06-NO-PICKER
func TestAC_0XFB3YT0_06_NoPicker(t *testing.T) {
	w, _, b := sharing(t)
	p := openBrowser(t, w, b)
	screen := p.do("screen", nil).(map[string]any)
	r := p.call("browse", map[string]any{"kind": "file"})
	p.do("item add", map[string]any{"name": "b", "kind": "file"})
	p.do("item set-location", map[string]any{"name": "b", "path": L2})
	loc := p.ItemState("b")
	t.Logf("実際: 画面の種類=%v、窓を開ける=%v、browse=%v %v、選ぶ窓を呼んだ回数=%d、b の状態=%v", screen["kind"], screen["picker"], r["ok"], r["error"], p.picked, loc)
	check(t, screen["kind"] == "ブラウザー" && screen["picker"] == false && r["ok"] == false && p.picked == 0, "選ぶ窓を出しました")
	list := p.raw("item list", map[string]any{"all": true})
	t.Logf("実際: 一覧=%s", list)
	check(t, strings.Contains(list, L2), "打ち込んだパスが置き場所になっていません")
}

// AC-0XFB3YT0-11-FOLLOW
func TestAC_0XFB3YT0_11_ScreenFollows(t *testing.T) {
	w, _, b := sharing(t)
	p := openBrowser(t, w, b)
	first := p.status()
	b.Offline()
	w.Step(3 * time.Second)
	offline := p.status()
	b.Online()
	b.Stopped = true
	stopped := p.status()
	t.Logf("実際: 始め=%v %v、切断=%v %v、停止=%v %v %v", first["title"], first["icon"], offline["title"], offline["icon"], stopped["title"], stopped["icon"], stopped["lines"])
	lines, _ := json.Marshal(stopped["lines"])
	check(t, first["title"] == "同期しています" && offline["title"] == "つながっていません", "切断に追いつきません")
	check(t, stopped["title"] == application.NotRunning && stopped["icon"] != string(domain.IconOK) &&
		!strings.Contains(string(lines), "同期しています") && !strings.Contains(string(lines), "始めています") && strings.Contains(string(lines), "常駐が動いていません"), "常駐が動いていないことが示されません")
}

// AC-0XFB3YT0-12-NO-WAIT
func TestAC_0XFB3YT0_12_ScreenWritesNothing(t *testing.T) {
	w, _, b := sharing(t)
	p := openBrowser(t, w, b)
	before, _ := b.Engine.Store.Load()
	was, _ := json.Marshal(before)
	notes := b.PendingNotices()
	start := time.Now()
	p.status()
	p.do("item list", map[string]any{"all": true})
	took := time.Since(start)
	after, _ := b.Engine.Store.Load()
	now, _ := json.Marshal(after)
	t.Logf("実際: 時間=%s、状態が変わった=%v、通知=%d→%d", took, string(was) != string(now), notes, b.PendingNotices())
	check(t, took < 2*time.Second && string(was) == string(now) && notes == b.PendingNotices(), "読み取りが待ったか、書きました")
}

// AC-0XFB3YT0-13-NOT-SET-UP
func TestAC_0XFB3YT0_13_NotSetUp(t *testing.T) {
	w, _, _ := sharing(t)
	d := w.NewBlankDevice("new")
	p := openBrowser(t, w, d)
	before := p.status()
	p.do("setup", map[string]any{"bucket": "tomonari-test", "region": "ap-northeast-1", "passphrase": pass})
	p.do("join", map[string]any{"name": "new"})
	w.Settle() // 常駐が、保管庫の項目をこの PC へ届ける
	after := p.status()
	list := p.do("item list", map[string]any{"all": true}).(map[string]any)
	t.Logf("実際: 前=%v %v（設定=%v）、後=%v（加わった=%v）、項目=%v", before["title"], before["lines"], before["setUp"], after["title"], after["joined"], list["items"])
	check(t, before["joined"] == false && before["setUp"] == false && len(before["lines"].([]any)) > 0, "理由が示されません")
	check(t, after["joined"] == true && after["setUp"] == true && len(list["items"].([]any)) == 1, "起動し直さずに状態と項目が出ません")
}

// AC-0XFB3YT0-14-REMOVED
func TestAC_0XFB3YT0_14_Removed(t *testing.T) {
	w, a, b := sharing(t)
	if err := a.Engine.RemoveOther("laptop"); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	p := openBrowser(t, w, b)
	s := p.status()
	t.Logf("実際: 外された PC：%v %v（外された=%v）", s["title"], s["lines"], s["removed"])
	check(t, s["removed"] == true, "外されたことが示されません")

	b.Settings.Profiles = map[string]*rinfra.FakeProfile{}
	b.Settings.Saved.Profile = "gone"
	q := openBrowser(t, w, b)
	s = q.status()
	t.Logf("実際: 部品を作れない PC：%v %v", s["title"], s["troubles"])
	troubles, _ := json.Marshal(s["troubles"])
	check(t, strings.Contains(string(troubles), "gone"), "部品を作れない理由が示されません")
}

// rejoining は、置き場所の指定が残ったまま参加をやめ、手元のファイルを変えた PC です。
func rejoining(t *testing.T) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w, a, b := sharing(t)
	if err := b.Engine.Leave(true); err != nil {
		t.Fatal(err)
	}
	b.Stopped = true
	b.Write(L1, "local-a")
	return w, a, b
}

// AC-0XFB3YT0-15-JOIN
func TestAC_0XFB3YT0_15_Join(t *testing.T) {
	w, a, b := rejoining(t)
	p := openBrowser(t, w, b)
	registered, started := b.Autostart.Registered, b.Autostart.Starts
	p.do("join", map[string]any{"name": "laptop"})
	t.Logf("実際: 自動起動の登録=%v→%v、起動=%v→%v", registered, b.Autostart.Registered, started, b.Autostart.Starts)
	check(t, b.Autostart.Registered && b.Autostart.Starts > started, "端末の join と同じように、自動起動の登録と起動をしていません")
	b.Stopped = false                    // 起動を頼まれた常駐が動き出す
	b.Engine.Reconnect = b.Vault.Connect // 起動した常駐は、残した設定から部品を作る
	at := w.Clock.Now()
	got := p.do("await", map[string]any{"names": []string{"a"}}).(map[string]any)
	took := w.Clock.Now().Sub(at)
	items := got["items"].([]any)
	t.Logf("実際: 違うファイル=%v（%s）、後で=%v、比べ待ち=%v", got["items"], took, got["later"], got["waiting"])
	if len(items) != 1 || took > 30*time.Second {
		t.Fatal("30 秒以内に、違うファイルが示されません")
	}
	p.do("choose", map[string]any{"name": "a", "shared": true, "token": items[0].(map[string]any)["token"]})
	w.Settle()
	check(t, b.Has(L1, "v1") && a.Has(L1, "v1"), "選んだとおりになりません")
}

// AC-0XFB3YT0-25-CHOOSE
func TestAC_0XFB3YT0_25_Choose(t *testing.T) {
	w, a, b := sharing(t)
	b.Write(L2, "local")
	a.Write(L2, "shared")
	a.AddItem("c", L2)
	w.Settle()
	const same = "/home/u/same.md"
	a.Write(same, "equal")
	a.AddItem("d", same)
	w.Settle()
	b.Write(same, "equal")
	b.Stopped = true
	p := openBrowser(t, w, b)
	started := b.Autostart.Starts
	p.do("item set-location", map[string]any{"name": "d", "path": same})
	none := p.do("await", map[string]any{"names": []string{"d"}}).(map[string]any)
	t.Logf("実際: 違いの無い項目：違うファイル=%v、後で=%v、比べ待ち=%v", none["items"], none["later"], none["waiting"])
	if len(none["items"].([]any)) != 0 || len(none["waiting"].([]any)) != 0 || none["later"] != nil && none["later"] != "" {
		t.Fatal("違いの無い項目が、比べ待ちに残ります")
	}
	p.do("item set-location", map[string]any{"name": "c", "path": L2})
	at := w.Clock.Now()
	got := p.do("await", map[string]any{"names": []string{"c"}}).(map[string]any)
	took := w.Clock.Now().Sub(at)
	items := got["items"].([]any)
	t.Logf("実際: 違うファイル=%v（%s）、後で=%v、比べ待ち=%v", got["items"], took, got["later"], got["waiting"])
	if len(items) != 1 || took > 30*time.Second {
		t.Fatal("30 秒以内に、違うファイルが示されません")
	}
	p.do("choose", map[string]any{"name": "c", "location": L2, "token": items[0].(map[string]any)["token"]})
	t.Logf("実際: 常駐の起動=%d→%d", started, b.Autostart.Starts)
	check(t, b.Autostart.Starts == started, "常駐を起動しました")
	b.Stopped = false
	w.Settle()
	check(t, a.Has(L2, "local") && b.Has(L2, "local"), "選んだとおりになりません")
}

// AC-0XFB3YT0-26-CHOOSE-LATER
func TestAC_0XFB3YT0_26_ChooseLater(t *testing.T) {
	w, a, b := sharing(t)
	b.Write(L2, "local")
	a.Write(L2, "shared")
	a.AddItem("c", L2)
	w.Settle()
	p := openBrowser(t, w, b)
	b.Offline()
	p.do("item set-location", map[string]any{"name": "c", "path": L2})
	got := p.do("await", map[string]any{"names": []string{"c"}}).(map[string]any)
	later, _ := got["later"].(string)
	t.Logf("実際: 比べ待ち=%v、後で=%q", got["waiting"], later)
	check(t, strings.Contains(later, "状態の画面") && forbidden(later) == "" && len(got["waiting"].([]any)) > 0, "理由と、後で状態の画面から選べることが示されません")
	b.Online()
	w.Settle()
	s := p.status()
	list := p.do("pending", nil).(map[string]any)["items"].([]any)
	t.Logf("実際: 選び待ち=%v、一覧=%d 件", s["pending"], len(list))
	if s["pending"] != 1.0 || len(list) != 1 {
		t.Fatal("状態の画面から選べません")
	}
	p.do("choose", map[string]any{"name": "c", "shared": true, "token": list[0].(map[string]any)["token"]})
	w.Settle()
	check(t, b.Has(L2, "shared"), "選んだとおりになりません")
}

// AC-0XFB3YT0-16-QUIT
func TestAC_0XFB3YT0_16_ScreenQuit(t *testing.T) {
	w, _, b := sharing(t)
	p := openBrowser(t, w, b)
	asked := 0
	p.quit = func() error { asked++; return nil }
	got := p.do("quit", nil).(map[string]any)
	b.Stopped = true
	s := p.status()
	t.Logf("実際: 答え=%v、頼んだ回数=%d、その後の状態=%v", got["text"], asked, s["title"])
	check(t, got["text"] == application.QuitAsked && asked == 1 && s["title"] == application.NotRunning, "終了を頼めないか、状態が出ません")
	tray := withTray(t, w, b)
	r := tray.call("quit", nil)
	t.Logf("実際: トレイの画面の quit=%v %v", r["ok"], r["error"])
	check(t, r["ok"] == false, "トレイの画面の操作が増えました")
}

// AC-0XFB3YT0-19-OLD-EXE
func TestAC_0XFB3YT0_19_ScreenOldExe(t *testing.T) {
	w, _, b := sharing(t)
	p := openBrowser(t, w, b)
	p.c.Linger = 300 * time.Millisecond
	ended := make(chan error, 1)
	go func() { ended <- p.c.Run(context.Background()) }()
	p.mu.Lock()
	p.same = false
	p.mu.Unlock()
	rm, st := p.call("item remove", map[string]any{"name": "a"}), p.call("status", nil)
	t.Logf("実際: item remove=%v %v、status=%v、端末=%q、項目=%v", rm["ok"], rm["error"], st["error"], p.out, p.ItemState("a"))
	check(t, rm["ok"] == false && rm["error"] == application.ReplacedText && st["error"] == application.ReplacedText && st["ask"] == "replaced", "断っていません")
	check(t, p.ItemState("a") != "" && strings.Contains(p.out.String(), "実行ファイルが置き換わった"), "項目が消えたか、端末に出ていません")
	select {
	case err := <-ended:
		t.Logf("実際: 終わった=true、誤り=%v、状態=%v", err, p.c.State())
		check(t, err == nil && p.c.State() == domain.WebExited, "終わり方が違います")
	case <-time.After(time.Minute):
		t.Fatal("1 分以内に終わりません")
	}
}

// AC-0XFB3YT0-20-SHUTDOWN
func TestAC_0XFB3YT0_20_Shutdown(t *testing.T) {
	w, _, b := sharing(t)
	if err := w.PutOldTombstone(b, "a", w.Clock.Now(), w.Clock.Now(), "old", "desk", w.Clock.Now()); err != nil {
		t.Fatal(err)
	}
	p := openBrowser(t, w, b)
	version := p.do("versions", map[string]any{"name": "a"}).([]any)[0].(map[string]any)["id"].(string)
	state := func() string {
		st, err := b.Engine.Store.Load()
		if err != nil {
			t.Fatal(err)
		}
		j, _ := json.Marshal(st)
		return string(j)
	}
	before := state()
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan string, 1)
	var once sync.Once
	b.Trouble.PutErr = func(string) error {
		once.Do(func() { close(entered); <-release })
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- p.c.Run(ctx) }()
	go func() { done <- p.raw("restore", map[string]any{"name": "a", "version": version}) }()
	select {
	case <-entered:
	case answer := <-done:
		t.Fatal("戻す操作が、保管庫へ送らずに終わりました：", answer)
	}
	cancel()
	time.Sleep(100 * time.Millisecond)
	later := p.call("item remove", map[string]any{"name": "a"})
	early := len(ended) > 0
	close(release)
	answer, err := <-done, <-ended
	content, _ := b.Read(L1)
	saved := state() != before
	t.Logf("実際: 後の操作=%v %v、先に終わった=%v、進行中の答え=%s、手元の中身=%q、状態を保存した=%v、終わり=%v、端末=%q", later["ok"], later["error"], early, answer, content, saved, err, p.out)
	check(t, later["ok"] == false && later["error"] == application.ClosingText && !early && saved && content == "old" && strings.Contains(answer, `"ok":true`) && err == nil && p.ItemState("a") != "", "進行中の操作を終えるまで待っていないか、新しい操作を受け付けました")
}

// AC-0XFB3YT0-21-LOG
func TestAC_0XFB3YT0_21_ScreenLog(t *testing.T) {
	w, _, b := sharing(t)
	p := openBrowser(t, w, b)
	got := p.do("log", nil).(map[string]any)
	t.Logf("実際: ログの答え=%v、OS のアプリを開いた回数=%d", got, p.opened)
	check(t, got["text"] == "ログの行\n" && p.opened == 0, "ログが答えに入っていないか、アプリを開きました")
}

// AC-0XFB3YT0-22-TEXT
func TestAC_0XFB3YT0_22_Text(t *testing.T) {
	w, _, b := sharing(t)
	p := openBrowser(t, w, b)
	answers := map[string]string{}
	answers["screen"] = p.raw("screen", nil)
	screen := p.do("screen", nil).(map[string]any)
	t.Logf("実際: 入力例=%v %v", screen["fileExample"], screen["folderExample"])
	check(t, strings.HasPrefix(screen["fileExample"].(string), "/") && strings.HasPrefix(screen["folderExample"].(string), "/"), "入力例が / で始まりません")

	d := w.NewBlankDevice("new")
	q := openBrowser(t, w, d)
	answers["join 前"] = q.raw("status", nil)
	q.do("setup", map[string]any{"bucket": "tomonari-test", "region": "ap-northeast-1", "passphrase": pass})
	d.Write(L1, "mine")
	q.do("join", map[string]any{"name": "new"})
	answers["join 後"] = q.raw("status", nil)
	answers["set-location"] = q.raw("item set-location", map[string]any{"name": "a", "path": L1})
	answers["await"] = q.raw("await", map[string]any{"names": []string{"a"}})
	answers["相対パス"] = q.raw("item set-location", map[string]any{"name": "a", "path": "x.md"})
	answers["一覧"] = q.raw("item list", map[string]any{"all": true})
	// 形の誤った記載の直し方も、画面の言い方にする。
	d.Write(rinfra.EntryDir+"/a.json", "{")
	answers["誤った記載"] = q.raw("item list", map[string]any{"all": true})
	for k, v := range answers {
		t.Logf("実際: %s=%s", k, v)
		check(t, forbidden(v) == "", "%s に「%s」があります", k, forbidden(v))
	}
	tray := withTray(t, w, b)
	ts := tray.do("screen", nil).(map[string]any)
	t.Logf("実際: トレイの画面=%v", ts)
	check(t, ts["kind"] == "トレイ" && ts["picker"] == true && strings.Contains(ts["anotherPC"].(string), "タスクトレイ") && strings.HasPrefix(ts["fileExample"].(string), `C:\`), "トレイの画面の文が変わりました")
}

func TestAC_0XFB3YT0_25_ChooseFolder(t *testing.T) {
	const dirA, dirB = "/home/a/skills", "/home/u/skills"
	w, a, b := sharing(t)
	a.Write(dirA+"/x.md", "shared")
	a.AddFolder("skills", dirA)
	w.Settle()
	b.Write(dirB+"/x.md", "local")
	b.Stopped = true
	p := openBrowser(t, w, b)
	started := b.Autostart.Starts
	p.do("item set-location", map[string]any{"name": "skills", "path": dirB})
	at := w.Clock.Now()
	got := p.do("await", map[string]any{"names": []string{"skills"}}).(map[string]any)
	took := w.Clock.Now().Sub(at)
	items := got["items"].([]any)
	content, _ := b.Read(dirB + "/x.md")
	t.Logf("実際: 違うファイル=%d 件（%s）、比べ待ち=%v、手元の中身=%q、常駐の起動=%d→%d", len(items), took, got["waiting"], content, started, b.Autostart.Starts)
	check(t, len(items) == 1 && took <= 30*time.Second, "30 秒以内に、違うファイルが示されません")
	check(t, content == "local" && b.Autostart.Starts == started, "選ぶ前に書き換えたか、常駐を起動しました")
}

// AC-0XFB3YT0-26-CHOOSE-LATER（常駐が動いていないときに比べ終わらなければ、後で画面が比べる）
func TestAC_0XFB3YT0_26_ChooseLaterStopped(t *testing.T) {
	w, a, b := sharing(t)
	b.Write(L2, "local")
	a.Write(L2, "shared")
	a.AddItem("c", L2)
	w.Settle()
	b.Stopped = true
	p := openBrowser(t, w, b)
	b.Offline()
	p.do("item set-location", map[string]any{"name": "c", "path": L2})
	got := p.do("await", map[string]any{"names": []string{"c"}}).(map[string]any)
	later, _ := got["later"].(string)
	t.Logf("実際: 比べ待ち=%v、後で=%q", got["waiting"], later)
	check(t, strings.Contains(later, "状態の画面") && len(got["waiting"].([]any)) > 0, "理由と、後で状態の画面から選べることが示されません")
	b.Online()
	s := p.status()
	t.Logf("実際: 画面から比べられる=%v、選び待ち=%v", s["compareHere"], s["pending"])
	check(t, s["compareHere"] == true, "状態の画面から比べられません")
	list := p.do("pending", nil).(map[string]any)["items"].([]any)
	s = p.status()
	t.Logf("実際: 一覧=%d 件、選び待ち=%v", len(list), s["pending"])
	if len(list) != 1 || s["pending"] != 1.0 {
		t.Fatal("状態の画面から選べません")
	}
	p.do("choose", map[string]any{"name": "c", "shared": true, "token": list[0].(map[string]any)["token"]})
	check(t, b.Has(L2, "shared"), "選んだとおりになりません")
}

// countingOpener は、保管庫の部品を作った回数を数えます。
type countingOpener struct {
	rapp.Opener
	opened *int
}

func (o countingOpener) Open(s rapp.Settings) (*rapp.KeyService, error) {
	*o.opened++
	return o.Opener.Open(s)
}

// INV-0XFAMCVM（設定が同じでも、読むだけでない操作の前には部品を作り直す。端末で認証情報や合言葉が
// 直されたことに、起動し直さずに追いつく）
func TestINV_0XFAMCVM_Reattach(t *testing.T) {
	w, _, b := sharing(t)
	p := openBrowser(t, w, b)
	opened := 0
	p.c.Desk.Vault.Opener = countingOpener{p.c.Desk.Vault.Opener, &opened}
	p.status()
	p.do("item list", map[string]any{"all": true})
	read := opened
	p.do("item add", map[string]any{"name": "b", "kind": "file"})
	t.Logf("実際: 読み取りの後=%d 回、書く操作の後=%d 回", read, opened)
	check(t, read == 0 && opened == 1, "部品を作り直す回数が違います")
}

// AC-0XFB3YT0-26-CHOOSE-LATER（常駐が止まっていて保管庫が応じず、比べ終わらないときも、前から覚えてある選び待ちを、
// 待つ理由と一緒に示す）
func TestAC_0XFB3YT0_26_RecordedOnTimeout(t *testing.T) {
	// 応じないままのやり取りはロックを持ち続けるので、操作ごとに別の場面を作る。
	for _, op := range []string{"pending", "await"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			w, a, b := sharing(t)
			b.Write(L2, "local")
			a.Write(L2, "shared")
			a.AddItem("c", L2)
			w.Settle()
			if err := b.SetLocation("c", L2); err != nil {
				t.Fatal(err)
			}
			w.Settle()
			b.Stopped = true
			p := openBrowser(t, w, b)
			release := make(chan struct{})
			t.Cleanup(func() { close(release) })
			b.Trouble.GetErr = func(key string) error {
				if strings.HasPrefix(key, "f/") {
					<-release
				}
				return nil
			}
			var args map[string]any
			if op == "await" {
				args = map[string]any{"names": []string{"c"}}
			}
			got := p.do(op, args).(map[string]any)
			items, waiting := got["items"].([]any), got["waiting"].([]any)
			t.Logf("実際: %s：一覧=%v、比べ待ち=%v、後で=%v", op, items, waiting, got["later"])
			if len(items) != 1 || items[0].(map[string]any)["name"] != "c" || len(waiting) == 0 {
				t.Fatal("覚えてある選び待ちか、待つ理由が示されません")
			}
		})
	}
}
