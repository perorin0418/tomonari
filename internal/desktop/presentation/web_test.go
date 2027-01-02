package presentation_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/desktop/application"
	"github.com/perorin0418/tomonari/internal/desktop/presentation"
	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	uapp "github.com/perorin0418/tomonari/internal/update/application"
)

const port = presentation.DefaultPort

type output struct {
	mu sync.Mutex
	b  strings.Builder
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.String()
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.Write(p)
}

// sameExe は、実行ファイルが同じかの答えを差し替えます。
type sameExe func() bool

func (f sameExe) Same() bool { return f() }

// console は、d の PC の画面の受け持ちを組み立てます。
func console(w *rinfra.World, d *rinfra.Device, out *output) *application.Console {
	alive := func() bool { return !d.Stopped }
	desk := &application.Desk{
		Engine: d.Engine, Vault: d.Vault, Items: d.List, Sleep: w.Step, LogPath: "/home/u/.config/tomonari/daemon.log",
		Hostname: func() (string, error) { return "MyBox", nil },
		Update:   func() uapp.Status { return uapp.Status{Version: "v1.0.0"} },
		Browser: &application.Browser{
			Observe: d.Engine.NewObserver(rapp.ObserverConfig{Store: d.Engine.Store, Alive: alive, Items: d.List.PeekSync, BadEntries: d.List.PeekHasBadEntry}),
			Log:     func() (string, error) { return "", nil },
			Quit:    func() error { return nil },
		},
	}
	return application.NewConsole(desk, sameExe(func() bool { return true }), out)
}

// serve は、d の PC で画面を配ります。
func serve(t *testing.T, w *rinfra.World, d *rinfra.Device, out *output) *httptest.Server {
	t.Helper()
	c := console(w, d, out)
	if err := c.Serve(); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(presentation.Handler("MyBox", port, c.Handle))
	t.Cleanup(s.Close)
	return s
}

// joined は、a の項目がある、加わった PC 1 台です。
func joined(t *testing.T) (*rinfra.World, *rinfra.Device) {
	t.Helper()
	w := rinfra.NewWorld()
	d := w.NewDevice("desk")
	if err := d.Setup("correct horse battery staple"); err != nil {
		t.Fatal(err)
	}
	if err := d.Join(); err != nil {
		t.Fatal(err)
	}
	d.AddItem("a")
	w.Settle()
	return w, d
}

type request struct{ method, path, host, origin, body string }

type response struct {
	status  int
	headers http.Header
	body    string
}

func send(t *testing.T, s *httptest.Server, r request) response {
	t.Helper()
	req, err := http.NewRequest(r.method, s.URL+r.path, strings.NewReader(r.body))
	if err != nil {
		t.Fatal(err)
	}
	if r.host == "" {
		r.host = "localhost:8750"
	}
	req.Host = r.host
	if r.origin != "" {
		req.Header.Set("Origin", r.origin)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response{res.StatusCode, res.Header, string(b)}
}

// op は、画面と同じに操作を呼びます。
func op(t *testing.T, s *httptest.Server, name, args string) response {
	t.Helper()
	return send(t, s, request{method: http.MethodPost, path: presentation.OpPath, origin: "http://localhost:8750", body: fmt.Sprintf(`{"id":1,"op":%q,"args":%s}`, name, args)})
}

func listed(d *rinfra.Device) bool { return d.ItemState("a") == "listed" }

func TestAC_0XFB3YT0_07_Host(t *testing.T) {
	w, d := joined(t)
	s := serve(t, w, d, &output{})
	for host, want := range map[string]int{"192.168.1.20:8750": 200, "localhost:8750": 200, "mybox:8750": 200, "MyBox.local:8750": 200, "evil.example:8750": 403} {
		got := send(t, s, request{method: http.MethodGet, path: "/", host: host})
		t.Logf("実際: Host=%s → %d", host, got.status)
		if got.status != want {
			t.Errorf("Host %s の応答が %d です", host, got.status)
		}
		if want == 403 && !strings.Contains(got.body, "http://localhost:8750/") {
			t.Errorf("開き方が返りません：%s", got.body)
		}
	}
}

// ENV-0XF9YECG-ORIGIN（ブラウザーは、同じ送り元への POST に Host と一致する Origin を付ける）の受ける側の確かめ。
// ブラウザーが実際に付けることは、環境契約の手順（別の PC のブラウザーで開いて操作する）で人が確かめる。
func TestAC_0XFB3YT0_08_Origin(t *testing.T) {
	w, d := joined(t)
	s := serve(t, w, d, &output{})
	body := `{"id":1,"op":"item remove","args":{"name":"a"}}`
	for _, origin := range []string{"", "http://evil.example"} {
		got := send(t, s, request{method: http.MethodPost, path: presentation.OpPath, origin: origin, body: body})
		t.Logf("実際: Origin=%q → %d、項目=%s", origin, got.status, d.ItemState("a"))
		if got.status != 403 || !listed(d) {
			t.Fatal("断っていません")
		}
	}
	got := send(t, s, request{method: http.MethodPost, path: presentation.OpPath, origin: "http://localhost:8750", body: body})
	t.Logf("実際: 同じ Origin → %d %s、項目=%s", got.status, got.body, d.ItemState("a"))
	if got.status != 200 || !strings.Contains(got.body, `"ok":true`) || listed(d) {
		t.Fatal("受け付けていません")
	}
}

func TestAC_0XFB3YT0_23_Method(t *testing.T) {
	w, d := joined(t)
	s := serve(t, w, d, &output{})
	var all []response
	for _, path := range []string{presentation.OpPath + "?op=item+remove&name=a", presentation.OpPath + "?op=status"} {
		got := send(t, s, request{method: http.MethodGet, path: path, origin: "http://localhost:8750"})
		t.Logf("実際: GET %s → %d、項目=%s", path, got.status, d.ItemState("a"))
		if got.status != http.StatusMethodNotAllowed || !listed(d) {
			t.Fatal("GET の操作を断っていません")
		}
		all = append(all, got)
	}
	page := send(t, s, request{method: http.MethodGet, path: "/"})
	t.Logf("実際: 画面=%d %s", page.status, page.headers.Get("Content-Type"))
	if page.status != 200 || !strings.Contains(page.body, "<html") {
		t.Fatal("画面が返りません")
	}
	all = append(all, page, op(t, s, "status", "{}"), send(t, s, request{method: http.MethodGet, path: "/none"}),
		send(t, s, request{method: http.MethodGet, path: "/", host: "evil.example"}))
	for _, r := range all {
		csp := r.headers.Get("Content-Security-Policy")
		t.Logf("実際: %d CSP=%q X-Frame-Options=%q", r.status, csp, r.headers.Get("X-Frame-Options"))
		if !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "connect-src 'self'") || r.headers.Get("X-Frame-Options") != "DENY" {
			t.Fatal("枠への埋め込みを禁じるヘッダーがありません")
		}
	}
}

func TestAC_0XFB3YT0_09_NoAuth(t *testing.T) {
	w, d := joined(t)
	s := serve(t, w, d, &output{})
	status := op(t, s, "status", "{}")
	remove := op(t, s, "item remove", `{"name":"a"}`)
	t.Logf("実際: 状態=%d %s、操作=%d、WWW-Authenticate=%q", status.status, status.body, remove.status, status.headers.Get("WWW-Authenticate"))
	if status.status != 200 || remove.status != 200 || status.headers.Get("WWW-Authenticate") != "" || listed(d) {
		t.Fatal("認証情報の無い要求を受け付けていません")
	}
}

func TestAC_0XFB3YT0_10_Passphrase(t *testing.T) {
	const secret = "himitsu-no-kotoba"
	w := rinfra.NewWorld()
	d := w.NewBlankDevice("new")
	out := &output{}
	s := serve(t, w, d, out)
	var seen []string
	record := func(r response) {
		seen = append(seen, r.body, fmt.Sprint(r.headers))
		if c := r.headers.Get("Set-Cookie"); c != "" {
			t.Fatal("Cookie を使っています：", c)
		}
	}
	record(op(t, s, "setup", fmt.Sprintf(`{"bucket":"tomonari-test","region":"ap-northeast-1","passphrase":%q,"again":%q}`, secret, secret)))
	record(op(t, s, "join", `{"name":"new"}`))
	// 断られる合言葉の入力も、答えに返さない。
	record(op(t, s, "setup", fmt.Sprintf(`{"bucket":"tomonari-test","region":"ap-northeast-1","passphrase":%q,"again":"x"}`, secret)))
	record(op(t, s, "status", "{}"))
	if !d.Engine.Joined() {
		t.Fatal("参加できていません：", seen)
	}
	var js string
	for _, p := range []string{"/", "/app.js", "/style.css"} {
		r := send(t, s, request{method: http.MethodGet, path: p})
		record(r)
		js += r.body
	}
	st, err := d.Engine.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	seen = append(seen, string(b), out.String(), fmt.Sprint(d.Settings.Saved))
	found := strings.Contains(strings.Join(seen, "\n"), secret)
	storage := strings.Contains(js, "localStorage") || strings.Contains(js, "sessionStorage") || strings.Contains(js, "document.cookie") || strings.Contains(js, "indexedDB")
	var inputs []string
	for _, line := range strings.Split(js, "\n") {
		if strings.Contains(line, `type: "password", required`) {
			inputs = append(inputs, strings.TrimSpace(line))
		}
	}
	t.Logf("実際: 合言葉が見つかった=%v、ブラウザーの保存=%v、合言葉の入力欄=%q", found, storage, inputs)
	if found || storage {
		t.Fatal("合言葉が残ったか、ブラウザーの保存領域を使っています")
	}
	if len(inputs) == 0 {
		t.Fatal("合言葉の伏せ字の入力欄がありません")
	}
	for _, line := range inputs {
		if !strings.Contains(line, `autocomplete: "off"`) {
			t.Fatal("合言葉の入力欄の自動入力が切ってありません：", line)
		}
	}
}

// AC-0XFB3YT0-22（配る画面の HTML・JS・CSS にも、トレイと Windows を指す文が無い。答えの文は internal/desktop/application で確かめる）
func TestAC_0XFB3YT0_22_ScreenFiles(t *testing.T) {
	w, d := joined(t)
	s := serve(t, w, d, &output{})
	for _, p := range []string{"/", "/app.js", "/style.css"} {
		body := send(t, s, request{method: http.MethodGet, path: p}).body
		for _, word := range []string{"タスクトレイ", "tomonari.exe", `C:\`} {
			found := strings.Contains(body, word)
			t.Logf("実際: %s の %q=%v", p, word, found)
			if found {
				t.Errorf("%s に %q があります", p, word)
			}
		}
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func listening(port int) bool {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// start は画面を配り始めて、止める口を返します。
func start(t *testing.T, srv presentation.Server, c presentation.Console, out *output) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, c, out) }()
	for i := 0; !listening(srv.Port) || !strings.Contains(out.String(), "Ctrl+C"); i++ {
		if i > 500 {
			t.Fatal("配り始めません")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return func() error { cancel(); return <-done }
}

func TestAC_0XFB3YT0_01_Start(t *testing.T) {
	w, d := joined(t)
	out := &output{}
	starts, registered := d.Autostart.Starts, d.Autostart.Registered
	p := freePort(t)
	stop := start(t, presentation.Server{Port: p, Hostname: "MyBox", Addresses: []string{"192.168.1.20"}}, console(w, d, out), out)
	res, err := http.Get("http://localhost:" + strconv.Itoa(p) + "/")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	err = stop()
	text := out.String()
	t.Logf("実際: 既定のポート=%d、出力=%q、画面=%d、終わり=%v、待ち受け=%v、常駐=%v、自動起動=%v/%d", presentation.DefaultPort, text, res.StatusCode, err, listening(p), !d.Stopped, d.Autostart.Registered, d.Autostart.Starts)
	for _, host := range []string{"localhost", "MyBox", "192.168.1.20"} {
		if !strings.Contains(text, "http://"+net.JoinHostPort(host, strconv.Itoa(p))+"/") {
			t.Fatal("URL がありません：", host)
		}
	}
	if presentation.DefaultPort != 8750 || res.StatusCode != 200 || err != nil || listening(p) || d.Stopped || d.Autostart.Starts != starts || d.Autostart.Registered != registered {
		t.Fatal("配って終わる形になっていないか、常駐・自動起動に触れました")
	}
}

func TestAC_0XFB3YT0_02_Port(t *testing.T) {
	w, d := joined(t)
	busy, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	used := busy.Addr().(*net.TCPAddr).Port
	out := &output{}
	err = presentation.Server{Port: used, Hostname: "MyBox"}.Serve(context.Background(), console(w, d, out), out)
	t.Logf("実際: 使われているポート → %v", err) // コマンドは、誤りを示して終了コード 1 で終わる
	if err == nil {
		t.Fatal("断っていません")
	}
	for _, arg := range []string{"0", "65536"} {
		_, err := presentation.ParsePort([]string{"--port", arg})
		t.Logf("実際: --port %s → %v", arg, err)
		if err == nil {
			t.Fatal("断っていません")
		}
	}
	p := freePort(t)
	got, err := presentation.ParsePort([]string{"--port", strconv.Itoa(p)})
	if err != nil || got != p {
		t.Fatal("番号を読めません：", got, err)
	}
	stop := start(t, presentation.Server{Port: got, Hostname: "MyBox"}, console(w, d, out), out)
	ok := listening(p)
	t.Logf("実際: 指定の番号で待ち受け=%v", ok)
	if err := stop(); err != nil || !ok {
		t.Fatal("配れません：", err)
	}
}

// AC-0XFB3YT0-03（Windows の tomonari は、この答えを出すだけで待ち受けない。呼び分けは cmd/tomonari のビルドの指定で行う）
func TestAC_0XFB3YT0_03_Windows(t *testing.T) {
	err := presentation.Unsupported()
	t.Logf("実際: 誤り=%v", err) // コマンドは、誤りを示して終了コード 1 で終わる
	if err == nil || !strings.Contains(err.Error(), "タスクトレイ") {
		t.Fatal("タスクトレイの画面を案内していません")
	}
}

// AC-0XFB3YT0-04-ALL-OPS（どの操作も POST で呼べて、配る画面はトレイと同じ中身）
func TestAC_0XFB3YT0_04_Post(t *testing.T) {
	w, d := joined(t)
	s := serve(t, w, d, &output{})
	var refused []string
	ops := 0
	for _, name := range application.Operations() {
		if name == "browse" { // 選ぶ窓は、ブラウザーの画面に無い（AC-0XFB3YT0-06）
			continue
		}
		ops++
		r := op(t, s, name, "{}")
		if r.status != http.StatusOK || strings.Contains(r.body, "知らない操作") {
			refused = append(refused, name)
		}
	}
	var differ []string
	for _, f := range []string{"/", "/index.html", "/app.js", "/style.css", "/logo.svg"} {
		got := send(t, s, request{method: http.MethodGet, path: f})
		want, status, _ := presentation.Serve("https://tomonari.invalid" + f)
		if got.status != status || got.body != string(want) {
			differ = append(differ, f)
		}
	}
	t.Logf("実際: 呼んだ操作=%d、呼べないもの=%v、トレイと違うファイル=%v", ops, refused, differ)
	if ops < 15 || len(refused) > 0 || len(differ) > 0 {
		t.Fatal("POST で呼べない操作があるか、画面がトレイと違います")
	}
}
