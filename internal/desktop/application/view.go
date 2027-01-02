// Package application は、デスクトップの操作（desktop）のアプリケーション層です。
// トレイと画面の操作を、上流（同期の一覧・写し・自動アップデート）の application 層の口へ渡し、答えと断る理由を
// そのまま返します。受け付けるかの判断は、上流だけが行います（INV-0301）。
package application

import (
	"time"

	"github.com/perorin0418/tomonari/internal/desktop/domain"
	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	uapp "github.com/perorin0418/tomonari/internal/update/application"
)

// healthOf は、写しの同期の様子を、トレイの言葉に置き換えます（REL-0005）。
func healthOf(h rapp.SyncHealth) domain.SyncHealth {
	out := domain.SyncHealth{
		Running: h.Running, Offline: h.Offline, NotJoined: h.NotJoined, Removed: h.Removed, LeavePending: h.LeavePending,
		BadEntry: h.BadEntry, PendingChoice: h.PendingChoice, UpdateHeld: h.Held, OfflineText: h.OfflineText, HeldReason: h.HeldReason, NoticesOnly: h.NoticesOnly, Folders: h.Folders,
	}
	for _, u := range h.UncopyablePlaces {
		out.Uncopyable = append(out.Uncopyable, domain.UncopyablePlace{Item: domain.ItemName(u.Item), Path: u.Path, Reason: u.Reason, Fix: u.Fix, Menu: u.Menu})
	}
	if h.Offline {
		out.OfflineReason = domain.NetworkDown
		if h.Auth {
			out.OfflineReason = domain.AuthFailed
		}
	}
	return out
}

// Describe は、同期の様子を、端末の状態のコマンドに出す文にします（トレイのメニューと同じ文）。
func Describe(h rapp.SyncHealth, daemon bool) []string {
	v := healthOf(h)
	v.Running, v.Folders = true, "" // フォルダーの様子は、状態のコマンドが項目ごとに詳しく出す
	lines := v.Lines()
	if !daemon {
		lines[len(lines)-1] = "常駐が動いていません"
	}
	return lines
}

// UpdateView は、画面に出す自動アップデートの様子です。端末の状態のコマンドと同じ中身です（INV-0308）。
type UpdateView struct {
	Version  domain.AppVersion `json:"version"`
	Mark     string            `json:"mark"`
	Progress string            `json:"progress"`
	Failed   string            `json:"failed,omitempty"`
	Reason   string            `json:"reason,omitempty"`
	Note     string            `json:"note,omitempty"`
}

func updateOf(s uapp.Status) UpdateView {
	return UpdateView{Version: domain.AppVersion(s.Version), Mark: s.Mark, Progress: s.Progress, Failed: s.Failed, Reason: s.Reason, Note: s.Note}
}

// line は、メニューの停止の文に添える 1 行です。写しから受け取った停止の理由と同じ文なら、出しません（AC-0010-11）。
func (u UpdateView) line(held string) string {
	switch {
	case u.Failed != "":
		return u.Failed + " への入れ替えに失敗：" + u.Reason
	case u.Reason != "" && u.Reason != held:
		return "入れ替え：" + u.Reason
	}
	return ""
}

// StatusView は、画面の「状態」に出す中身です。
type StatusView struct {
	Icon     domain.TrayIcon `json:"icon"`
	Title    string          `json:"title"`
	Lines    []string        `json:"lines"`
	Joined   bool            `json:"joined"`
	Removed  bool            `json:"removed"`
	Device   string          `json:"device"`   // この PC の名前（加わっていなければ、加えるときの名前の案）
	Queue    int             `json:"queue"`    // 送り待ちの件数
	LastFull *time.Time      `json:"lastFull"` // 保管庫の全体と突き合わせた時刻
	Pending  int             `json:"pending"`  // 選び待ちの項目の数
	Items    int             `json:"items"`
	Placed   int             `json:"placed"` // この PC で置き場所を指定した項目の数
	List     []ItemView      `json:"list"`   // 一覧にある項目
	Problems []ProblemView   `json:"problems"`
	Update   UpdateView      `json:"update"`
	SetUp    bool            `json:"setUp"` // 保管庫の設定が済んでいる
	Bucket   string          `json:"bucket"`
	Region   string          `json:"region"`
	Profile  string          `json:"profile"` // AWS のプロファイル名（空なら指定なし）
	Log      string          `json:"log"`
	Unlisted bool            `json:"unlisted"` // 項目の一覧か置き場所を読めない（件数は分からない）
	Reading  bool            `json:"reading"`  // 印はつながっていないでも、保管庫は読み書きでき、同期は続いている
	Troubles []string        `json:"troubles"` // 読めなかったもの（設定・置き場所のファイル）
	// Uncopyable は、1 分より長く同期できない置き場所の表です（写しが作った欄のまま。tomonari status と同じ中身）。
	Uncopyable []UncopyableView `json:"uncopyable"`
	// CompareHere は、常駐が止まっていて、画面から保管庫と比べて選べることです（ブラウザーの画面だけ）。
	CompareHere bool `json:"compareHere,omitempty"`
}

// UncopyableView は、状態の画面の「同期できない場所」の表の 1 行です。
type UncopyableView struct {
	Item   domain.ItemName `json:"item"`
	Path   string          `json:"path"`
	Reason string          `json:"reason"`
	Fix    string          `json:"fix"`
}

// DeleteCheckView は、「ファイルを消す」を押したときの、写しの確かめの口の答えです。Ask なら確かめの窓を出します。
type DeleteCheckView struct {
	Kind  string `json:"kind"`
	Text  string `json:"text"`
	Token string `json:"token,omitempty"`
	Ask   bool   `json:"ask"`
}

// DeleteView は、写しの消す口の答えです。文はそのまま見せます。
type DeleteView struct {
	Kind    string `json:"kind"`
	Text    string `json:"text"`
	Refused bool   `json:"refused"`
	Partial bool   `json:"partial"` // フォルダーの項目で、一部の中のファイルを消せなかった
}

// DeletableView は、フォルダーの項目で消すファイルを選ぶ窓に出す、同期している中のファイルのパスです。
type DeletableView struct {
	Paths   []string `json:"paths"`
	Note    string   `json:"note,omitempty"`    // つながっていないときの文（一覧は覚えている分）
	Refused string   `json:"refused,omitempty"` // 消せない理由（一覧は空。画面は選ぶ窓を開かずに出す）
}

// ProblemView は、項目の記載の誤りです。
type ProblemView struct {
	Title  string          `json:"title"`
	File   string          `json:"file"`
	Item   domain.ItemName `json:"item,omitempty"`
	Reason string          `json:"reason"`
	Remedy string          `json:"remedy"`
	// Discard は、捨てられる除外の記載のファイル名です（除外の記載の誤りだけ）。
	Discard string `json:"discard,omitempty"`
}

// ItemView は、同期の一覧の項目です。
type ItemView struct {
	Name      domain.ItemName `json:"name"`
	State     string          `json:"state"` // listed・removed・invalid
	Locations []string        `json:"locations"`
	Pending   bool            `json:"pending"` // どちらを使うか選ぶのを待っている
	Fixable   bool            `json:"fixable"` // 記載が誤っていて、足し直せば直る
	Kind      string          `json:"kind"`    // file・folder（記載が誤っていて分からなければ空）
	Again     []string        `json:"again"`   // 外した項目を、もう一度足せる種類（2 つあれば、利用者が選ぶ）
	Hint      string          `json:"hint"`    // 記載が誤っているときの、種類の手がかり（分からなければ空）
	Excludes  []string        `json:"excludes"`
	Notes     []string        `json:"notes"`   // 項目に起きていることの文（端末の状態のコマンドと同じ文）
	Stopped   bool            `json:"stopped"` // 項目か、置き場所のどれかの同期を止めている
	Skipped   []SkippedView   `json:"skipped"` // 対象外のファイル
	Rest      int             `json:"rest"`    // Skipped に入れていない、対象外のファイルの件数
	Waiting   []WaitingPlace  `json:"waiting"` // ほかの PC が最初の分を送り終えるのを待っている置き場所
	Sealed    []string        `json:"sealed"`  // 復号できない除外の記載の名前（捨てられる）
}

// SkippedView は、対象外のファイル 1 つです。
type SkippedView struct {
	Location string `json:"location"`
	Path     string `json:"path"`
	Reason   string `json:"reason"`
}

// WaitingPlace は、最初の分を待っている置き場所です。
type WaitingPlace struct {
	Location string `json:"location"`
	Device   string `json:"device"`
}

// ItemAdded は、項目を足した結果です。置き場所だけが断られたときは、その理由を添えます（項目は足されている）。
type ItemAdded struct {
	Refused   string   `json:"refused,omitempty"`
	Inherited []string `json:"inherited,omitempty"` // 外す前から引き継いだ除外
}

// ItemsView は、同期の一覧です。
type ItemsView struct {
	Items    []ItemView    `json:"items"`
	Problems []ProblemView `json:"problems"`
}

// SideView は、選び待ちで見せる、手元の置き場所か共有の中身です。
type SideView struct {
	Location string     `json:"location,omitempty"`
	Exists   bool       `json:"exists"`
	Known    bool       `json:"known"` // 中身を見られる（つながっていないときの共有は false）
	State    string     `json:"state"`
	At       *time.Time `json:"at"`
	Maker    string     `json:"maker,omitempty"`
	Text     string     `json:"text"`
	Binary   bool       `json:"binary"`
	Diff     string     `json:"diff,omitempty"` // 手元から共有への差分
}

// PendingView は、選び待ちの項目です。
type PendingView struct {
	Name   domain.ItemName `json:"name"`
	Why    string          `json:"why"`
	Locals []SideView      `json:"locals"`
	Shared SideView        `json:"shared"`
	Token  string          `json:"token"`
	Folder *PendingFolder  `json:"folder,omitempty"` // フォルダーの項目の選び待ち
}

// PendingFolder は、フォルダーの項目の選び待ちです。違うファイルを、まとめて 1 回で選びます。
type PendingFolder struct {
	Locations []string        `json:"locations"`
	Differs   []PendingDiffer `json:"differs"`
	NoShared  bool            `json:"noShared"` // 共有のものがまだ無い
	Differed  bool            `json:"differed"` // 違うファイルの方は、もう選んだ
}

// PendingDiffer は、中身の違うファイルです。中身は pending file で見ます。
type PendingDiffer struct {
	Path   string     `json:"path"`
	Locals []SideView `json:"locals"`
	Shared SideView   `json:"shared"`
}

// WaitingView は、まだ保管庫と比べていない項目です。
type WaitingView struct {
	Name   domain.ItemName `json:"name"`
	Reason string          `json:"reason"`
}

// PendingList は、選び待ちの一覧です。
type PendingList struct {
	Items   []PendingView `json:"items"`
	Waiting []WaitingView `json:"waiting"`
	// Later は、30 秒で比べ終わらなかったときの案内です。
	Later  string `json:"later,omitempty"`
	Joined bool   `json:"joined"` // この PC は加わっている（await の答えだけ）
}

func timeOf(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func pendingOf(rep rapp.PendingReport) PendingList {
	out := PendingList{Items: []PendingView{}, Waiting: []WaitingView{}}
	for _, it := range rep.Items {
		out.Items = append(out.Items, pendingView(it))
	}
	for _, w := range rep.Waiting {
		out.Waiting = append(out.Waiting, WaitingView{Name: domain.ItemName(w.Name), Reason: w.Reason})
	}
	return out
}

func pendingView(it rapp.PendingItem) PendingView {
	v := PendingView{Name: domain.ItemName(it.Name), Why: it.Why(), Token: it.Token, Shared: sideOf(it.Shared), Folder: folderOf(it.Folder)}
	v.Shared.Known, v.Shared.State = it.SharedOK, it.SharedState()
	for _, l := range it.Locals {
		s := sideOf(l)
		s.Known, s.State = true, l.State()
		if it.SharedOK {
			s.Diff = rapp.UnifiedDiff("この PC", "共有の中身", l, it.Shared)
		}
		v.Locals = append(v.Locals, s)
	}
	return v
}

func folderOf(p *rapp.PendingFolder) *PendingFolder {
	if p == nil {
		return nil
	}
	out := &PendingFolder{Locations: p.Locations, Differs: []PendingDiffer{}, NoShared: p.NoShared, Differed: p.Differed}
	for _, d := range p.Differs {
		v := PendingDiffer{Path: d.Path, Shared: stateOf(d.Shared), Locals: []SideView{}}
		for _, l := range d.Locals {
			v.Locals = append(v.Locals, stateOf(l))
		}
		out.Differs = append(out.Differs, v)
	}
	return out
}

// stateOf は、中身を読まずに分かる様子だけです。
func stateOf(s rapp.PendingSide) SideView {
	return SideView{Location: s.Location, Exists: s.Exists, State: s.State(), At: timeOf(s.At), Maker: s.Maker}
}

func sideOf(s rapp.PendingSide) SideView {
	text, isText := rapp.Describe(s)
	return SideView{Location: s.Location, Exists: s.Exists, At: timeOf(s.At), Maker: s.Maker, Text: text, Binary: s.Exists && !isText}
}

// VersionView は、戻せる版です。
type VersionView struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`
	At      time.Time `json:"at"`
	Expires time.Time `json:"expires"`
	Maker   string    `json:"maker"`
	Size    int       `json:"size"`
	Path    string    `json:"path,omitempty"` // フォルダーの項目での、中のファイルのパス
	By      string    `json:"by,omitempty"`   // 消した PC（フォルダーの項目の、消す前の版だけ）
	Deleted bool      `json:"deleted"`        // 消す前の版（まとめて戻せる）
}

func versionsOf(vs []rapp.BackupView) []VersionView {
	out := []VersionView{}
	for _, v := range vs {
		out = append(out, VersionView{ID: v.ID, Kind: v.KindText(), At: v.At, Expires: v.Expires, Maker: v.Maker, Size: v.Size, Path: v.Path, By: v.By, Deleted: v.Deleted()})
	}
	return out
}

// ContentView は、前の版の中身と、いまの共有の中身との違いです。
type ContentView struct {
	Same   bool   `json:"same"`
	Binary bool   `json:"binary"`
	Diff   string `json:"diff,omitempty"`
}

// DeviceView は、加わっている PC です。
type DeviceView struct {
	Name     string     `json:"name"`
	Self     bool       `json:"self"`
	LastFull *time.Time `json:"lastFull"`
}
