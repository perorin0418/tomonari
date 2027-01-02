// Package application は、写し（replication）のアプリケーション層です。
// 手元の見回り・保管庫との突き合わせ・送り待ちの列・置き場所の選び待ち・戻す・鍵・PC の参加を受け持ちます。
package application

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// Observation は、置き場所を前に見たときの様子です（指紋を取り直すかを決めるため）。
type Observation struct {
	Exists  bool
	Size    int64
	ModTime time.Time
	Hash    string
}

// BackupToSend は、送り待ちの消す前の版か、上書きされた版です。
type BackupToSend struct {
	DeletedAt time.Time // 消した時刻か、上書きした時刻
	Content   []byte
	Kind      domain.BackupKind `json:",omitempty"`
	Maker     string            `json:",omitempty"`
	// ここから 3 つは、中のファイルだけが使います（POL-0157・POL-0159）。
	Exec     bool      `json:",omitempty"`
	By       string    `json:",omitempty"` // 消した PC の名前
	ErasedAt time.Time `json:",omitzero"`  // 消したことの比べる時刻
	// For は、この中身が失われることになる書き込みの識別です。書けたと確かめるまで送りません（INV-0132）。
	For string `json:",omitempty"`
	// Ref は、中身を別のファイルに覚えたときの、その名前です（中のファイルだけ）。
	Ref string `json:",omitempty"`
}

// NoteToSend は、送り待ちの負けた知らせです（INV-0132）。
type NoteToSend struct {
	To   string
	Kind domain.OverwriteKind
	At   time.Time
	For  string `json:",omitempty"`
}

// DeletingNote は、消す操作が途中であることの覚えです。
type DeletingNote struct {
	ID   string    // 消した印の書き込みの識別
	Base string    // 判定に使った保管庫の版の識別（これのままなら、消す操作はまだ置いていないかもしれない）
	At   time.Time // 覚えた時刻（PC の時計。DeleteLimit と DeleteCallLimit を過ぎたら、消す操作はもう置かない）
	Keep []string  `json:",omitempty"` // 消す口が消す前の版として残す中身の指紋
}

// QueueEntry は、送り待ちの列の 1 件です。今の版と消した印は domain.ReplicaFile が持ち、ここには残す中身と知らせを入れます。
type QueueEntry struct {
	Kind    domain.Kind
	Name    domain.ItemName
	Backups []BackupToSend
	Notes   []NoteToSend `json:",omitempty"`
}

// Link は、保管庫とのつながりの様子です。端末のコマンドと画面が、常駐の気づいた様子を見るために覚えます。
type Link struct {
	Offline bool
	Auth    bool   `json:",omitempty"`
	Text    string `json:",omitempty"`
	// NoticesOnly は、変更の知らせだけを受け取れないことです。印は「つながっていない」を使うが、保管庫は読み書きできます。
	NoticesOnly bool `json:",omitempty"`
}

// cut は、保管庫を読み書きできないかを返します。
func (l Link) cut() bool { return l.Offline && !l.NoticesOnly }

// stateFormat は、今の状態の形の番号です。1 より前は、ぶつかりで止めていた版（自動アップデートまで）の形です。
const stateFormat = 1

// State は、この PC の中に覚えておく写しの状態です。常駐が止まっても失いません（INV-0101）。
type State struct {
	Format   int
	Replicas map[string]*domain.ReplicaFile
	Observed map[string]Observation
	Queue    map[string]*QueueEntry
	// Seen は、除外の記載のファイルが、あると最後に確かめた時刻です（INV-0126）。ファイルの項目とフォルダーの中のファイルでは
	// 使いません（INV-0150・POL-0147。前の版が書いたファイルの項目とフォルダーの置き場所の分は、読み捨てる）。
	Seen          map[string]time.Time `json:",omitempty"`
	Skew          time.Duration        // この PC の時計の進み（POL-0109）
	Noted         map[string]time.Time `json:",omitempty"` // 通知を頼んだ、負けた知らせの識別
	Unreadable    map[string]string    `json:",omitempty"` // 読めなくて比べられていない項目と、その理由
	Broken        map[string]string    `json:",omitempty"` // 保管庫の中身を読めなくて比べられていない項目と、その理由
	Link          Link
	Membership    domain.DeviceMembership
	PendingLeave  bool // 参加をやめたことを、まだ保管庫に書いていない
	LastFull      time.Time
	LastExpiry    time.Time
	Purged        map[string]bool           // 外した項目の保管庫の中身を消した
	Gate          domain.SyncGate           // 入れ替え待ちの停止（コマンドが断るために PC の中に覚える）
	Mark          domain.VersionMark        // 最後に読んだ・自分が書いた求める版の印（POL-0140）
	MarkUnsettled bool                      // 読んだ印を、印のイベントの受け手がまだ比べ終えていない（この間のコマンドは断る。REQ-0007-16）
	Legacy        map[string]*legacyReplica `json:",omitempty"` // 前の版の状態のうち、まだ移していないもの
	// Folders は、フォルダーの写しです。項目ごとに別のファイルに覚えるので、この JSON には入れません。
	Folders map[domain.ItemName]*domain.FolderReplica `json:"-"`
	// FolderIDs は、項目ごとの別のファイルの、中身の指紋です（ほかのプロセスが書き換えたことに気づくため）。
	FolderIDs map[domain.ItemName]string `json:",omitempty"`
	touched   map[domain.ItemName]bool   // 前に書き出してから変わったかもしれない、フォルダーの写し
	// Mounts は、置き場所のパスごとのマウントの覚えです（INV-0150。ReplicaFile の外に持ち、加え直しても忘れない）。
	Mounts map[string]MountMemo `json:",omitempty"`
	// Restoring は、写し直しを始めて、まだ終えていない置き場所と、書く中身です（INV-0150）。
	Restoring map[string]RestoreNote `json:",omitempty"`
	// Deleting は、消す操作が途中の項目ごとの覚えです（INV-0151）。常駐は、この識別の消した印を当てはめるときに、消す口が残す中身
	// を二重に残さず、知らせもしない。消す操作の (6) か、当てはめ終えたとき、保管庫の版が覚えと違うものに替わったとき、項目が一覧
	// から外れたときに消す。
	Deleting map[string]DeletingNote `json:",omitempty"`
	// Uncopyable は、1 分より長く同期できない置き場所の行です。常駐が書き、状態を見るコマンドが読みます（POL-0161）。
	Uncopyable []domain.UncopyablePlace `json:",omitempty"`
}

// MountMemo は、置き場所 1 つのマウントの覚えと、それを指定している項目です（項目の指定を外したときに忘れるため）。
type MountMemo struct {
	domain.MountRecord
	Item domain.ItemName
}

// RestoreNote は、写し直しで書く中身の指紋と大きさです（書きかけを片付けるため）。
type RestoreNote struct {
	Hash string
	Size int64
}

// Touch は、フォルダーの写しを、次に書き出すものに加えます。
func (s *State) Touch(n domain.ItemName) { s.touchFolder(n) }

func (s *State) touchFolder(n domain.ItemName) {
	if s.touched == nil {
		s.touched = map[domain.ItemName]bool{}
	}
	s.touched[n] = true
}

// TakeTouched は、前に尋ねてから変わったかもしれない、フォルダーの写しの名前を返します。
func (s *State) TakeTouched() map[domain.ItemName]bool {
	t := s.touched
	s.touched = nil
	return t
}

// legacyReplica は、ぶつかりで止めていた前の版が覚えていた、写すファイルの様子です。
type legacyReplica struct {
	State domain.ReplicaState
	Base  *struct {
		VaultVersion string
		Hash         string
		Deleted      bool
		Content      []byte
	}
	LocalChanged  bool
	LocalDeleted  time.Time
	RejoinDeleted bool
	Confirmed     []string
	Rewrite       []string
}

// UnmarshalJSON は、前の版の形なら、写すファイルの様子を Legacy に取り分けて読みます。
func (s *State) UnmarshalJSON(b []byte) error {
	type plain State
	var head struct {
		Format   int
		Replicas json.RawMessage
	}
	if err := json.Unmarshal(b, &head); err != nil {
		return err
	}
	if head.Format >= stateFormat {
		return json.Unmarshal(b, (*plain)(s))
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	delete(raw, "Replicas")
	rest, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(rest, (*plain)(s)); err != nil {
		return err
	}
	if len(head.Replicas) > 0 {
		if err := json.Unmarshal(head.Replicas, &s.Legacy); err != nil {
			return err
		}
	}
	s.Format = stateFormat
	return nil
}

// NewState は空の状態を作ります。
func NewState() *State {
	s := &State{Format: stateFormat}
	s.fill()
	return s
}

func (s *State) fill() {
	if s.Replicas == nil {
		s.Replicas = map[string]*domain.ReplicaFile{}
	}
	if s.Observed == nil {
		s.Observed = map[string]Observation{}
	}
	if s.Queue == nil {
		s.Queue = map[string]*QueueEntry{}
	}
	if s.Purged == nil {
		s.Purged = map[string]bool{}
	}
	if s.Seen == nil {
		s.Seen = map[string]time.Time{}
	}
	for k := range s.Seen {
		if strings.HasPrefix(k, "folder|") {
			delete(s.Seen, k) // 前の版の、フォルダーの置き場所を並べ終えた時刻（POL-0147）
		}
	}
	if s.Noted == nil {
		s.Noted = map[string]time.Time{}
	}
	if s.Folders == nil {
		s.Folders = map[domain.ItemName]*domain.FolderReplica{}
	}
	if s.FolderIDs == nil {
		s.FolderIDs = map[domain.ItemName]string{}
	}
	if s.Unreadable == nil {
		s.Unreadable = map[string]string{}
	}
	for _, rf := range s.Replicas {
		if rf.Pending != nil && rf.Pending.Reason == legacyPendingMissing {
			// 前の版の「加え直す前に写していたファイルが無い」選び待ちは、もう選ばせない（INV-0127。写し直しへ）。
			rf.ClearPending()
		}
	}
}

// legacyPendingMissing は、前の版の、加え直す前に写していたファイルが無いことの選び待ちの理由です。
const legacyPendingMissing domain.PendingReason = "missing"

// Clone は、状態の深い写しを作ります（保存のため）。
func (s *State) Clone() *State {
	b, _ := json.Marshal(s)
	out := &State{}
	_ = json.Unmarshal(b, out)
	out.fill()
	for n, f := range s.Folders {
		fb, _ := json.Marshal(f)
		c := &domain.FolderReplica{}
		_ = json.Unmarshal(fb, c)
		c.Damaged = f.Damaged // JSON には入らないので、別に写す（落とすと、読めない覚えの項目を初めから比べてしまう）
		out.Folders[n] = c
	}
	return out
}

// StateStore は、State を PC の中に読み書きします。
type StateStore interface {
	Load() (*State, error) // 無ければ NewState()
	Save(*State) error
}

// MemoryStateStore は、試験のための State の置き場所です。
type MemoryStateStore struct {
	mu    sync.Mutex
	saved *State
}

// Load は覚えた状態を返します。
func (m *MemoryStateStore) Load() (*State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.saved == nil {
		return NewState(), nil
	}
	return m.saved.Clone(), nil
}

// Save は状態を覚えます。
func (m *MemoryStateStore) Save(s *State) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saved = s.Clone()
	return nil
}

func replicaKey(kind domain.Kind, name domain.ItemName) string {
	return string(kind) + "|" + string(name)
}

// envelope は、保管庫に置く設定ファイル・項目の記載の版（暗号化する前）です。
type envelope struct {
	Kind      domain.Kind     `json:"k"`
	Name      domain.ItemName `json:"n"`
	Exists    bool            `json:"e"`
	Content   []byte          `json:"c,omitempty"`
	DeletedAt time.Time       `json:"d,omitempty"`
	// ここから下は、版の付随情報です（INV-0125・INV-0132）。前の版の tomonari が置いた版にはありません。
	At     *time.Time `json:"t,omitempty"` // 比べる時刻（分からないまま送った版は 1970 年）
	Maker  string     `json:"m,omitempty"` // 作った PC の名前
	Resent bool       `json:"r,omitempty"` // 変更ではなく、覚えていた中身を送っただけ
	ID     string     `json:"i,omitempty"` // 書き込みの識別
	Prev   []string   `json:"p,omitempty"` // 置き換えてきた書き込みの識別（自分の書き込みが届いていたかを、後で確かめるため）
	// ここから下は、フォルダーの項目の中のファイルと除外の記載だけが使います（POL-0145・POL-0159）。
	Path   string    `json:"q,omitempty"` // 中のファイルのパスか、除外の記載のファイル名
	Exec   bool      `json:"x,omitempty"`
	ExecAt time.Time `json:"xt,omitzero"`
}

// backupRecord は、保管庫に置く消す前の版・上書きされた版（暗号化する前）です。
type backupRecord struct {
	Kind      domain.Kind       `json:"k"`
	Name      domain.ItemName   `json:"n"`
	DeletedAt time.Time         `json:"d"`
	Content   []byte            `json:"c"`
	Why       domain.BackupKind `json:"w,omitempty"` // 空なら消す前の版
	Maker     string            `json:"m,omitempty"`
	Path      string            `json:"q,omitempty"` // ここから下は、中のファイルだけ
	Exec      bool              `json:"x,omitempty"`
	By        string            `json:"by,omitempty"`
	ErasedAt  time.Time         `json:"et,omitzero"`
}

// noteRecord は、保管庫に置く負けた知らせ（暗号化する前）です（INV-0132）。
type noteRecord struct {
	Item domain.ItemName      `json:"n"`
	Kind domain.OverwriteKind `json:"k"`
	At   time.Time            `json:"t"`
	Path string               `json:"q,omitempty"` // 中のファイルのパス（前の版の tomonari は読み飛ばす）
}

// deviceRecord は、PC の一覧の 1 件（暗号化する前）です（INV-0120）。
type deviceRecord struct {
	DeviceID string    `json:"id"`
	Name     string    `json:"n"`
	QueueRef string    `json:"q"`
	SubRef   string    `json:"s"`
	LastFull time.Time `json:"t,omitempty"`
}

// queueRecord は、外された記録・やめた記録（暗号化する前）です。キューと購読を片付けるために使います。
type queueRecord struct {
	DeviceID string `json:"id"`
	Name     string `json:"n"`
	QueueRef string `json:"q"`
	SubRef   string `json:"s"`
}
