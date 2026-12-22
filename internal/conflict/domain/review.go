// Package domain は、ぶつかりの解決（conflict）のドメイン層です。
// 止めたぶつかりを利用者に見せ、選べる結果の決まりと、通知を 1 回だけ頼む決まりを持ちます。
package domain

import (
	"errors"

	rdomain "github.com/perorin0418/tomonari/internal/replication/domain"
)

// 写しの公開の口が運ぶ値（REL-0002）。
type (
	// ItemName は項目の名前です。
	ItemName = rdomain.ItemName
	// ConflictId はぶつかりの識別です。
	ConflictId = rdomain.ConflictId
	// Conflict はぶつかりです。
	Conflict = rdomain.Conflict
	// FileVersion は、ある置き場所か保管庫の版です。
	FileVersion = rdomain.FileVersion
	// Resolution は、利用者が選んだ結果です。
	Resolution = rdomain.Resolution
)

// ChoiceKind は、利用者の選び方です。
type ChoiceKind string

// 写しの公開の口の返事（REL-0002）。
var (
	// ErrAlreadyResolved は、選ぶ前に解けていたので、選んだ結果を使わなかったことを表します。
	ErrAlreadyResolved = rdomain.ErrAlreadyResolved
	// ErrResolvedLocalWrite は、選んだ結果は受け付けたが、この PC の置き場所に書けなかったことを表します。
	ErrResolvedLocalWrite = rdomain.ErrResolvedLocalWrite
	// ErrResolutionRejected は、選んでいる間に版が変わったなどで、選んだ結果を受け付けなかったことを表します。
	ErrResolutionRejected = rdomain.ErrResolutionRejected
)

// 選び方。
const (
	ChooseVersion ChoiceKind = "version"
	ChooseMerged  ChoiceKind = "merged-content"
	ChooseDelete  ChoiceKind = "delete"
)

// ToResolution は、選び方を写しへ渡す選んだ結果にします。
func ToResolution(id ConflictId, kind ChoiceKind, versionID string, merged []byte, seen []string) Resolution {
	r := Resolution{ConflictID: id, VersionID: versionID, Merged: merged, Seen: seen}
	switch kind {
	case ChooseVersion:
		r.Choice = rdomain.ChooseVersion
	case ChooseMerged:
		r.Choice = rdomain.ChooseMerged
	case ChooseDelete:
		r.Choice = rdomain.ChooseDelete
	}
	return r
}

// ReviewState は、ぶつかりを見せている状態です。
type ReviewState string

// ぶつかりを見せている状態。
const (
	Awaiting  ReviewState = "awaiting"
	Submitted ReviewState = "submitted"
	Closed    ReviewState = "closed"
	Withdrawn ReviewState = "withdrawn"
)

// ConflictReview は、この PC で 1 つのぶつかりを利用者に見せ、選ばせることです。
type ConflictReview struct {
	ID       ConflictId
	Item     ItemName
	State    ReviewState
	Notified bool // この PC でデスクトップ通知を頼んだ（INV-0202）
}

// NotificationRequested は、デスクトップ通知を頼むイベントです（公開しない）。
type NotificationRequested struct {
	ID   ConflictId
	Item ItemName
}

// Open は、写しがぶつかりを見つけたときに見せ始めます。
// まだ通知していなければ通知を頼み、見せ直し・見つけ直しでは頼みません（INV-0202）。
func (r *ConflictReview) Open(c Conflict) (NotificationRequested, bool) {
	r.ID, r.Item = c.ID, c.Item
	if r.State != Submitted {
		r.State = Awaiting
	}
	if r.Notified {
		return NotificationRequested{}, false
	}
	r.Notified = true
	return NotificationRequested{ID: c.ID, Item: c.Item}, true
}

// ErrNotAwaiting は、選べる状態でないことを表します。
var ErrNotAwaiting = errors.New("このぶつかりは、今は選べません")

// Choose は、選んだ結果を写しへ渡す前に submitted に移ります。
func (r *ConflictReview) Choose() error {
	if r.State != Awaiting {
		return ErrNotAwaiting
	}
	r.State = Submitted
	return nil
}

// Accepted は、ぶつかりが解けた（この PC で選んだときも、ほかの PC で解けたときも）ときに閉じます。
func (r *ConflictReview) Accepted() {
	if r.State == Awaiting || r.State == Submitted {
		r.State = Closed
	}
}

// Rejected は、選んだ結果が拒まれたときに、もう一度選ばせます（通知はしない）。
func (r *ConflictReview) Rejected() {
	if r.State == Submitted {
		r.State = Awaiting
	}
}

// Withdraw は、ぶつかりが取り下げられたときに閉じ、通知の覚えを消します（INV-0202）。
func (r *ConflictReview) Withdraw() {
	if r.State == Awaiting || r.State == Submitted {
		r.State = Withdrawn
	}
	r.Notified = false
}

// ErrChoiceNotAllowed は、その種類のぶつかりでは選べない選び方であることを表します（INV-0201）。
var ErrChoiceNotAllowed = errors.New("項目の記載のぶつかりで選べるのは、示した版のどれかだけです")

// CheckChoice は、ぶつかりの種類に合った選び方かを確かめます（INV-0201）。
func CheckChoice(c Conflict, choice ChoiceKind, versionID string) error {
	switch choice {
	case ChooseVersion:
		if !c.Contains(versionID) {
			return errors.New("示していない版です。tomonari conflicts で示した版の番号を選んでください")
		}
		return nil
	case ChooseMerged, ChooseDelete:
		if c.Kind == rdomain.ItemEntry {
			return ErrChoiceNotAllowed
		}
		return nil
	}
	return errors.New("選び方が分かりません")
}

// IsEntry は、項目の記載のぶつかりかを返します。
func IsEntry(c Conflict) bool { return c.Kind == rdomain.ItemEntry }
