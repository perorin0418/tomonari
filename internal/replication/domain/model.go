// Package domain は、写し（replication）のドメイン層です。
// 写すファイルの状態、ぶつかりの判定、消す前の版、鍵、PC の参加の決まりを持ちます。
// 外の部品（S3・SQS・暗号・ファイル）には直接触れず、ports.go のインターフェースを通します。
package domain

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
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
	Stopped   ReplicaState = "stopped"
	Suspended ReplicaState = "suspended"
)

// RetentionDays は消す前の版を戻せる日数です（INV-0107）。
const RetentionDays = 30

// Retention は消す前の版を戻せる期間です。
const Retention = RetentionDays * 24 * time.Hour

// FileVersion は、ある置き場所か保管庫にある、ある時点の中身 1 つ、または消した印です。
type FileVersion struct {
	ID      string // 中身から作る識別（"h:<sha256>"）か、消した印（"deleted"）
	Place   string // 置き場所のパス・PC の名前・"vault"
	Exists  bool
	Content []byte
	At      time.Time
}

// DeletedVersionID は消した印の版の識別です。
const DeletedVersionID = "deleted"

// VersionID は、中身から版の識別を作ります。どの PC でも同じ中身なら同じ値です。
func VersionID(exists bool, hash string) string {
	if !exists {
		return DeletedVersionID
	}
	return "h:" + hash
}

// BaseVersion は、前回すべての置き場所で中身が同じになったときの版です（そろった版）。
type BaseVersion struct {
	VaultVersion string // 保管庫での版の識別（S3 の ETag など）。まだ保管庫に送っていなければ空
	Hash         string
	Deleted      bool
	Content      []byte // そろった版の中身（消したときの消す前の版に使う）
}

// ID はそろった版の識別を返します。
func (b BaseVersion) ID() string { return VersionID(!b.Deleted, b.Hash) }

// ConflictId は、ぶつかりの識別です（INV-0119）。最初に止めたときに決め、変えません。
type ConflictId string

// NewConflictId は、ぶつかりの識別を作ります。そろった版があればそれを、無ければ最初に止めたときの
// 保管庫の版の識別（無ければ「none」）と、この PC の置き場所の版の識別の組を使います。
func NewConflictId(name ItemName, kind Kind, base *BaseVersion, vaultVersion string, localIDs []string) ConflictId {
	if base != nil {
		return ConflictId(fmt.Sprintf("%s|%s|base:%s:%s", name, kind, base.VaultVersion, base.ID()))
	}
	if vaultVersion == "" {
		vaultVersion = "none"
	}
	ids := append([]string(nil), localIDs...)
	sort.Strings(ids)
	return ConflictId(fmt.Sprintf("%s|%s|first:%s|%s", name, kind, vaultVersion, strings.Join(ids, ",")))
}

// Conflict はぶつかりです。項目の名前・種類・置き場所ごとの版・そろった版を持ちます。
type Conflict struct {
	ID       ConflictId
	Item     ItemName
	Kind     Kind
	Versions []FileVersion
	Base     *BaseVersion
	At       time.Time
	// VaultVersion は、ぶつかりを示したときの保管庫の版の識別です（ほかの PC で解けたかの判定に使う）。
	VaultVersion string
}

// Contains は、版の識別がぶつかりに示した版に含まれるかを返します。
func (c Conflict) Contains(id string) bool {
	for _, v := range c.Versions {
		if v.ID == id {
			return true
		}
	}
	return false
}

// ChoiceKind は、選んだ結果の種類です。
type ChoiceKind string

// 選んだ結果の種類。
const (
	ChooseVersion ChoiceKind = "version"
	ChooseMerged  ChoiceKind = "merged-content"
	ChooseDelete  ChoiceKind = "delete"
)

// Resolution は、ぶつかりに対して利用者が選んだ結果です。
type Resolution struct {
	ConflictID ConflictId
	Choice     ChoiceKind
	VersionID  string   // ChooseVersion のとき
	Merged     []byte   // ChooseMerged のとき
	Seen       []string // 利用者が見ていた各版の識別
}

// ErrResolutionRejected は、選んだ結果を受け付けないことを表します（INV-0106）。
var ErrResolutionRejected = errors.New("選んだ結果を受け付けられません")

// ValidateResolution は、選んだ結果が今のぶつかりに合うかを確かめます（INV-0106）。
// 見ていた版が今の版と食い違えば拒みます。項目の記載では、示した版のどれかだけを受け付けます。
func ValidateResolution(c Conflict, r Resolution) error {
	if r.ConflictID != c.ID {
		return fmt.Errorf("%w：ぶつかりの識別が違います", ErrResolutionRejected)
	}
	current := map[string]bool{}
	for _, v := range c.Versions {
		current[v.ID] = true
	}
	seen := map[string]bool{}
	for _, id := range r.Seen {
		seen[id] = true
	}
	if len(seen) != len(current) {
		return fmt.Errorf("%w：選んでいる間に版が変わりました", ErrResolutionRejected)
	}
	for id := range current {
		if !seen[id] {
			return fmt.Errorf("%w：選んでいる間に版が変わりました", ErrResolutionRejected)
		}
	}
	switch r.Choice {
	case ChooseVersion:
		if !current[r.VersionID] {
			return fmt.Errorf("%w：示していない版です", ErrResolutionRejected)
		}
	case ChooseMerged, ChooseDelete:
		if c.Kind == ItemEntry {
			return fmt.Errorf("%w：項目の記載のぶつかりで選べるのは、示した版のどれかだけです", ErrResolutionRejected)
		}
	default:
		return fmt.Errorf("%w：選び方が分かりません", ErrResolutionRejected)
	}
	return nil
}

// ReplicaFile は、1 つの項目の、この PC での写しの状態とそろった版を持ちます。
type ReplicaFile struct {
	Name         ItemName
	Kind         Kind
	State        ReplicaState
	Base         *BaseVersion
	LocalChanged bool      // そろった版の後に、観測した中身の指紋が一度でも違った（INV-0101）
	LocalDeleted time.Time // この PC で消した時刻（まだ送っていない消した印）
	Conflict     *Conflict
	// RejoinDeleted は、加え直したとき、外されていた間に手元で消していた（送り待ちの消した印を含む）ことを表します。
	// 保管庫に版があれば、ぶつかりとして止めて選ばせます（INV-0121）。
	RejoinDeleted bool
	// Confirmed は、そろった版を書いたか、そろった版と同じと確かめた置き場所です。
	// ここに無い置き場所（後から足した置き場所）は、そろった版が無いときと同じ判定にかけます（REQ-0003-02）。
	Confirmed []string
	// Rewrite は、そろった版を書こうとして書けなかった置き場所です（次の見回りで書き直す。変わったとは数えない）。
	Rewrite []string
}

// IsConfirmed は、置き場所がそろった版と結び付いているかを返します。
func (r *ReplicaFile) IsConfirmed(loc string) bool {
	for _, l := range r.Confirmed {
		if l == loc {
			return true
		}
	}
	return false
}

// Track は untracked から syncing に移します。
func (r *ReplicaFile) Track() { r.State = Syncing }

// DropBase は untracked に移り、そろった版を捨てます（INV-0115）。
func (r *ReplicaFile) DropBase() {
	r.State = Untracked
	r.Base = nil
	r.Confirmed = nil
	r.Rewrite = nil
	r.LocalChanged = false
	r.LocalDeleted = time.Time{}
	r.Conflict = nil
}

// Stop は、ぶつかりとして止めます。識別は最初に止めたときに決めて変えません（INV-0119）。
func (r *ReplicaFile) Stop(c Conflict) {
	if r.Conflict != nil && r.State == Stopped {
		c.ID = r.Conflict.ID
	}
	r.State = Stopped
	r.Conflict = &c
}

// Side は、判定に使う一方の側（この PC か保管庫）の今の様子です。
type Side struct {
	Exists  bool
	Hash    string
	Version string // 保管庫での版の識別（保管庫の側だけ）
	Known   bool   // 保管庫に版か消した印がある（保管庫の側だけ）
}

// Action は判定の結果です。
type Action string

// 判定の結果。
const (
	Nothing     Action = "nothing"
	Fetch       Action = "fetch"        // 保管庫の中身をこの PC に取り込む
	DeleteLocal Action = "delete-local" // 保管庫で消されたので、この PC でも消す
	Push        Action = "push"         // この PC の中身を保管庫へ送る
	PushDelete  Action = "push-delete"  // この PC で消したことを保管庫へ送る
	Align       Action = "align"        // 同じ中身なので、そろった版を進めるだけ
	StopIt      Action = "stop"         // ぶつかりとして止める
)

// DecideInput は判定の材料です。
type DecideInput struct {
	Base         *BaseVersion
	LocalChanged bool
	Local        Side
	Vault        Side
	LocalDeleted time.Time
	Now          time.Time
}

// Decide は、そろった版と比べて、変わったか・ぶつかったかを決めます（INV-0101・INV-0107）。
func Decide(in DecideInput) Action {
	l, v := in.Local, in.Vault
	vaultHas := v.Known && v.Exists
	if in.Base == nil {
		switch {
		case !l.Exists && !vaultHas && v.Known:
			return Align // 手元に無く、保管庫には消した印だけ：消した状態をそろった版にする（INV-0101）
		case !l.Exists && !vaultHas:
			return Nothing
		case !l.Exists && vaultHas:
			return Fetch
		case l.Exists && v.Known && !v.Exists:
			// 保管庫には消した印だけがある（ほかの PC で 30 日以内に消した）：勝手に戻さず、止めて選ばせる。
			return StopIt
		case l.Exists && !vaultHas:
			return Push
		case l.Hash == v.Hash:
			return Align
		default:
			return StopIt // そろった版が無いまま中身が違う
		}
	}
	localChanged := in.LocalChanged
	inVault := in.Base.VaultVersion != ""
	// この PC で消してから 30 日を過ぎて、まだ送っていない（INV-0107）。
	lateDelete := !l.Exists && !in.LocalDeleted.IsZero() && in.Now.Sub(in.LocalDeleted) > Retention
	vaultChanged := false
	if !v.Known {
		if inVault {
			// そろった版は保管庫にあったのに、今は版も消した印も無い。
			if !l.Exists {
				return Align // 両方で消した：黙ってそろえる
			}
			return StopIt // 30 日より長く使っていなかった PC に、ほかで消したファイルが残っていた
		}
	} else {
		vaultChanged = !inVault || v.Version != in.Base.VaultVersion
	}
	switch {
	case !localChanged && !vaultChanged:
		return Nothing
	case localChanged && !vaultChanged:
		if !l.Exists {
			if !vaultHas {
				return Align // 保管庫にも無い：消した状態でそろえる
			}
			if lateDelete {
				return StopIt // 消す前の版はもう残せないので止めて選ばせる
			}
			return PushDelete
		}
		return Push
	case !localChanged && vaultChanged:
		if !vaultHas {
			if !l.Exists {
				return Align
			}
			return DeleteLocal
		}
		if l.Exists && l.Hash == v.Hash {
			return Align
		}
		return Fetch
	default:
		// 両方が変わった：中身が同じならそろえる、違えば止める。
		if l.Exists == vaultHas && (!l.Exists || l.Hash == v.Hash) {
			return Align
		}
		return StopIt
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

// DeletedBackup は、消したファイルの、消す前の中身です。
type DeletedBackup struct {
	Item      ItemName
	DeletedAt time.Time
	Content   []byte
	State     BackupState
	Key       string // 保管庫での名前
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

// LatestRestorable は、戻せる消す前の版のうち、いちばん新しいものを返します。
func LatestRestorable(backups []DeletedBackup, now time.Time) (DeletedBackup, bool) {
	var best DeletedBackup
	found := false
	for _, b := range backups {
		if !b.Restorable(now) {
			continue
		}
		if !found || b.DeletedAt.After(best.DeletedAt) {
			best, found = b, true
		}
	}
	return best, found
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

// 版の置き場所の名前のうち、PC の中のパスでないもの（REL-0002 で運ぶ FileVersion.Place）。
const (
	PlaceVault  = "vault" // 保管庫（ほかの PC が送った版）
	PlaceBackup = "消す前の版" // 戻そうとした消す前の版
)

// AcceptsElsewhere は、ほかの PC で選ばれた結果（見ていた版の識別）に、この PC の版がすべて含まれるかを返します（INV-0116）。
func AcceptsElsewhere(seen, localIDs []string) bool {
	set := map[string]bool{}
	for _, id := range seen {
		set[id] = true
	}
	for _, id := range localIDs {
		if !set[id] {
			return false
		}
	}
	return true
}

// ResolvedElsewhere は、ほかの PC で解けた結果を受け入れて、止めを解きます（stopped → syncing）。
func (r *ReplicaFile) ResolvedElsewhere() (ConflictId, bool) {
	if r.State != Stopped || r.Conflict == nil {
		return "", false
	}
	id := r.Conflict.ID
	r.Conflict = nil
	r.State = Syncing
	return id, true
}

// Restop は、ほかの PC で選ばれた結果に含まれない版があるので、新しいぶつかりとして止め直します（INV-0116）。
// 取り下げた古い識別を返します。
func (r *ReplicaFile) Restop(c Conflict) ConflictId {
	old := ConflictId("")
	if r.Conflict != nil {
		old = r.Conflict.ID
	}
	r.State = Stopped
	r.Conflict = &c
	return old
}

// ErrAlreadyResolved は、選んだ結果を写す前に、ほかの PC で解けていたか、すべての版が同じ中身になっていたことを表します
// （REL-0002 の公開の口の返事）。
var ErrAlreadyResolved = errors.New("選ぶ前に、ほかの PC で解けていたか、すべての版が同じ中身になっていたので、選んだ結果は使いませんでした")

// ErrResolvedLocalWrite は、選んだ結果を受け付けて保管庫に書いたが、この PC の置き場所に書けなかったことを表します。
var ErrResolvedLocalWrite = errors.New("選んだ結果は受け付け、ほかの PC へ届けています。ただし、この PC の置き場所に書けませんでした")
