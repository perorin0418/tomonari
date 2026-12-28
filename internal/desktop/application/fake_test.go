package application_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/desktop/application"
	"github.com/perorin0418/tomonari/internal/desktop/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	uapp "github.com/perorin0418/tomonari/internal/update/application"
)

const (
	pass = "himitsu-no-kotoba"
	L1   = "/home/u/.claude/CLAUDE.md"
	L2   = "/home/u/work/CLAUDE.md"
)

// screenParts は、トレイのアイコン・画面の窓・知らせ・ログを開く部品の代わりです。
type screenParts struct {
	clock   func() time.Time
	icon    domain.TrayIcon
	shown   bool
	shows   int
	changed time.Time
	pages   []application.Page
	noWeb   bool
	closed  int
	notes   []string
	opened  []string
}

func (s *screenParts) Show(i domain.TrayIcon, _ string) {
	if !s.shown || s.icon != i {
		s.changed = s.clock()
	}
	s.icon, s.shown = i, true
	s.shows++
}
func (s *screenParts) Hide() { s.shown = false }
func (s *screenParts) Open(p application.Page) error {
	if s.noWeb {
		return application.ErrNoWebView
	}
	s.pages = append(s.pages, p)
	return nil
}
func (s *screenParts) Close() { s.closed++ }

// trayPC は、トレイが出ている PC です。
type trayPC struct {
	*rinfra.Device
	t      *testing.T
	w      *rinfra.World
	tray   *application.Tray
	parts  *screenParts
	update uapp.Status
	calls  map[string]int // 画面から呼んだ操作の回数
}

// withTray は、d の常駐を、トレイを付けて動かします（cmd/tomonari の組み立てと同じつなぎ方）。
func withTray(t *testing.T, w *rinfra.World, d *rinfra.Device) *trayPC {
	t.Helper()
	p := &trayPC{Device: d, t: t, w: w, parts: &screenParts{clock: w.Clock.Now}, update: uapp.Status{Version: "v1.0.0", Mark: "v1.0.0", Progress: "同期している"}}
	desk := &application.Desk{
		Engine: d.Engine, Vault: d.Vault, Items: d.List, Update: func() uapp.Status { return p.update }, Sleep: w.Step,
		Hostname: func() (string, error) { return d.Name, nil }, LogPath: `C:\Users\u\AppData\Local\tomonari\daemon.log`,
		OpenFile: func(f string) error { p.parts.opened = append(p.parts.opened, f); return nil },
	}
	p.tray = &application.Tray{Desk: desk, Icon: p.parts, Window: p.parts, OnErr: func(err error) { t.Error("トレイの誤り：", err) },
		Notify: func(title, body string) error { p.parts.notes = append(p.parts.notes, title+"："+body); return nil }}
	d.Engine.DaemonRunning = func() bool { return true }
	d.Engine.OnHealth = p.tray.OnHealth
	d.Stopped = false
	if err := p.tray.Start(); err != nil {
		t.Fatal(err)
	}
	return p
}

// call は、画面から操作を呼び、答えを返します。
func (p *trayPC) call(op string, args map[string]any) map[string]any {
	p.t.Helper()
	if p.calls == nil {
		p.calls = map[string]int{}
	}
	p.calls[op]++
	b, _ := json.Marshal(map[string]any{"id": 7, "op": op, "args": args})
	return decode(p.t, p.tray.Desk.Handle(application.Origin+"/index.html", string(b)))
}

func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		t.Fatalf("画面への答えを読めません：%q %v", s, err)
	}
	return out
}

// do は、断られないはずの操作を画面から行い、答えの中身を返します。
func (p *trayPC) do(op string, args map[string]any) any {
	p.t.Helper()
	r := p.call(op, args)
	if r["ok"] != true {
		p.t.Fatalf("画面の %s が断られました：%v", op, r["error"])
	}
	return r["data"]
}

func (p *trayPC) menu() string { return strings.Join(p.tray.Menu().Lines, " / ") }

func world() *rinfra.World { return rinfra.NewWorld() }

// sharing は、a を L1 で同期している PC A と、L1 に a を持って加わっている PC B の 2 台を作ります。
func sharing(t *testing.T) (w *rinfra.World, a, b *rinfra.Device) {
	t.Helper()
	w = world()
	a, b = w.AddDevice("desk", pass), w.AddDevice("laptop", pass)
	a.Write(L1, "v1")
	a.AddItem("a", L1)
	w.Settle()
	if err := b.SetLocation("a", L1); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	if !b.Has(L1, "v1") {
		t.Fatal("準備：そろっていません")
	}
	return w, a, b
}

func check(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Errorf(format, args...)
	}
}

func (p *trayPC) until(max time.Duration, what string, cond func() bool) time.Duration {
	p.t.Helper()
	took, ok := p.w.Until(max, cond)
	p.t.Logf("実際: %s=%v（%s）", what, ok, took)
	if !ok {
		p.t.Fatalf("%s 以内に、%s になりません（アイコン=%s、メニュー=%s）", max, what, p.parts.icon, p.menu())
	}
	return took
}
