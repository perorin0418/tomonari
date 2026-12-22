// Package application は、写し（replication）のアプリケーション層です。
// 手元の見回り・保管庫との突き合わせ・送り待ちの列・ぶつかりの止めと解き・戻す・鍵・PC の参加を受け持ちます。
package application

import (
	"encoding/json"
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

// BackupToSend は、送り待ちの消す前の版です。
type BackupToSend struct {
	DeletedAt time.Time
	Content   []byte
	// Tentative は、ぶつかりで「消す」を選び、消した印が保管庫に届いたかをまだ確かめていない版です（INV-0105）。
	Tentative bool   `json:",omitempty"`
	Over      string `json:",omitempty"` // 消した印を書く前の、保管庫の版
	Alone     bool   `json:",omitempty"` // この版を覚えるために、送り待ちに加えた
}

// QueueEntry は、送り待ちの列の 1 件です。ファイルごとに最後の版にまとめます（POL-0102）。
type QueueEntry struct {
	Kind    domain.Kind
	Name    domain.ItemName
	Backups []BackupToSend
}

// State は、この PC の中に覚えておく写しの状態です。常駐が止まっても失いません（INV-0101）。
type State struct {
	Replicas      map[string]*domain.ReplicaFile
	Observed      map[string]Observation
	Queue         map[string]*QueueEntry
	Membership    domain.DeviceMembership
	PendingLeave  bool // 参加をやめたことを、まだ保管庫に書いていない
	LastFull      time.Time
	LastExpiry    time.Time
	Purged        map[string]bool    // 外した項目の保管庫の中身を消した
	Gate          domain.SyncGate    // 入れ替え待ちの停止（コマンドが断るために PC の中に覚える）
	Mark          domain.VersionMark // 最後に読んだ・自分が書いた求める版の印（POL-0140）
	MarkUnsettled bool               // 読んだ印を、印のイベントの受け手がまだ比べ終えていない（この間のコマンドは断る。REQ-0007-16）
}

// NewState は空の状態を作ります。
func NewState() *State {
	s := &State{}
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
}

// Clone は、状態の深い写しを作ります（保存のため）。
func (s *State) Clone() *State {
	b, _ := json.Marshal(s)
	out := &State{}
	_ = json.Unmarshal(b, out)
	out.fill()
	return out
}

// StateStore は、State を PC の中に読み書きします。
type StateStore interface {
	Load() (*State, error) // 無ければ NewState()
	Save(*State) error
}

// MemoryStateStore は、試験のための State の置き場所です。
type MemoryStateStore struct{ saved *State }

// Load は覚えた状態を返します。
func (m *MemoryStateStore) Load() (*State, error) {
	if m.saved == nil {
		return NewState(), nil
	}
	return m.saved.Clone(), nil
}

// Save は状態を覚えます。
func (m *MemoryStateStore) Save(s *State) error {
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
	Seen      []string        `json:"s,omitempty"` // 選んだ結果のとき、利用者が見ていた版の識別（INV-0116）
}

// backupRecord は、保管庫に置く消す前の版（暗号化する前）です。
type backupRecord struct {
	Kind      domain.Kind     `json:"k"`
	Name      domain.ItemName `json:"n"`
	DeletedAt time.Time       `json:"d"`
	Content   []byte          `json:"c"`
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
