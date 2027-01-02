package infrastructure_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	"github.com/perorin0418/tomonari/internal/update/application"
	"github.com/perorin0418/tomonari/internal/update/domain"
	uinfra "github.com/perorin0418/tomonari/internal/update/infrastructure"
)

// この中の部品は、自動アップデートの受入基準を手元で確かめる試験の場です。GitHub・実行ファイル・起動し直しだけを差し替え、
// 写し（replication）は本物を、同じ時計・同じ保管庫で動かします（spec/detail/features.md の「受入基準の検査のしかた」）。

const (
	pass  = "correct horse"
	asset = "tomonari_linux_amd64"
	L1    = "/home/u/.claude/CLAUDE.md"
	L2    = "/mnt/c/Users/u/.claude/CLAUDE.md"
)

// bin は、版 v の実行ファイルの中身です。
func bin(v string) []byte { return []byte("binary of " + v) }

func versionOf(b []byte) string { return strings.TrimPrefix(string(b), "binary of ") }

type world struct {
	t        *testing.T
	w        *rinfra.World
	admin    *rinfra.Device // 印を直接置く・読むための鍵だけを持つ（加わらない）
	pcs      []*pc
	releases []domain.Release
	files    map[string][]byte
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, w: rinfra.NewWorld(), files: map[string][]byte{}}
	w.admin = w.w.NewDevice("admin")
	if err := w.admin.Setup(pass); err != nil {
		t.Fatal(err)
	}
	return w
}

func release(v string) domain.Release {
	return domain.Release{Version: domain.ParseVersion(v), Assets: []domain.Asset{{Name: asset, URL: v, Digest: "sha256:" + domain.DigestOf(bin(v)).String()}}}
}

func (w *world) publish(vs ...string) {
	for _, v := range vs {
		w.add(release(v))
	}
}

func (w *world) add(r domain.Release) {
	w.files[r.Version.String()] = bin(r.Version.String())
	w.releases = append([]domain.Release{r}, w.releases...)
}

func (w *world) edit(v string, f func(*domain.Release)) {
	for i := range w.releases {
		if w.releases[i].Version.String() == v {
			f(&w.releases[i])
			return
		}
	}
	w.t.Fatalf("リリース %s がありません", v)
}

func (w *world) markKey() string {
	return "u/" + string(w.admin.Engine.Cipher.ObjectName("update", "required-version"))
}

func (w *world) putMark(raw string) {
	if err := w.w.PutSealed(w.admin, w.markKey(), []byte(raw)); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) setMark(v string) {
	w.putMark(string(domain.RequiredVersion{Version: domain.ParseVersion(v)}.Bytes()))
}

// mark は、保管庫の求める版の印の版です。無ければ「無し」、読めなければ中身のままです。
func (w *world) mark() string {
	o, ok := w.w.Cloud.Objects()[w.markKey()]
	if !ok {
		return "無し"
	}
	b, err := w.admin.Engine.Cipher.Open(o.Data)
	if err != nil {
		return "復号できない"
	}
	r, err := domain.ParseRequiredVersion(b)
	if err != nil {
		return string(b)
	}
	return r.Version.String()
}

func (w *world) markWrites() int {
	n := 0
	for _, op := range w.w.Cloud.Ops {
		if op == "put:"+w.markKey() {
			n++
		}
	}
	return n
}

// configWrites は、設定ファイルの版が保管庫に書かれた回数です。
func (w *world) configWrites() int {
	n := 0
	for _, op := range w.w.Cloud.Ops {
		if strings.HasPrefix(op, "put:f/") {
			n++
		}
	}
	return n
}

// pc は、試験の場の 1 台の PC です。
type pc struct {
	step chan struct{} // 送り受けと並べて動いている、自動アップデートの 1 回分
	*rinfra.Device
	w        *world
	u        *application.Updater
	disabled bool
	off      bool // 電源が切れている
	mem      *memStore
	inst     *installer
	gh       *github
	notes    *rinfra.CountingNotifier
	onHold   func() // 入れ替えのために同期を止める頼みの途中で呼ぶ
	marks    int    // 印を書こうとした回数
	boots    int
	errs     []error
	warns    []string // 常駐がログに書いた、見回りを止めない誤り
}

type memStore struct{ m application.Memory }

func (s *memStore) Load() (application.Memory, error) { return s.m, nil }
func (s *memStore) Save(m application.Memory) error   { s.m = m; return nil }

type github struct {
	w          *world
	Offline    bool
	Limited    bool
	Cut        bool // 取ってくる途中で切れる
	Lists      int
	Downloads  []string
	OnList     func()
	OnDownload func()
}

func (g *github) List() ([]domain.Release, error) {
	g.Lists++
	if g.OnList != nil {
		g.OnList()
	}
	if g.Offline {
		return nil, domain.ErrNoGitHub
	}
	if g.Limited {
		return nil, domain.ErrRateLimit
	}
	return append([]domain.Release(nil), g.w.releases...), nil
}

func (g *github) Download(a domain.Asset) ([]byte, error) {
	g.Downloads = append(g.Downloads, a.URL)
	if g.OnDownload != nil {
		g.OnDownload()
	}
	if g.Offline || g.Cut {
		return nil, errors.New("つながりが切れました")
	}
	return append([]byte(nil), g.w.files[a.URL]...), nil
}

// installer は、同じフォルダーの実行ファイル・.old・別名を、名前の付け替えの順のまま表します。
type installer struct {
	exe, old, staged []byte
	started          []byte // 今動いている中身
	TrialErr         error
	RenameErr        error
	RestartErr       error
	Restarts         int
	OnRestart        func() error // 起動し直しを頼んでいる途中で呼ぶ
	OnSwap           func()       // 置き換えている途中で呼ぶ
}

func (i *installer) Running() (domain.ReleaseDigest, error) { return domain.DigestOf(i.started), nil }
func (i *installer) Stage(b []byte) error                   { i.staged = b; return nil }
func (i *installer) Trial() (string, error)                 { return versionOf(i.staged), i.TrialErr }
func (i *installer) Discard()                               { i.staged = nil }
func (i *installer) Swap() error {
	if i.RenameErr != nil {
		return i.RenameErr
	}
	if i.OnSwap != nil {
		i.OnSwap()
	}
	i.old, i.exe, i.staged = i.exe, i.staged, nil
	return nil
}
func (i *installer) Rollback() error { i.exe, i.old = i.old, nil; return nil }
func (i *installer) Restart() error {
	if i.RestartErr != nil {
		return i.RestartErr
	}
	if i.OnRestart != nil {
		f := i.OnRestart
		i.OnRestart = nil
		if err := f(); err != nil {
			return err
		}
	}
	i.Restarts++
	return nil
}

// RequestHold は、同期が止まるのを待つ間（前の送りが終わるまで戻らない）を作ります。
func (h countingHost) RequestHold(reason string) error {
	if f := h.pc.onHold; f != nil && strings.Contains(reason, "新しい版への入れ替え") {
		h.pc.onHold = nil
		f()
	}
	return h.EngineHost.RequestHold(reason)
}

type countingHost struct {
	uinfra.EngineHost
	pc *pc
}

func (h countingHost) WriteMark(b []byte, m application.Mark) (application.Mark, bool, error) {
	h.pc.marks++
	return h.EngineHost.WriteMark(b, m)
}

// newPC は、版 v の実行ファイルを入れた、まだ加わっていない PC を作ります（常駐は動いていない）。
func (w *world) newPC(name, v string) *pc {
	p := &pc{Device: w.w.NewDevice(name), w: w, mem: &memStore{}, notes: &rinfra.CountingNotifier{}, gh: &github{w: w}, off: true}
	p.inst = &installer{exe: bin(v)}
	p.Engine.HoldForUpdate = true
	w.pcs = append(w.pcs, p)
	return p
}

// joined は、版 v で加わり、項目 a を置き場所 L1・L2 で同期する PC を作ります（常駐は動いていない）。
func (w *world) joined(name, v string) *pc {
	p := w.newPC(name, v)
	if err := p.Setup(pass); err != nil {
		w.t.Fatal(err)
	}
	if err := p.Join(); err != nil {
		w.t.Fatal(err)
	}
	p.AddItem("a", L1, L2)
	return p
}

// boot は、PC の中の覚えだけを引き継いで、置いてある実行ファイルで常駐を動かし（直し）ます。
func (p *pc) boot() *pc { return p.bootAs(versionOf(p.inst.exe)) }

// bootAs は、置いてある実行ファイルが自分の版を v と名乗るものとして動かします（同じ版でも中身が違う実行ファイルを表す）。
func (p *pc) bootAs(v string) *pc {
	old := p.Engine
	p.Engine = &rapp.Engine{
		Vault: old.Vault, Notices: old.Notices, Cipher: old.Cipher, FS: old.FS, Clock: old.Clock,
		Store: old.Store, Events: old.Events, Items: old.Items, EntryDir: old.EntryDir, ExcludeDir: old.ExcludeDir, Autostart: old.Autostart, Every: old.Every, OnWarn: func(err error) { p.warns = append(p.warns, err.Error()) },
	}
	p.inst.started = p.inst.exe
	u, err := application.New(application.Config{
		Version: domain.ParseVersion(v), Asset: asset, Disabled: p.disabled,
		Host: countingHost{EngineHost: uinfra.EngineHost{Engine: p.Engine}, pc: p}, Active: p.Engine.Joined, Releases: p.gh, Install: p.inst,
		Notifier: heldNotifier{p}, Store: p.mem, Now: p.w.w.Clock.Now, OnError: func(err error) {
			p.errs = append(p.errs, err)
			if strings.Contains(err.Error(), "自動アップデートの状態") {
				p.w.t.Errorf("進み具合の移り方の誤り：%v", err)
			}
		},
	})
	if err != nil {
		p.w.t.Fatal(err)
	}
	p.u = u
	uinfra.Connect(p.Engine, u)
	p.off = false
	p.boots++
	return p
}

// stepAside は、送り受けの途中で、常駐の見回りと自動アップデートの仕事を、別の流れで 1 回進めます。停止は、送り受けが済むのを待つためです。
func (p *pc) stepAside() {
	if p.step == nil {
		done := make(chan struct{})
		p.step = done
		go func() { defer close(done); _ = p.Engine.TickWith(rapp.Received{}); p.u.Step() }()
	}
	select {
	case <-p.step:
		p.step = nil
	case <-time.After(20 * time.Millisecond):
	}
}

// tick は、常駐の 1 回分（写しの見回りと、自動アップデートの仕事）です。入れ替えが済んだら、新しい実行ファイルで起動し直します。
func (p *pc) tick() {
	if p.off {
		return
	}
	if err := p.Engine.Tick(true); err != nil && !strings.Contains(err.Error(), "求める版の印を保管庫から読み出せません") {
		p.w.t.Fatalf("%s の見回り：%v", p.Name, err)
	}
	if p.step != nil { // 送り受けと並べて始めた分が済むのを待つ
		<-p.step
		p.step = nil
	}
	p.u.Step()
	select {
	case <-p.u.Done():
		p.boot()
	default:
	}
}

// run は、時計を d だけ進めます。2 分までは 0.5 秒ずつ、それより長いときは 10 秒ずつです。
func (w *world) run(d time.Duration) {
	inc := 500 * time.Millisecond
	if d > 2*time.Minute {
		inc = 10 * time.Second
	}
	for t := time.Duration(0); t < d; t += inc {
		w.w.Clock.Advance(inc)
		w.w.Elapsed += inc
		for _, p := range w.pcs {
			p.tick()
		}
	}
}

// until は、cond が成り立つまで最長 max だけ 0.5 秒ずつ進め、かかった時間を返します。
func (w *world) until(max time.Duration, cond func() bool) (time.Duration, bool) {
	for t := time.Duration(0); ; t += 500 * time.Millisecond {
		if cond() {
			return t, true
		}
		if t >= max {
			return t, false
		}
		w.run(500 * time.Millisecond)
	}
}

func (p *pc) version() string { return versionOf(p.inst.started) }

func (p *pc) status() application.Status { return p.u.Status() }

// heldNotifier は、通知を頼まれた時点で、もう同期が止まっているかを見ます（文に「止めています」とあるため）。
type heldNotifier struct{ p *pc }

func (n heldNotifier) Notify(title, body string) error {
	if !n.p.Engine.Gate().Held {
		n.p.w.t.Errorf("同期を止める前に通知しました：%s", body)
	}
	return n.p.notes.Notify(title, body)
}

var serial int

// syncs は、L1 を書き換えると 5 秒以内に L2 に、1 分以内に保管庫に届くかを返します。
func (p *pc) syncs() bool {
	p.w.t.Helper()
	serial++
	s, before := fmt.Sprintf("edit-%d", serial), p.w.configWrites()
	p.Write(L1, s)
	took, local := p.w.until(5*time.Second, func() bool { return p.Has(L2, s) })
	_, vault := p.w.until(time.Minute, func() bool { return p.w.configWrites() > before })
	p.w.t.Logf("実際: %s の L1 を書き換えて、L2 に届いた=%v（%s）、保管庫に届いた=%v", p.Name, local, took, vault)
	return local && vault
}

// stopped は、L1 を書き換えて 10 秒たっても、L2 にも保管庫にも届かないかを返します。
func (p *pc) stopped() bool {
	p.w.t.Helper()
	serial++
	s, before := fmt.Sprintf("edit-%d", serial), p.w.configWrites()
	p.Write(L1, s)
	p.w.run(10 * time.Second)
	local, vault := p.Has(L2, s), p.w.configWrites() > before
	p.w.t.Logf("実際: %s の L1 を書き換えて 10 秒後、L2 に届いた=%v、保管庫に届いた=%v、状態=%s、理由=%q", p.Name, local, vault, p.u.State(), p.status().Reason)
	return !local && !vault
}

func (w *world) want(ok bool, format string, args ...any) {
	w.t.Helper()
	if !ok {
		w.t.Fatalf(format, args...)
	}
}
