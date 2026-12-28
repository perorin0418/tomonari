// Package domain は、写し（replication）のドメイン層です。
// 写すファイルの状態、新しい方の判定、消す前の版と上書きされた版、鍵、PC の参加の決まりを持ちます。
// 外の部品（S3・SQS・暗号・ファイル）には直接触れず、ports.go のインターフェースを通します。
package domain

import (
	"errors"
	"math"
	"time"
)

// ItemName は写す対象を見分ける名前です。
type ItemName string

// Kind は写すファイルの種類です。
type Kind string

// 写すファイルの種類。
const (
	ConfigFile Kind = "config-file"
	ItemEntry  Kind = "item-entry"
)

// ReplicaState は写すファイルの状態です。
type ReplicaState string

// 写すファイルの状態。
const (
	Untracked ReplicaState = "untracked"
	Syncing   ReplicaState = "syncing"
	// AwaitingChoice は、手元のファイルと共有の中身のどちらを使うかを、利用者が選ぶまで待つ状態です（INV-0127）。
	AwaitingChoice ReplicaState = "pending_choice"
	Suspended      ReplicaState = "suspended"
)

// RetentionDays は消す前の版を戻せる日数です（INV-0107）。
const RetentionDays = 30

// Retention は消す前の版を戻せる期間です。
const Retention = RetentionDays * 24 * time.Hour

// ReplicaFile は、1 つの項目の、この PC での写しの状態と、置き場所ごとのそろった版を持ちます。
type ReplicaFile struct {
	Name   ItemName
	Kind   Kind
	State  ReplicaState
	Places map[string]*Place `json:",omitempty"` // 置き場所ごとの、そろった版（INV-0115）
	// VaultVersion は、最後にそろえた保管庫の版の識別（S3 の ETag など）です。
	VaultVersion string `json:",omitempty"`
	// Unsent は、この PC の中でそろえて、まだ保管庫へ送っていない版です（送り待ち。POL-0102）。
	Unsent *Version `json:",omitempty"`
	// Unseen は、Unsent が、届いた中身を書けていない置き場所の変更から来ていて、保管庫の版を見ていないことです。
	Unseen bool `json:",omitempty"`
	// Contents は、そろった版と送り待ちの版の中身です（指紋ごと）。
	Contents map[string][]byte `json:",omitempty"`
	Pending  *PendingChoice    `json:",omitempty"`
	// Removed は、一覧から外れていることです。Relisted は、一覧に戻って、まだ保管庫と比べ終えていないことです。
	Removed     bool      `json:",omitempty"`
	SelfRemoved bool      `json:",omitempty"` // この PC で外した
	Relisted    bool      `json:",omitempty"`
	RelistedAt  time.Time `json:",omitzero"`
	Marked      bool      `json:",omitempty"` // 配ったことのある印が保管庫にあると確かめた（INV-0129）
	Migrated    bool      `json:",omitempty"` // 前の tomonari の版から移して、まだ比べ終えていない
	// Touch は、項目の記載に映す、設定ファイルの変更の比べる時刻です（INV-0128）。
	Touch time.Time `json:",omitzero"`
	// ここから下は、中のファイルだけが使います（POL-0145）。
	Meta   *VaultMeta `json:",omitempty"` // 最後に読んだ保管庫の版（中身は持たない）
	Exec   *ExecMark  `json:",omitempty"` // この PC の知っている実行権（POL-0159）
	Chosen bool       `json:",omitempty"` // Unsent は、選び待ちで利用者が選んだもの（負けた PC に知らせない）
	From   string     `json:",omitempty"` // Unsent の変更があった置き場所
	Back   bool       `json:",omitempty"` // Unsent は、前の版を戻したもの（置き換えたことを、戻したとして知らせる）
}

// VaultMeta は、保管庫の版の付随情報です。
type VaultMeta struct {
	Tag    string `json:",omitempty"` // 空なら、保管庫に版も消した印も無い
	Shared bool   `json:",omitempty"` // 版は無いが、配ったことのある印がある
	Now    Version
	Exec   bool      `json:",omitempty"`
	ExecAt time.Time `json:",omitzero"`
	ID     string    `json:",omitempty"`
	Prev   []string  `json:",omitempty"`
}

// ExecMark は、実行権の有無と、変わったと見つけた時刻です（POL-0159-EXEC-BIT）。
type ExecMark struct {
	On     bool
	At     time.Time
	Unsent bool `json:",omitempty"`
}

// Place は、置き場所について覚えていることを返します。無ければ作ります。
func (r *ReplicaFile) Place(loc string) *Place {
	if r.Places == nil {
		r.Places = map[string]*Place{}
	}
	p := r.Places[loc]
	if p == nil {
		p = &Place{}
		r.Places[loc] = p
	}
	return p
}

// HasBase は、そろった版が v と同じ置き場所があるかを返します。
func (r *ReplicaFile) HasBase(v Version) bool {
	for _, p := range r.Places {
		if p.Base != nil && p.Base.Same(v) {
			return true
		}
	}
	return false
}

// Compared は、保管庫とそろったことのある置き場所があるかを返します。
func (r *ReplicaFile) Compared() bool {
	for _, p := range r.Places {
		if p.Vault != nil {
			return true
		}
	}
	return false
}

// StartPending は、選び待ちにします。すでに選び待ちなら、理由だけを新しくします（知らせたかどうかは残す）。
func (r *ReplicaFile) StartPending(reason PendingReason, now time.Time) {
	r.State = AwaitingChoice
	if r.Pending == nil {
		r.Pending = &PendingChoice{Since: now}
	}
	r.Pending.Reason = reason
}

// ClearPending は、選び待ちを終えて syncing に戻します。
func (r *ReplicaFile) ClearPending() { r.Pending, r.State = nil, Syncing }

// Suspend は、記載の形が誤っているので、写すのを止めます。そろった版と選び待ちは持ったままにします。
func (r *ReplicaFile) Suspend() {
	if r.State == Syncing || r.State == AwaitingChoice {
		r.State = Suspended
	}
}

// Resume は、写すのを始めるか、止めていたところへ戻します。
func (r *ReplicaFile) Resume() {
	r.State = Syncing
	if r.Pending != nil {
		r.State = AwaitingChoice
	}
}

// RemoveItem は、一覧から外れたので untracked にします。そろった版は覚えておき、選び待ちだった置き場所は、
// 一覧に戻ったときにまた選ばせます（INV-0115）。
func (r *ReplicaFile) RemoveItem(self bool) {
	if r.Pending != nil {
		for _, p := range r.Places {
			switch {
			case p.Missing:
				p.Missing = false
			case r.Pending.Reason == PendingExpired:
				p.Vault, p.Ask = nil, true
			case p.Vault == nil:
				p.Ask = true
			}
		}
	}
	r.State, r.Pending, r.Unsent, r.VaultVersion = Untracked, nil, nil, ""
	r.Removed, r.Relisted, r.Marked = true, false, false
	r.SelfRemoved = r.SelfRemoved || self
}

// Relist は、一覧に戻ったことを覚えます。
func (r *ReplicaFile) Relist(now time.Time) {
	r.Removed, r.Marked = false, false
	r.Relisted, r.RelistedAt = true, now
	for _, p := range r.Places {
		p.Compared = false
	}
}

// Forget は、覚えていることをすべて捨てて untracked にします（置き場所が 0 になった・加え直した）。
func (r *ReplicaFile) Forget() {
	*r = ReplicaFile{Name: r.Name, Kind: r.Kind, State: Untracked, Removed: r.Removed, SelfRemoved: r.SelfRemoved}
}

// KeepContents は、そろった版と送り待ちの版が使う中身だけを残します。
func (r *ReplicaFile) KeepContents() {
	used := map[string]bool{}
	for _, p := range r.Places {
		if p.Base != nil {
			used[p.Base.Hash] = true
		}
	}
	if r.Kind == FolderMember {
		clear(used) // 中のファイルのそろった版の中身は、保管庫か、変わっていない置き場所から読む
	}
	if r.Unsent != nil {
		used[r.Unsent.Hash], used[r.Unsent.Before] = true, true
	}
	for h := range r.Contents {
		if !used[h] {
			delete(r.Contents, h)
		}
	}
}

// BackupState は消す前の版の状態です。
type BackupState string

// 消す前の版の状態。
const (
	Kept      BackupState = "kept"
	Restoring BackupState = "restoring"
	Restored  BackupState = "restored"
	Expired   BackupState = "expired"
	Purged    BackupState = "purged"
)

// BackupKind は、残した中身の種類です。
type BackupKind string

// 残した中身の種類（INV-0105）。
const (
	BeforeDelete BackupKind = "deleted"     // 消す前の版
	Overwritten  BackupKind = "overwritten" // 上書きされた版
)

// DeletedBackup は、消す前の版か、上書きされた版です。
type DeletedBackup struct {
	Item      ItemName
	Kind      BackupKind
	DeletedAt time.Time // 消した時刻か、上書きした時刻
	Maker     string    // その中身を作った PC の名前（前の版の tomonari が残したものは空）
	Content   []byte
	State     BackupState
	Key       string // 保管庫での名前
	// ここから下は、中のファイルの版だけが持ちます（POL-0157）。
	Path      string
	Exec      bool
	DeletedBy string    // 消した PC の名前
	ErasedAt  time.Time // 消したことの比べる時刻
}

// Restorable は、今戻せるかを返します（INV-0108。30 日を過ぎていれば戻せない）。
func (b DeletedBackup) Restorable(now time.Time) bool {
	return now.Sub(b.DeletedAt) <= Retention
}

// ExpiryTagDays は、保管庫に置くときの期限切れのタグの日数です（N = ceil(30 − 経過日数)、1 が下限）。
func ExpiryTagDays(deletedAt, uploadAt time.Time) int {
	elapsed := uploadAt.Sub(deletedAt).Hours() / 24
	n := int(math.Ceil(float64(RetentionDays) - elapsed))
	if n < 1 {
		n = 1
	}
	if n > RetentionDays {
		n = RetentionDays
	}
	return n
}

// KeyState は鍵の状態です。
type KeyState string

// 鍵の状態。
const (
	Unverified KeyState = "unverified"
	Verified   KeyState = "verified"
)

// VaultKey は、合言葉から作る暗号の鍵の状態です（INV-0109〜0111）。
type VaultKey struct{ State KeyState }

// MembershipState は PC の参加の状態です。
type MembershipState string

// PC の参加の状態。
const (
	Joining MembershipState = "joining"
	Joined  MembershipState = "joined"
	Left    MembershipState = "left"
)

// DeviceMembership は、この PC が同期に加わっているかです（INV-0112・INV-0120〜0124）。
type DeviceMembership struct {
	State     MembershipState
	DeviceID  string // 加わるたびに作る、使い回さない PC の識別
	Name      string
	QueueRef  string
	SubRef    string
	RemovedBy bool // ほかの PC から外された
}

// QueueName は、PC の識別を入れた SQS のキューの名前です（加え直したキューが古いキューと同じ名前にならない）。
func QueueName(deviceID string) string { return "tomonari-" + deviceID }

// ErrNotVerified は、鍵が確かめられていないことを表します（INV-0113・POL-0104）。
var ErrNotVerified = errors.New("合言葉が確かめられていません。tomonari setup で合言葉を入れてください")

// ErrRemoved は、ほかの PC から参加をやめさせられたことを表します（INV-0121）。
var ErrRemoved = errors.New("この PC はほかの PC から外されました。もう一度使うには tomonari join を打ってください")

// ErrOffline は、保管庫につながらないことを表します。
var ErrOffline = errors.New("保管庫につながりません")

// ErrPrecondition は、条件付きの書き込みの条件が外れたことを表します（INV-0114）。
var ErrPrecondition = errors.New("保管庫の版が変わっていました")

// ErrNotFound は、保管庫にその名前が無いことを表します。
var ErrNotFound = errors.New("保管庫にありません")

// ErrQueueMissing は、SQS のキューが無いことを表します。
var ErrQueueMissing = errors.New("SQS のキューがありません")

// ErrLocalWrite は、選んだ・戻した結果を保管庫に書いたが、この PC の置き場所に書けなかったことを表します。
var ErrLocalWrite = errors.New("結果は受け付け、ほかの PC へ届けています。ただし、この PC の置き場所に書けませんでした（書けるようになったら書き直します）")
