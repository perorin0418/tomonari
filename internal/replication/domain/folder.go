package domain

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// フォルダーの項目で写すものの種類（POL-0145・POL-0148）。
const (
	FolderMember Kind = "folder-member"
	ExcludeEntry Kind = "exclude-entry"
)

// MemberName は、中のファイルを見分ける名前（項目の名前とパス）です。項目の名前に / は使えないので、ファイルの項目とぶつかりません。
func MemberName(item ItemName, path string) ItemName { return item + "/" + ItemName(path) }

// SplitMember は、中のファイルの名前を、項目の名前とパスに分けます。中のファイルでなければ ok=false です。
func SplitMember(n ItemName) (item ItemName, path string, ok bool) {
	a, b, ok := strings.Cut(string(n), "/")
	return ItemName(a), b, ok
}

// SafeMemberPath は、中のファイルのパスとして使えるかです（POL-0160-MEMBER-PATH）。
func SafeMemberPath(p string) bool {
	if p == "" || strings.ContainsRune(p, 0) {
		return false
	}
	return !slices.ContainsFunc(strings.Split(p, "/"), func(s string) bool { return s == "" || s == "." || s == ".." })
}

// PlaceMode は、置き場所のフォルダーへ写せるかです（POL-0147）。
type PlaceMode string

// 置き場所のフォルダーの様子。
const (
	PlaceUsable     PlaceMode = ""
	PlaceDriveLost  PlaceMode = "drive-lost" // ドライブが外れている（POL-0151）
	PlaceStopped    PlaceMode = "stopped"    // 見分けられない置き場所のファイルがすべて無くなったので、書くのを止めている
	PlaceOverlapped PlaceMode = "overlapped" // ほかの置き場所と重なっている（INV-0010）
)

// Skip は、飛ばしたもの（POL-0150）の 1 件です。
type Skip struct {
	Path   string
	Reason string
}

// FolderPlace は、置き場所のフォルダー 1 つについて覚えることです（POL-0147）。
type FolderPlace struct {
	First     bool      `json:",omitempty"` // 最初の突き合わせが済んだ
	StartNow  bool      `json:",omitempty"` // 最初の分を待たずに始める
	Drive     string    `json:",omitempty"` // 最初に並べたときの、ファイルシステムの識別
	Unknown   bool      `json:",omitempty"` // 初めから識別を取れない（見分けられない置き場所）
	Looked    bool      `json:",omitempty"` // 一度は並べた（Drive・Unknown が決まっている）
	Mode      PlaceMode `json:",omitempty"`
	Error     string    `json:",omitempty"` // 並べられない理由
	Skipped   []Skip    `json:",omitempty"`
	WaitingOn string    `json:",omitempty"` // 最初の分を送っている PC の名前（待っている間だけ）
	Had       int       `json:",omitempty"` // 前に並べたときにあった、中のファイルの数
}

// CheckDrive は、今の識別と比べて、写せるかを決め直します（POL-0151-DRIVE-LOST）。
func (p *FolderPlace) CheckDrive(id string, known bool) {
	if !p.Looked {
		p.Looked, p.Drive, p.Unknown = true, id, !known
	}
	lost := p.Unknown && known || !p.Unknown && (!known || id != p.Drive)
	switch {
	case lost:
		p.Mode = PlaceDriveLost
	case p.Mode != PlaceStopped:
		p.Mode = PlaceUsable
	}
}

// CheckVanished は、見分けられない置き場所で、あったファイルがすべて無くなったら書くのを止め、1 つでも戻れば再開します。
// explained は、無くなったことが、除外に当たったか、飛ばしたものになった結果と分かっているかです（POL-0151-DRIVE-LOST）。
func (p *FolderPlace) CheckVanished(found int, explained bool) {
	switch {
	case p.Mode == PlaceStopped && found > 0:
		p.Mode = PlaceUsable
	case p.Mode == PlaceUsable && p.Unknown && p.Had > 0 && found == 0 && !explained:
		p.Mode = PlaceStopped
	}
	if p.Mode == PlaceUsable {
		p.Had = found
	}
}

// FirstBatch は、この PC が送っている最初の分です（POL-0152-FIRST-BATCH-MARK）。
type FirstBatch struct {
	Places []string
	Rest   map[string]bool // まだ送り終えていない中のファイル
	Tag    string          // 置いた印の、保管庫での版
}

// FirstMark は、保管庫に置く最初の分の印です。
type FirstMark struct {
	Device   string `json:"n"`
	DeviceID string `json:"id"`
	Done     bool   `json:"d,omitempty"`
}

// FolderChoice は、フォルダーの項目の選び待ちです。
type FolderChoice struct {
	Since           time.Time
	Differs         map[string]PendingReason `json:",omitempty"` // 違うファイル（共有では消してあるものを含む）
	Missing         map[string]bool          `json:",omitempty"` // 無くなっていたファイル
	Shown, Noticed  bool
	Token           string `json:",omitempty"`
	DiffersLocation string `json:",omitempty"` // 先に答えた「違うファイル」の選び方
	DiffersShared   bool   `json:",omitempty"`
	MissingAnswer   string `json:",omitempty"` // 先に答えた「無くなっていたファイル」の選び方（restore か delete）
}

// Answered は、両方とも選び終えたかです。
func (c *FolderChoice) Answered() bool {
	return (len(c.Differs) == 0 || c.DiffersShared || c.DiffersLocation != "") && (len(c.Missing) == 0 || c.MissingAnswer != "")
}

// FolderReplica は、フォルダーの項目 1 つの、この PC での写しです（POL-0146-FOLDER-REPLICA）。
type FolderReplica struct {
	Item     ItemName
	State    ReplicaState
	Members  map[string]*ReplicaFile           `json:",omitempty"`
	Places   map[string]*FolderPlace           `json:",omitempty"`
	Unread   string                            `json:",omitempty"` // 除外を読み終えていない理由（読み終えていれば空）
	EverRead bool                              `json:",omitempty"` // 除外を一度は読み終えた
	Choice   *FolderChoice                     `json:",omitempty"`
	Batch    *FirstBatch                       `json:",omitempty"`
	Withdraw string                            `json:",omitempty"` // 取り下げると決めた「送っている」の印の、保管庫での版。済むまで覚えておく（INV-0149）
	Done     bool                              `json:",omitempty"` // 最初の分が送り終わっている
	Removed  bool                              `json:",omitempty"`
	Purged   bool                              `json:",omitempty"` // 外した項目の保管庫の中身を消し終えた
	Sealed   map[string]string                 `json:",omitempty"` // 復号できず、直せない除外の記載（保管庫での名前 → 版の識別）
	Noticed  map[string]bool                   `json:",omitempty"` // Sealed のうち、通知を頼んだもの
	Lost     map[OverwriteKind]map[string]bool `json:",omitempty"` // まだ知らせていない、手元の変更が負けた中のファイルのパス
	Restore  *RestoreRun                       `json:",omitempty"`
	Left     int                               `json:",omitempty"` // 届け残りの数
	Out      int                               `json:",omitempty"` // そのうち、この PC から送るもの
	Damaged  string                            `json:"-"`          // この PC の中の覚えを読めない理由（写さずに残しておく）
}

// RestoreRun は、まとめて戻している途中の覚えです（REQ-0016-06）。
type RestoreRun struct {
	Pick string   // 選んだ版
	Rest []string // まだ戻していない版の、保管庫での名前
	At   time.Time
}

// Member は、中のファイルの写しを返します。無ければ作ります。
func (f *FolderReplica) Member(path string) *ReplicaFile {
	if f.Members == nil {
		f.Members = map[string]*ReplicaFile{}
	}
	m := f.Members[path]
	if m == nil {
		m = &ReplicaFile{Name: MemberName(f.Item, path), Kind: FolderMember, State: Syncing}
		f.Members[path] = m
	}
	return m
}

// Place は、置き場所のフォルダーについて覚えていることを返します。無ければ作ります。
func (f *FolderReplica) Place(root string) *FolderPlace {
	if f.Places == nil {
		f.Places = map[string]*FolderPlace{}
	}
	p := f.Places[root]
	if p == nil {
		p = &FolderPlace{}
		f.Places[root] = p
	}
	return p
}

// Rejoin は、加え直すときに、最初の突き合わせからやり直させます。やめるまで写していたファイルは、無くなっていたら
// 選ばせるために覚えます（INV-0127 の (3)）。ドライブの識別は残します（POL-0151-DRIVE-LOST）。
func (f *FolderReplica) Rejoin() {
	for path, m := range f.Members {
		was := map[string]*Version{}
		for root, p := range m.Places {
			switch {
			case p.Base != nil && p.Base.Exists:
				was[root] = p.Base
			case m.Unsent != nil && !m.Unsent.Exists && m.Unsent.Before != "":
				was[root] = &Version{Exists: true, Hash: m.Unsent.Before} // 届けられなかった、消したこと
			case p.Was != nil:
				was[root] = p.Was
			}
		}
		if len(was) == 0 {
			delete(f.Members, path)
			continue
		}
		*m = ReplicaFile{Name: m.Name, Kind: m.Kind, State: Syncing}
		for root, v := range was {
			m.Place(root).Was = v
		}
	}
	for _, p := range f.Places {
		p.First, p.StartNow, p.WaitingOn = false, false, ""
	}
	f.Withdraw, f.Lost = "", nil
	f.Choice, f.Batch, f.Restore, f.Done, f.EverRead, f.Left, f.Out, f.Sealed, f.Noticed = nil, nil, nil, false, false, 0, 0, nil, nil
}

// Seal は、復号できず、直せない除外の記載を覚えます。
func (f *FolderReplica) Seal(key, tag string) {
	if f.Sealed == nil {
		f.Sealed = map[string]string{}
	}
	f.Sealed[key] = tag
}

// Lose は、負けた手元の変更を、後でまとめて知らせるために数えます。動かし直しても忘れません（POL-0110）。
func (f *FolderReplica) Lose(kind OverwriteKind, path string) {
	if f.Lost == nil {
		f.Lost = map[OverwriteKind]map[string]bool{}
	}
	if f.Lost[kind] == nil {
		f.Lost[kind] = map[string]bool{} // 同じファイルが 2 度負けても、1 つと数える
	}
	f.Lost[kind][path] = true
}

// Settle は、置き場所の数・記載の状態・除外を読めるかから、状態を決め直します。
func (f *FolderReplica) Settle(places int, unreadable bool) {
	switch {
	case f.Removed || places == 0:
		f.State = Untracked
	case unreadable:
		f.State = Suspended // 読めないと分かった後に置き場所を指定したときも、止めて理由を出す（INV-0148）
	case f.Choice != nil:
		f.State = AwaitingChoice
	default:
		f.State = Syncing
	}
}

// Leave は、一覧から外れた・種類が変わったので写すのをやめます。そろった版は残します（INV-0115）。
func (f *FolderReplica) Leave(self bool) {
	for _, m := range f.Members {
		m.RemoveItem(self)
		m.Meta = nil
	}
	f.Removed, f.State, f.Purged = true, Untracked, false
	f.Withdraw, f.Lost = "", nil // 送り待ちも捨てるので、負けた版は戻せない：後で知らせない
	f.Choice, f.Batch, f.Restore, f.Done, f.Left, f.Out, f.Sealed, f.Noticed = nil, nil, nil, false, 0, 0, nil, nil
	for _, p := range f.Places {
		p.WaitingOn = ""
	}
}

// Synced は、この PC で写したことのある項目かです。
func (f *FolderReplica) Synced() bool {
	for _, p := range f.Places {
		if p.First {
			return true
		}
	}
	return false
}

// Back は、一覧に戻ったことを覚えます。
func (f *FolderReplica) Back(now time.Time) {
	if !f.Removed {
		return
	}
	f.Removed, f.Purged = false, false
	for _, m := range f.Members {
		m.Relist(now)
	}
}

// ErrBusy は、ほかのソフトが使っていて読めないことを表します。飛ばしたものにせず、後回しにします（POL-0147）。
var ErrBusy = errors.New("ほかのソフトが使っています")

// ErrInTheWay は、書く先に、消せないもの（リンク・中身の残るフォルダー・大文字と小文字だけが違う名前）があることを表します。
var ErrInTheWay = errors.New("書く先に別のものがあります")

// EntryType は、フォルダーを並べたときの、もの 1 つの種類です。
type EntryType int

// 並べたものの種類。
const (
	TreeFile EntryType = iota
	TreeDir
	TreeLink   // シンボリックリンク（Windows のジャンクションを含む）
	TreeOther  // 普通のファイルでもフォルダーでもないもの
	TreeDenied // 読めないファイルかフォルダー
	TreeMount  // 別のファイルシステムのフォルダー
)

// TreeEntry は、並べたもの 1 つです。
type TreeEntry struct {
	Path    string // 置き場所のフォルダーからのパス（区切りは /）
	Type    EntryType
	Size    int64
	ModTime time.Time
	Changed time.Time // 状態の変わった時刻（取れなければゼロ）
	Exec    bool
}

// Tree は、置き場所のフォルダーを並べた結果です。
type Tree struct {
	Exists   bool
	Entries  []TreeEntry
	CaseFold bool // 大文字と小文字を区別しない
	ExecBits bool // 実行権を付け外しできる
}

// FolderFS は、置き場所のフォルダーの中を扱います。中のパスは、いつも置き場所のフォルダーからの相対で渡し、
// 途中の段がリンクなら、読みも書きもしません（POL-0160）。
type FolderFS interface {
	// Walk は、リンクを辿らずに並べます。skip が真のフォルダーは、それ自体は並べますが、中には入りません。root を読めなければ誤りです。
	Walk(root string, skip func(path string) bool) (Tree, error)
	ReadIn(root, path string) ([]byte, error)
	// StatIn は、今の様子です。Path には、実際の綴りが入ります。無ければ ok=false です。
	StatIn(root, path string) (entry TreeEntry, ok bool, err error)
	// WriteIn は、中身を置きます。exec が nil なら、今の実行権（新しいファイルは無し）のままにします。
	WriteIn(root, path string, content []byte, mod time.Time, exec *bool) error
	RemoveIn(root, path string) error // 同じ綴りのファイルが無ければ何もしない
	SetExec(root, path string, on bool) error
	RemoveEmptyDir(root, path string) error // 空でなければ何もしない
	// Drive は、置き場所のあるファイルシステムの識別です。取れなければ known=false です（POL-0151）。
	Drive(root string) (id string, known bool)
	ValidName(path string) bool // この PC の OS で使える名前か
}
