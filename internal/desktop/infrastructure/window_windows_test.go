package infrastructure

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/webview2"
	"golang.org/x/sys/windows"

	"github.com/perorin0418/tomonari/internal/desktop/application"
	"github.com/perorin0418/tomonari/internal/desktop/domain"
	"github.com/perorin0418/tomonari/internal/desktop/presentation"
	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	uapp "github.com/perorin0418/tomonari/internal/update/application"
)

// ここは、本物の Windows の上で、本物の窓・WebView2・トレイを動かして確かめるテストです。
// 操作の相手は、試験の場（差し替えた S3・SNS・SQS と、進められる時計）です。

// screen は、試験の場の 1 台の PC につないだ、本物の窓です。
type screen struct {
	t    *testing.T
	win  *Window
	desk *application.Desk
	w    *rinfra.World
	mu   sync.Mutex
	ops  []string // 画面が呼んだ操作
}

func open(t *testing.T, w *rinfra.World, d *rinfra.Device, page application.Page) *screen {
	t.Helper()
	v, err := runtimeVersion()
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("CI の Windows に WebView2 の実行環境がありません：", err)
		}
		t.Skip("WebView2 の実行環境がありません")
	}
	d.Vault.Engine = d.Engine
	d.Engine.DaemonRunning = func() bool { return true }
	s := &screen{t: t, w: w}
	s.desk = &application.Desk{Engine: d.Engine, Vault: d.Vault, Items: d.List, Sleep: w.Step, Hostname: func() (string, error) { return d.Name, nil },
		OpenFile: func(string) error { return nil }, LogPath: `C:\Users\u\AppData\Roaming\tomonari\daemon.log`,
		Update: func() uapp.Status {
			return uapp.Status{Version: "v1.4.0", Mark: "v1.4.0", Progress: "同期している"}
		}}
	dir, err := os.MkdirTemp("", "tomonari-webview") // 部品のプロセスが少し後まで使うので、片付けの失敗は気にしない
	if err != nil {
		t.Fatal(err)
	}
	s.win = NewWindow(dir, presentation.Serve, s.handle, func(err error) { t.Log("窓の誤り：", err) })
	t.Cleanup(func() { s.win.Close(); time.Sleep(time.Second); _ = os.RemoveAll(dir) })
	if err := s.win.Open(page); err != nil {
		t.Fatalf("画面を開けません（WebView2 %s）：%v", v, err)
	}
	return s
}

func (s *screen) handle(source, message string) string {
	var r struct{ Op string }
	_ = json.Unmarshal([]byte(message), &r)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ops = append(s.ops, r.Op)
	s.w.Step(time.Second)
	return s.desk.Handle(source, message)
}

func (s *screen) count(op string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, o := range s.ops {
		if o == op {
			n++
		}
	}
	return n
}

func (s *screen) until(what string, ok func() bool) {
	s.t.Helper()
	for end := time.Now().Add(30 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			s.t.Fatalf("30 秒たっても、%s になりません（呼んだ操作 %v）", what, s.ops)
		}
	}
}

// on は、窓のスレッドで f を動かし、終わるまで待ちます。
func (s *screen) on(f func(*webView)) {
	s.t.Helper()
	done := make(chan struct{})
	p := s.win.pane
	if !p.do(func() { f(p.web); close(done) }) {
		s.t.Fatal("窓がありません")
	}
	<-done
}

type evaluated struct {
	comSink
	got chan string
}

// ExecuteScriptCompleted は、画面で動かした文の答えを受け取ります。
func (e *evaluated) ExecuteScriptCompleted(_ uintptr, result *uint16) uintptr {
	e.got <- windows.UTF16PtrToString(result)
	return 0
}

// eval は、画面の中で JavaScript を動かして、答えの JSON を返します。
func (s *screen) eval(js string) string {
	s.t.Helper()
	e := &evaluated{got: make(chan string, 1)}
	h := newScriptHandler(e)
	s.on(func(w *webView) {
		p := windows.StringToUTF16Ptr(js)
		w.view.Vtbl.ExecuteScript.Call(uintptr(unsafe.Pointer(w.view)), uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(h)))
	})
	select {
	case r := <-e.got:
		runtime.KeepAlive(h)
		return r
	case <-time.After(20 * time.Second):
		s.t.Fatal("画面が答えません：", js)
		return ""
	}
}

// go-webview2 の受け口の型は、答えの文字列を string で受け取る形になっていて使えないので、ここで作る。
type scriptHandler struct {
	table *[4]uintptr
	impl  *evaluated
}

var scriptTable = [4]uintptr{
	windows.NewCallback(func(this *scriptHandler, _, _ uintptr) uintptr { return 0x80004002 }),
	windows.NewCallback(func(this *scriptHandler) uintptr { return 1 }),
	windows.NewCallback(func(this *scriptHandler) uintptr { return 1 }),
	windows.NewCallback(func(this *scriptHandler, code uintptr, result *uint16) uintptr {
		return this.impl.ExecuteScriptCompleted(code, result)
	}),
}

func newScriptHandler(e *evaluated) *scriptHandler { return &scriptHandler{&scriptTable, e} }

type captured struct {
	comSink
	done chan uintptr
}

// CapturePreviewCompleted は、写しを撮り終えたことを受け取ります。
func (c *captured) CapturePreviewCompleted(code uintptr) uintptr { c.done <- code; return 0 }

var procSHCreateStreamOnFileEx = shlwapi.NewProc("SHCreateStreamOnFileEx")

// shot は、画面の写しを TOMONARI_SHOTS のフォルダーに残します（指定が無ければ何もしない）。
func (s *screen) shot(name string) {
	dir := os.Getenv("TOMONARI_SHOTS")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.t.Fatal(err)
	}
	time.Sleep(700 * time.Millisecond) // 描き終わるのを待つ
	c := &captured{done: make(chan uintptr, 1)}
	h := webview2.NewICoreWebView2CapturePreviewCompletedHandler(c)
	var stream uintptr
	s.on(func(w *webView) {
		p := windows.StringToUTF16Ptr(filepath.Join(dir, name+".png"))
		procSHCreateStreamOnFileEx.Call(uintptr(unsafe.Pointer(p)), 0x1001, 0x80, 1, 0, uintptr(unsafe.Pointer(&stream)))
		if stream != 0 {
			w.view.Vtbl.CapturePreview.Call(uintptr(unsafe.Pointer(w.view)), 0, stream, uintptr(unsafe.Pointer(h)))
		}
	})
	if stream == 0 {
		s.t.Fatal("写しのファイルを作れません")
	}
	select {
	case code := <-c.done:
		if err := comError("写し", code); err != nil {
			s.t.Error(err)
		}
	case <-time.After(20 * time.Second):
		s.t.Error("写しを撮れません：", name)
	}
	s.on(func(*webView) { releaseUnknown(stream) })
	runtime.KeepAlive(h)
}

func (s *screen) resize(width, height int) {
	s.on(func(w *webView) {
		procSetWindowPos.Call(uintptr(w.hwnd), 0, 0, 0, uintptr(width), uintptr(height), 0x0002|0x0004)
	})
}

const (
	claude   = "/home/u/.claude/CLAUDE.md"
	settings = "/home/u/.claude/settings.json"
	git      = "/home/u/.gitconfig"
	shared   = "# 共通の指示\n- 回答は日本語で書く\n- はじめに 3 行で要約する\n- 図は HTML で作る\n\n## コミット\n- 件名は 50 文字まで\n"
	local    = "# 共通の指示\n- 回答は日本語で書く\n- 敬語で書く\n- 図は HTML で作る\n\n## コミット\n- 件名は英語にする\n"
)

// joined は、desk に 3 つの項目がある保管庫へ、laptop を加えた様子です。
func joined(t *testing.T) (w *rinfra.World, desk, laptop *rinfra.Device) {
	t.Helper()
	w = rinfra.NewWorld()
	desk = w.AddDevice("desk", "my-passphrase")
	for _, f := range [][3]string{{"claude-md", claude, shared}, {"claude-settings", settings, "{\n  \"theme\": \"light\"\n}\n"}, {"gitconfig", git, "[pull]\n\trebase = true\n"}} {
		desk.Write(f[1], f[2])
		desk.AddItem(f[0], f[1])
	}
	w.Settle()
	laptop = w.AddDevice("laptop", "my-passphrase")
	laptop.Engine.Events = rapp.NoticeSender{Notify: laptop.BadNotes.Notify, OnError: func(err error) { t.Error(err) }, Tray: true}
	if err := laptop.SetLocation("gitconfig", git); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	return w, desk, laptop
}

// AC-0010-21-ONLY-OWN-PAGE・AC-0010-25-PASSPHRASE（本物の画面の部品で）
func TestScreenOnWindows(t *testing.T) {
	w, _, d := joined(t)
	s := open(t, w, d, application.PageStatus)
	s.until("状態の画面が、答えを受けて見直す", func() bool { return s.count("status") >= 2 })
	title := s.eval("document.querySelector('.hero h2').textContent")
	s.shot("01-ok")
	s.eval("location.href='https://example.com/'")
	s.eval("window.open('https://example.com/')")
	time.Sleep(time.Second)
	at := s.eval("location.origin")
	t.Logf("実際: 画面の題=%s、別のサイトへ移そうとした後の場所=%s", title, at)
	if title != `"同期しています"` || at != `"`+application.Origin+`"` {
		t.Fatal("画面が出ていないか、別のサイトへ移りました")
	}
	if got := s.eval("fetch('https://example.com/').then(()=>1,()=>0), document.scripts.length"); got != "1" {
		t.Errorf("画面の中の読み込みが %s 個あります", got)
	}

	// もう開いている窓は、開き直さずにそのページになる。
	first := s.win.pane
	if err := s.win.Open(application.PagePending); err != nil {
		t.Fatal(err)
	}
	s.until("選び待ちのページ", func() bool { return s.count("pending") >= 1 })
	if s.win.pane != first {
		t.Error("窓を 2 つ開きました")
	}
	s.win.Close()
	select {
	case <-first.closed:
	default:
		t.Error("窓が片付いていません")
	}
	if err := s.win.Open(application.PageStatus); err != nil {
		t.Fatal("閉じた後に開き直せません：", err)
	}
	s.eval("1")
}

// 画面から、最初の設定・参加・選ぶところまでを、押すボタンのとおりに行えることを確かめる（AC-0010-22-JOIN-CHOOSE）。
func TestScreenJoinAndChoose(t *testing.T) {
	w, _, _ := joined(t)
	d := w.NewBlankDevice("tablet")
	d.Write(claude, local)
	s := open(t, w, d, application.PageStatus)
	s.until("最初の画面", func() bool {
		return strings.Contains(s.eval("document.body.innerText"), "この PC を同期に加える")
	})
	s.shot("02-first")
	s.eval("go('settings')")
	s.until("設定の画面", func() bool { return s.eval("document.querySelectorAll('input[type=password]').length") == "2" })
	s.shot("03-join")
	s.eval(`(()=>{const f=document.querySelector('form'),i=f.querySelectorAll('input');i[0].value='bucket';i[1].value='ap-northeast-1';i[2].value='my-passphrase';f.requestSubmit();})()`)
	s.until("保管庫につながる", func() bool {
		return s.eval("[...document.querySelectorAll('.tag')].some(e=>e.textContent==='済み')") == "true"
	})
	s.eval(`(()=>{const f=[...document.querySelectorAll('form')].pop();f.querySelector('input').value='tablet';f.requestSubmit();})()`)
	s.until("参加", func() bool { return s.count("join") == 1 && d.Engine.Joined() })
	s.until("参加の後の画面", func() bool { return strings.Contains(s.eval("document.title"), "状態") })
	s.eval("go('items')")
	s.until("一覧", func() bool { return strings.Contains(s.eval("document.body.innerText"), "claude-settings") })
	s.eval(`(()=>{const li=[...document.querySelectorAll('.list>li')].find(l=>l.querySelector('h3').textContent==='claude-md'),f=li.querySelector('form');f.querySelector('input').value='"` + claude + `"';f.requestSubmit();})()`)
	s.until("選び待ち", func() bool { return s.eval("document.querySelectorAll('.choice').length") == "2" })
	diff := s.eval("document.querySelector('.code').innerText")
	s.shot("04-pending")
	s.eval("[...document.querySelectorAll('.choice button')].find(b=>b.textContent==='共有の中身を使う').click()")
	s.until("選んだ後", func() bool {
		return s.count("choose") == 1 && strings.Contains(s.eval("document.body.innerText"), "選ぶものはありません")
	})
	s.mu.Lock()
	w.Settle()
	s.mu.Unlock()
	got, _ := d.Read(claude)
	t.Logf("実際: 差分=%s、選んだ後の中身=%q", diff, got)
	if got != shared || !strings.Contains(diff, "-- 敬語で書く") {
		t.Fatal("画面から選んだとおりになりません")
	}
}

// 画面の写しを残す（見た目を人と AI レビュアーが見るため）。写す場所の指定が無ければ行わない。
func TestScreenShots(t *testing.T) {
	if os.Getenv("TOMONARI_SHOTS") == "" {
		t.Skip("TOMONARI_SHOTS の指定がありません")
	}
	w, desk, d := joined(t)
	if err := d.SetLocation("claude-md", claude); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	for i := 1; i <= 3; i++ {
		w.Step(26 * time.Hour)
		d.Offline()
		d.Write(claude, shared+strings.Repeat("- 手元の書き足し\n", i))
		w.Step(10 * time.Minute)
		desk.Write(claude, shared+strings.Repeat("- 新しい書き足し\n", i))
		w.Settle()
		d.Online()
		w.Settle()
	}
	s := open(t, w, d, application.PageStatus)
	for _, p := range []struct{ name, page, ready string }{
		{"05-items", "items", "gitconfig"}, {"06-restore", "restore", "上書き"}, {"07-devices", "devices", "この PC"}, {"08-settings", "settings", "リージョン"},
	} {
		s.eval("go('" + p.page + "')")
		s.until(p.page, func() bool { return strings.Contains(s.eval("document.getElementById('main').innerText"), p.ready) })
		s.shot(p.name)
	}
	s.eval("go('devices')")
	s.until("PC", func() bool {
		return strings.Contains(s.eval("document.getElementById('main').innerText"), "参加をやめる")
	})
	s.eval("[...document.querySelectorAll('button')].find(b=>b.textContent==='参加をやめる').click()")
	s.shot("09-confirm")
	s.eval("document.querySelector('dialog button').click()")
	s.resize(460, 860)
	s.eval("go('items')")
	s.until("項目", func() bool { return strings.Contains(s.eval("document.getElementById('main').innerText"), "gitconfig") })
	s.shot("10-narrow-items")
	s.resize(1040, 720)
	s.mu.Lock()
	d.Offline()
	d.Write(claude, shared+"- 本文に理由を書く\n")
	w.Step(2 * time.Minute)
	s.desk.Update = func() uapp.Status {
		return uapp.Status{Version: "v1.4.0", Mark: "v1.5.0", Progress: "新しい版への入れ替えを待っている", Failed: "v1.5.0", Reason: "GitHub の値と合わない"}
	}
	s.mu.Unlock()
	s.eval("go('status')")
	s.until("切断", func() bool { return strings.Contains(s.eval("document.getElementById('main').innerText"), "失敗") })
	s.shot("11-offline")
}

// AC-0010-02・AC-0010-03（本物のタスクトレイで、すべてのアイコンを出して、終わる）
func TestTrayOnWindows(t *testing.T) {
	runtime.LockOSThread()
	w, _, d := joined(t)
	d.Vault.Engine = d.Engine
	icon := NewTrayIcon()
	win := NewWindow(t.TempDir(), presentation.Serve, func(string, string) string { return "" }, func(error) {})
	desk := &application.Desk{Engine: d.Engine, Vault: d.Vault, Items: d.List, Update: func() uapp.Status { return uapp.Status{} }, Sleep: w.Step}
	tray := &application.Tray{Desk: desk, Icon: icon, Window: win, Notify: func(string, string) error { return nil }, OnErr: func(err error) { t.Error(err) }}
	quits := 0
	shown := 0
	begin := time.Now()
	icon.Run(tray, func() {
		if err := tray.Start(); err != nil {
			t.Error(err)
		}
		for _, i := range domain.Icons() {
			icon.Show(i, "tomonari — "+i.Label())
			shown++
			time.Sleep(50 * time.Millisecond)
		}
		go func() { time.Sleep(2 * time.Second); tray.Quit(func() {}) }()
	}, func() { quits++ })
	t.Logf("実際: 出したアイコン=%d 種類、終わるまで=%s、終わったときの状態=%s", shown, time.Since(begin), tray.State())
	if shown != len(domain.Icons()) || tray.State() != domain.Exited || quits != 1 {
		t.Fatal("トレイを出して終われません")
	}
}

// AC-0010-26-NO-WEBVIEW（実行環境が無いことの見分け）
func TestNoWebViewError(t *testing.T) {
	v, err := runtimeVersion()
	t.Logf("実際: WebView2 の版=%q、誤り=%v", v, err)
	if err != nil && !errors.Is(err, application.ErrNoWebView) {
		t.Fatal(err)
	}
}
