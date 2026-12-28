// Package domain は、デスクトップの操作（desktop。Windows のトレイと画面）の言葉です。
// 業務の規則は持たず、同期の様子の見せ方と、トレイが動き出して終わるまでだけを決めます（INV-0301）。
package domain

import "strings"

// OfflineReason は、つながっていない理由です。
type OfflineReason string

// つながっていない理由の種類。
const (
	NetworkDown OfflineReason = "network"
	AuthFailed  OfflineReason = "auth"
)

// SyncHealth は、写し（replication）から受け取った同期の様子の印の組です。
type SyncHealth struct {
	Running       bool // 常駐が同期の様子を確かめ始めている
	Offline       bool // つながっていない
	NotJoined     bool // 加わっていない
	Removed       bool // ほかの PC から外された
	LeavePending  bool // やめたことをまだ書けていない
	BadEntry      bool // 項目の記載の形が誤っている
	PendingChoice bool // 選び待ちの項目がある
	UpdateHeld    bool // 入れ替え待ちの停止

	NoticesOnly   bool // つながっていないのは、変更の知らせの受け取りだけ（保管庫は読み書きでき、同期は続いている）
	OfflineReason OfflineReason
	OfflineText   string // つながっていない理由の文（写しの文のまま）
	HeldReason    string // 止めている理由の文（写しの文のまま）
	Folders       string // 止めている・待っているフォルダーの文。1 行に 1 つ（写しの文のまま）。アイコンは変えない
	// Uncopyable は、1 分より長く同期できない置き場所です（写しが作った文のまま）。アイコンは変えません（POL-0301）。
	Uncopyable []UncopyablePlace
}

// UncopyablePlace は、同期できない置き場所 1 つの、写しが作った文です。
type UncopyablePlace struct {
	Item   ItemName
	Path   string
	Reason string
	Fix    string
	Menu   string // メニュー用の短い文
}

// DetailsLine は、同期できない場所があるときに、メニューの最後に置く行です。
const DetailsLine = "詳しくは状態の画面"

// TrayIcon は、トレイに出すアイコンです。
type TrayIcon string

// アイコンの種類。
const (
	IconRemoved       TrayIcon = "removed"
	IconPendingChoice TrayIcon = "pending-choice"
	IconOffline       TrayIcon = "offline"
	IconUpdateHeld    TrayIcon = "update-held"
	IconLeavePending  TrayIcon = "leave-pending"
	IconBadEntry      TrayIcon = "bad-entry"
	IconNotJoined     TrayIcon = "not-joined"
	IconOK            TrayIcon = "ok"
)

// Icons は、すべてのアイコンを、当てはめる順（POL-0301）に並べたものです。
func Icons() []TrayIcon {
	return []TrayIcon{IconRemoved, IconPendingChoice, IconOffline, IconUpdateHeld, IconLeavePending, IconBadEntry, IconNotJoined, IconOK}
}

// Label は、アイコンの短い名前です。
func (i TrayIcon) Label() string {
	switch i {
	case IconRemoved:
		return "ほかの PC から外されています"
	case IconPendingChoice:
		return "選ぶのを待っている項目があります"
	case IconOffline:
		return "つながっていません"
	case IconUpdateHeld:
		return "同期を止めています" // 理由（版の確かめ・入れ替え待ち・失敗）は、文で添える
	case IconLeavePending:
		return "やめたことを書くのを待っています"
	case IconBadEntry:
		return "同期する項目に、直しが要るものがあります"
	case IconNotJoined:
		return "同期に加わっていません"
	}
	return "同期しています"
}

// Title は、いまの様子を一言で言う見出しです。
func (h SyncHealth) Title() string {
	if i := h.Icon(); i != IconOffline || !h.NoticesOnly {
		return i.Label()
	}
	return "変更の知らせを受け取れません"
}

// has は、アイコンに当たる印が立っているかを返します。
func (h SyncHealth) has(i TrayIcon) bool {
	switch i {
	case IconRemoved:
		return h.Removed
	case IconPendingChoice:
		return h.PendingChoice
	case IconOffline:
		return h.Offline
	case IconUpdateHeld:
		return h.UpdateHeld
	case IconLeavePending:
		return h.LeavePending
	case IconBadEntry:
		return h.BadEntry
	case IconNotJoined:
		return h.NotJoined
	}
	return true
}

// Icon は、決まった順で最初に当たるアイコンです（POL-0301-ICON-PRIORITY）。
func (h SyncHealth) Icon() TrayIcon {
	for _, i := range Icons() {
		if h.has(i) {
			return i
		}
	}
	return IconOK
}

// Lines は、立っている印を、アイコンの順に、利用者に見せる文にします。アイコンに出さなかった印も、すべて出します。
// トレイのメニュー・画面・端末の状態のコマンドが、同じ文を出します。
func (h SyncHealth) Lines() []string {
	var out []string
	for _, i := range Icons() {
		if i != IconOK && h.has(i) {
			out = append(out, h.line(i))
		}
	}
	if h.Folders != "" {
		out = append(out, strings.Split(h.Folders, "\n")...)
	}
	switch {
	case h.Running && len(out) == 0:
		out = append(out, "同期しています")
	case h.Running:
		out = append(out, "常駐は動いています")
	case len(out) == 0:
		out = append(out, "始めています")
	}
	return out
}

func (h SyncHealth) line(i TrayIcon) string {
	switch i {
	case IconRemoved:
		return "ほかの PC から外されました。もう一度使うには、加え直してください"
	case IconPendingChoice:
		s := "どちらの中身を使うか、選ぶのを待っている項目があります"
		switch {
		case h.Offline && !h.NoticesOnly:
			s += "（つながったら選べます）"
		case h.UpdateHeld:
			s += "（停止が解けたら選べます）"
		}
		return s
	case IconOffline:
		s := h.OfflineText
		if s == "" {
			s = "保管庫につながっていない"
		}
		if h.NoticesOnly {
			return s
		}
		return "つながっていません：" + s
	case IconUpdateHeld:
		return "同期を止めています：" + h.HeldReason
	case IconLeavePending:
		s := "参加をやめたことを、まだ保管庫に書けていません"
		if !h.Offline && h.OfflineText != "" {
			s += "（" + h.OfflineText + "）"
		}
		return s
	case IconBadEntry:
		return "項目の記載の形の誤りか、この PC の置き場所のファイルの誤りがあります（内容は状態で確かめられます）"
	}
	return "この PC は、同期に加わっていません"
}
