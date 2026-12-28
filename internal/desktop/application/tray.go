package application

import (
	"errors"
	"slices"
	"sync"

	"github.com/perorin0418/tomonari/internal/desktop/domain"
	rapp "github.com/perorin0418/tomonari/internal/replication/application"
)

// 利用者に見せる知らせの文。
const (
	AlreadyTitle = "tomonari はすでに動いています"
	AlreadyBody  = "タスクトレイの tomonari のアイコンから操作できます"
	NoWebTitle   = "画面を開けません"
	NoWebBody    = "画面を出す部品（WebView2 ランタイム）がこの PC にありません。Microsoft のサイトから「WebView2 ランタイム」を入れると開けます。入れなくても、端末の tomonari コマンドで同じ操作ができます（tomonari help）。同期は続けています"
)

// Page は、画面の開くページです。
type Page string

// 画面のページ。
const (
	PageStatus  Page = "status"
	PagePending Page = "pending"
)

// ErrNoWebView は、画面の部品の実行環境が無いことを表します（INV-0306）。
var ErrNoWebView = errors.New("画面を出す部品（WebView2 の実行環境）がありません")

// Icon は、トレイのアイコンの部品です。
type Icon interface {
	Show(icon domain.TrayIcon, tooltip string)
	Hide()
}

// Window は、画面の窓の部品です。もう開いていれば、前に出してそのページにします。
type Window interface {
	Open(page Page) error // 実行環境が無ければ ErrNoWebView
	Close()
}

// Notifier は、デスクトップの知らせを頼みます。
type Notifier func(title, body string) error

// Tray は、トレイの動かし方です。アイコンは同期の様子に従い、操作は Desk へ渡します。
type Tray struct {
	Desk   *Desk
	Icon   Icon
	Window Window
	Notify Notifier
	OnErr  func(error)

	mu   sync.Mutex
	tray *domain.Tray
}

func (t *Tray) state() *domain.Tray {
	if t.tray == nil {
		t.tray = domain.NewTray()
	}
	return t.tray
}

func (t *Tray) report(err error) {
	if err != nil && t.OnErr != nil {
		t.OnErr(err)
	}
}

// Start は、常駐のロックが取れた後に、今の同期の様子でアイコンを出します（INV-0303・INV-0304）。
func (t *Tray) Start() error {
	h := healthOf(t.Desk.Engine.Health())
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.state().Start(h); err != nil {
		return err
	}
	t.show()
	return nil
}

func (t *Tray) show() {
	i := t.tray.Icon()
	label := t.tray.Health().Title()
	if i == domain.IconOK && !t.tray.Health().Running {
		label = "始めています"
	}
	t.Icon.Show(i, "tomonari — "+label)
}

// OnHealth は、写しの SyncHealthChanged を受けて、アイコンを決め直します。
func (t *Tray) OnHealth(ev rapp.SyncHealthChanged) {
	t.mu.Lock()
	defer t.mu.Unlock()
	started := !t.state().Health().Running
	if t.tray.Observe(healthOf(ev.Health)) || started && t.tray.State() == domain.Running {
		t.show()
	}
}

// Menu は、トレイのメニューの中身です。
type Menu struct {
	Icon    domain.TrayIcon
	Lines   []string // 状態の文（押せない）
	Pending bool     // 選び待ちがある
	// Places は、同期できない置き場所ごとの短い文です（写しの文のまま）。あれば、Details の行を押すと状態の画面を開きます。
	Places  []string
	Details string
}

// Menu は、メニューを開いたときに、いまの様子から中身を作ります。
// 入れ替えの待ちが失敗に変わっても同期の様子の印は変わらないので、そのたびに自動アップデートの様子を読み直します。
func (t *Tray) Menu() Menu {
	t.mu.Lock()
	h := t.state().Health()
	t.mu.Unlock()
	m := Menu{Icon: h.Icon(), Lines: h.Lines(), Pending: h.PendingChoice}
	for _, u := range h.Uncopyable {
		m.Places = append(m.Places, u.Menu)
	}
	if len(m.Places) > 0 {
		m.Details = domain.DetailsLine
	}
	if h.UpdateHeld {
		if s := t.Desk.update().line(h.HeldReason); s != "" {
			m.Lines = slices.Insert(m.Lines, len(m.Lines)-1, s) // 最後の「常駐は動いています」の前に出す
		}
	}
	return m
}

// OpenScreen は、画面を開きます。画面の部品の実行環境が無ければ、入れ方と端末での操作を知らせます。
func (t *Tray) OpenScreen(page Page) {
	err := t.Window.Open(page)
	if errors.Is(err, ErrNoWebView) {
		t.report(t.Notify(NoWebTitle, NoWebBody))
		return
	}
	if err != nil {
		t.report(err)
		t.report(t.Notify(NoWebTitle, "画面を開けませんでした。端末の tomonari コマンドで同じ操作ができます。同期は続けています"))
	}
}

// OpenLog は、常駐のログを開きます。
func (t *Tray) OpenLog() {
	if err := t.Desk.OpenLog(); err != nil {
		t.report(err)
		t.report(t.Notify("ログを開けません", t.Desk.LogPath))
	}
}

// Quit は、同期と自動アップデートを止めてから、画面を閉じ、アイコンを消して終わります（INV-0305）。
// stop は常駐を止めるよう頼み、止まる（実行ファイルの入れ替えの途中なら、済む）まで戻りません。
func (t *Tray) Quit(stop func()) {
	stop()
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.state().Quit(); err != nil {
		return // もう終わっている
	}
	t.Window.Close()
	t.Icon.Hide()
}
