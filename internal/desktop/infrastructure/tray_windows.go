package infrastructure

import (
	"strings"
	"time"

	"fyne.io/systray"

	"github.com/perorin0418/tomonari/internal/desktop/application"
	"github.com/perorin0418/tomonari/internal/desktop/domain"
)

// menuRefresh は、メニューの中身を見直す間隔です。Windows ではメニューが開いたという知らせが来ないので、
// 前もって書き換えておきます（fyne.io/systray v1.12.2 のソースで確かめた）。
const menuRefresh = time.Second

// maxLines は、メニューの状態の文の行数の上限です（印の種類と、入れ替えの 1 行と、常駐の 1 行）。
const maxLines = 10

// maxPlaces は、メニューに出す同期できない場所の行数の上限です（残りは状態の画面で見る）。
const maxPlaces = 8

// TrayIcon は、タスクトレイのアイコンとメニューです。
type TrayIcon struct {
	changed chan struct{}
}

// NewTrayIcon は、タスクトレイのアイコンを作ります。
func NewTrayIcon() *TrayIcon {
	sharp()
	return &TrayIcon{changed: make(chan struct{}, 1)}
}

// Show は、アイコンと、重ねたときの文を変えます。
func (i *TrayIcon) Show(icon domain.TrayIcon, tooltip string) {
	systray.SetIcon(ICO(icon))
	systray.SetTooltip(tooltip)
	select {
	case i.changed <- struct{}{}:
	default:
	}
}

// Hide は、アイコンを消して、Run を終わらせます。
func (i *TrayIcon) Hide() { systray.Quit() }

// Run は、メニューを作って、アイコンを消すまで動き続けます。実行ファイルの最初のスレッドから呼びます。
// ready はアイコンを出せるようになったときに、quit は利用者が「終了」を選んだときと、Windows を終えるときに呼びます。
func (i *TrayIcon) Run(t *application.Tray, ready, quit func()) {
	systray.Run(func() {
		var lines []*line
		for n := 0; n < maxLines; n++ {
			it := systray.AddMenuItem("", "")
			it.Disable()
			it.Hide()
			lines = append(lines, &line{item: it})
		}
		var places []*line
		for n := 0; n < maxPlaces; n++ {
			it := systray.AddMenuItem("", "")
			it.Disable()
			it.Hide()
			places = append(places, &line{item: it})
		}
		details := &line{item: systray.AddMenuItem("", "")}
		details.item.Hide()
		systray.AddSeparator()
		pending := &line{item: systray.AddMenuItem("", "")}
		pending.item.Hide()
		open := systray.AddMenuItem("画面を開く", "")
		logs := systray.AddMenuItem("ログを開く", "")
		systray.AddSeparator()
		end := systray.AddMenuItem("終了（同期も止まります）", "")
		systray.SetOnTapped(func() { go t.OpenScreen(application.PageStatus) })
		ready()
		tick := time.NewTicker(menuRefresh)
		defer tick.Stop()
		for {
			m := t.Menu()
			for n, l := range lines {
				if n < len(m.Lines) {
					l.set(m.Lines[n])
				} else {
					l.set("")
				}
			}
			for n, l := range places {
				if n < len(m.Places) {
					l.set(m.Places[n])
				} else {
					l.set("")
				}
			}
			details.set(m.Details)
			if m.Pending {
				pending.set("選ぶのを待っている項目…")
			} else {
				pending.set("")
			}
			select {
			case <-tick.C:
			case <-i.changed:
			case <-details.item.ClickedCh:
				go t.OpenScreen(application.PageStatus)
			case <-pending.item.ClickedCh:
				go t.OpenScreen(application.PagePending)
			case <-open.ClickedCh:
				go t.OpenScreen(application.PageStatus)
			case <-logs.ClickedCh:
				go t.OpenLog()
			case <-end.ClickedCh:
				go quit()
				return
			}
		}
	}, quit)
}

// line は、メニューの 1 行です。文が変わったときだけ書き換え、空なら隠します。
type line struct {
	item *systray.MenuItem
	text string
}

func (l *line) set(text string) {
	if text == l.text {
		return
	}
	l.text = text
	if text == "" {
		l.item.Hide()
		return
	}
	l.item.SetTitle(strings.ReplaceAll(text, "&", "&&")) // メニューでは & が下線の印になる
	l.item.Show()
}
