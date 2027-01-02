package application

import (
	"errors"
	"slices"
	"strings"
	"time"

	rapp "github.com/perorin0418/tomonari/internal/replication/application"

	"github.com/perorin0418/tomonari/internal/desktop/domain"
)

// ここは、トレイの画面とブラウザーの画面（gui-serve）で違うところです（INV-0XFAMCNS）。操作そのものは共有します。

// Browser は、ブラウザーの画面の部品です。gui-serve は常駐ではないプロセスなので、状態と項目の一覧は、
// 状態のロックを取らず、何も書かない読み取りの口で読みます（INV-0XFAMDDH）。
type Browser struct {
	Observe *rapp.Observer
	// Quit は、常駐に終了を頼みます。
	Quit func() error
	// Log は、常駐のログの末尾を返します。
	Log func() (string, error)
	// Trouble は、保管庫の部品を用意できない理由です（無ければ空）。
	Trouble func() string
}

// reading は、状態と項目の一覧の読み取り元です。トレイは常駐の Engine、ブラウザーは読み取りの口です。
type reading interface {
	Troubles() []string
	QueueLength() int
	PendingNames() []rapp.ItemName
	Folders() ([]rapp.FolderView, error)
}

// observed は、常駐の Engine と読み取りの口の、共通の読み方です。
type observed struct {
	reading
	Health   func() rapp.SyncHealth
	Name     func() string // この PC の名前
	LastFull func() time.Time
}

func (d *Desk) source() observed {
	if b := d.Browser; b != nil {
		return observed{reading: b.Observe, Health: b.Observe.Health, LastFull: b.Observe.LastFull,
			Name: func() string { return b.Observe.Membership().Name }}
	}
	return observed{reading: d.Engine, Health: d.Engine.Health, LastFull: d.Engine.LastFull,
		Name: func() string { return d.Engine.Membership().Name }}
}

// browserOnly は、ブラウザーの画面だけの操作、trayOnly は、トレイの画面だけの操作です。
var (
	browserOnly = []string{"quit"}
	trayOnly    = []string{"browse"} // 選ぶ窓は、gui-serve の PC に出ても利用者に見えない
)

func (d *Desk) offers(op string) bool {
	if d.Browser != nil {
		return !slices.Contains(trayOnly, op)
	}
	return !slices.Contains(browserOnly, op)
}

// NotRunning は、常駐が動いていないときの見出しです。
const NotRunning = "常駐が動いていません"

// browserStatus は、読み取りの口の様子に合わせて、状態の答えを直します。
func (d *Desk) browserStatus(h rapp.SyncHealth, v *StatusView) {
	if !h.Running {
		v.Title, v.Lines = NotRunning, Describe(h, false)
		if v.Icon == domain.IconOK {
			v.Icon = domain.IconUpdateHeld // 同期していると見せない
		}
	}
	if err := d.Browser.Observe.Err(); err != nil {
		v.Troubles = append(v.Troubles, err.Error())
	}
	if d.Browser.Trouble != nil {
		if t := d.Browser.Trouble(); t != "" {
			v.Troubles = append(v.Troubles, t)
		}
	}
}

// withRecorded は、比べ終わらずに待つのをやめた結果に、前から覚えてある選び待ちを足します（待つ理由は残す）。
func (d *Desk) withRecorded(rep rapp.PendingReport, names []rapp.ItemName) (rapp.PendingReport, error) {
	if d.Browser == nil || !rep.TimedOut {
		return rep, nil
	}
	recorded, err := d.Browser.Observe.PendingRecorded(names)
	rep.Items = recorded.Items
	return rep, err
}

// browserPending は、選び待ちの一覧です。常駐が動いていないときは、このプロセスで保管庫と比べます（REQ-0XFB3YT0-07-JOIN）。
// 常駐が動いているときと、開いた画面の見直し（watch）では、状態のロックを取らず、何も書きません。
func (d *Desk) browserPending(watch bool) (any, error) {
	if !watch && !d.Browser.Observe.Health().Running {
		rep, err := d.Engine.CompareAlone(d.Sleep)
		if err != nil {
			return nil, err
		}
		if rep, err = d.withRecorded(rep, nil); err != nil {
			return nil, err
		}
		out := pendingOf(rep)
		if len(out.Waiting) > 0 {
			out.Later = d.later()
		}
		return out, nil
	}
	rep, err := d.Browser.Observe.PendingChoices()
	if err != nil {
		return nil, err
	}
	return pendingOf(rep), nil
}

// 上流の文のうち、Linux のブラウザーに合わないところです（INV-0XFAMCNS・REQ-0XFB3YT0-12）。
var browserWords = strings.NewReplacer(
	"タスクトレイの tomonari の画面の", "画面の",
	`、C:\Users\u\.claude\CLAUDE.md`, "",
)

// text は、上流から受け取った文を、画面の種類に合わせます。
func (d *Desk) text(s string) string {
	if d.Browser == nil {
		return s
	}
	return browserWords.Replace(s)
}

// later は、30 秒で比べ終わらなかったときの案内です。
func (d *Desk) later() string {
	if d.Browser != nil {
		return "比較が終わったら、違いがあれば状態の画面の「どちらを使うか選ぶ」から選べます"
	}
	return "比べ終わったら、違いがあればタスクトレイの tomonari の「選ぶのを待っている項目」から選べます"
}

// 画面の種類です。
const (
	TrayScreen    = "トレイ"
	BrowserScreen = "ブラウザー"
)

// ScreenView は、画面の種類と、種類で変わる文です。画面は、ここで受け取った文をそのまま出します。
type ScreenView struct {
	Kind          string `json:"kind"`
	Picker        bool   `json:"picker"`        // 置き場所を選ぶ窓を開ける
	FileExample   string `json:"fileExample"`   // 置き場所の入力例
	FolderExample string `json:"folderExample"` // フォルダーの置き場所の入力例
	AnotherPC     string `json:"anotherPC"`     // 別の PC に tomonari を入れる手順
	LeaveBody     string `json:"leaveBody"`     // 参加をやめる前の確かめの文
	QuitBody      string `json:"quitBody,omitempty"`
}

func (d *Desk) screen() ScreenView {
	if d.Browser == nil {
		return ScreenView{Kind: TrayScreen, Picker: true,
			FileExample: `C:\Users\you\.claude\CLAUDE.md`, FolderExample: `C:\Users\you\.claude\skills`,
			AnotherPC: "加えたい PC に tomonari.exe を置いて開くと、タスクトレイにアイコンが出ます（Linux では端末のコマンドで加えます）。",
			LeaveBody: "この PC の同期と自動アップデートが止まります。ファイルは消えません。タスクトレイのアイコンは残り、いつでも加え直せます。"}
	}
	return ScreenView{Kind: BrowserScreen,
		FileExample: "/home/you/.claude/CLAUDE.md", FolderExample: "/home/you/.claude/skills",
		AnotherPC: "加えたい PC に tomonari を置き、端末で tomonari gui-serve を実行してブラウザーで開きます。端末のコマンドでも加えられます。Windows では、tomonari を開いて出る画面から加えます。",
		LeaveBody: "この PC の同期と自動アップデートを停止します。ファイルは消えません。この画面は開いたままで、いつでも加え直せます。",
		QuitBody:  "この PC の同期と自動アップデートを停止します。この画面からは起動し直せません。常駐は次のログインで起動します。すぐに起動するには、端末で systemctl --user start tomonari を実行してください。"}
}

// Asked は、常駐に頼んだ結果の文です。
type Asked struct {
	Text string `json:"text"`
}

// QuitAsked は、常駐に終了を頼んだときの答えです。
const QuitAsked = "常駐に終了を頼みました"

func (d *Desk) quit(params) (any, error) {
	if d.Browser.Quit == nil {
		return nil, errors.New("常駐の終了を頼めません")
	}
	if err := d.Browser.Quit(); err != nil {
		return nil, err
	}
	return Asked{Text: QuitAsked}, nil
}

// LogView は、ログの末尾です。
type LogView struct {
	Path string `json:"path"`
	Text string `json:"text"`
}
