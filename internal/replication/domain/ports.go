package domain

import (
	"context"
	"errors"
	"time"
)

// VaultObject は保管庫に置かれた 1 つの中身です（中身は暗号化されたバイト列）。
type VaultObject struct {
	Key     string
	Version string
	Data    []byte
	Tags    map[string]string
	// ModTime は、保管庫がその中身を置いた時刻です（比べる時刻の無い、前の版の中身に使う。INV-0125）。
	ModTime time.Time
}

// PutOptions は、保管庫へ書くときの条件です（INV-0114）。
type PutOptions struct {
	IfMatch     string // この版のときだけ書く
	IfNoneMatch bool   // 無いときだけ書く
	Tags        map[string]string
}

// Vault は保管庫（AWS の S3）です。中身は暗号化されたものだけを受け取ります。
type Vault interface {
	Get(key string) (VaultObject, error) // 無ければ ErrNotFound
	Put(key string, data []byte, opt PutOptions) (version string, err error)
	Delete(key string) error
	// DeleteIf は、中身がこの版のときだけ消します。変わっていれば ErrPrecondition、もう無ければ nil です。
	DeleteIf(key, version string) error
	List(prefix string) ([]string, error)
	// ListVersions は、接頭辞で並べて、名前ごとの版の識別を返します。
	ListVersions(prefix string) (map[string]string, error)
	// EnsureExpiryRules は、タグごとの期限切れの設定（タグの値 → 日数）を確かめ、無ければ足します。
	EnsureExpiryRules(rules map[string]int) error
}

// SkewMeter は、返事を受けるたびに、この PC の時計が保管庫の時計よりどれだけ進んでいるかを計る保管庫です（POL-0109）。
type SkewMeter interface {
	ClockSkew() (skew time.Duration, measured bool)
}

// InterruptibleVault は、呼び出しを途中でやめられる保管庫です。
type InterruptibleVault interface {
	Vault
	// WithContext は、ctx が終わると呼び出しをやめる保管庫を返します。ctx の期限が来たときは ErrOffline で、
	// つながっているのに応答が無かったのなら ErrNoAnswer でもあります。
	WithContext(ctx context.Context) Vault
}

// ErrNoAnswer は、保管庫につながったのに、期限までに応答が無かったことを表します。
var ErrNoAnswer = errors.New("保管庫の応答がありません")

// Notices は、保管庫の変更の知らせ（SNS から PC ごとの SQS キューへ）です。
type Notices interface {
	EnsureTopicAndBucketNotification() error // 無ければ作る。ほかの知らせの設定は消さない
	CreateQueue(name string) (queueRef string, err error)
	DeleteQueue(queueRef string) error
	Subscribe(queueRef string) (subRef string, err error)
	Unsubscribe(subRef string) error
	Receive(queueRef string, wait time.Duration) (keys []string, err error) // キューが無ければ ErrQueueMissing
	QueueExists(queueRef string) (bool, error)
	// SameAccount は、使っている認証情報が、キューのある AWS アカウントのものかを返します。確かめられなければ誤りです（REQ-0006-15）。
	SameAccount(queueRef string) (bool, error)
}

// InterruptibleNotices は、呼び出しを途中でやめられる知らせです。
type InterruptibleNotices interface {
	Notices
	// WithContext は、ctx が終わると呼び出しをやめる知らせを返します。
	WithContext(ctx context.Context) Notices
}

// Cipher は、合言葉から作った鍵による暗号化と、保管庫での名前の作り方です。
type Cipher interface {
	Seal(plain []byte) ([]byte, error)
	Open(sealed []byte) ([]byte, error)
	ObjectName(kind, name string) VaultObjectName // 鍵から作る名前。名前には戻せない
}

// CipherFactory は、合言葉と塩から鍵を作ります。
type CipherFactory interface {
	NewSalt() ([]byte, error)
	Derive(passphrase string, salt []byte) (Cipher, []byte /* 鍵 */, error)
	FromKey(key []byte) (Cipher, error)
}

// KeyStore は、この PC の中の、利用者だけが読める鍵の置き場所です（REQ-0005-04）。
type KeyStore interface {
	Load() ([]byte, error) // 無ければ ErrNotFound
	Save(key []byte) error
}

// LocalFile は、置き場所のファイルの様子です。
type LocalFile struct {
	Exists  bool
	Size    int64
	ModTime time.Time
}

// LocalFS は、この PC の置き場所のファイルを読み書きします。
type LocalFS interface {
	Stat(path string) (LocalFile, error)
	Read(path string) ([]byte, error)
	// WriteAt は中身を書きます。フォルダーが無ければ作ります。mod がゼロでなければ、ファイルの更新時刻にします（INV-0125）。
	WriteAt(path string, content []byte, mod time.Time) error
	Remove(path string) error          // 無ければ何もしない
	List(dir string) ([]string, error) // フォルダーの中のファイル名。無ければ空
	// CreateNew は、同じ名前のファイルが無いときだけ中身を置きます（INV-0150）。フォルダーが無ければ作ります。
	// 別名で書いてから名前を付け、名前を付ける前に同じ名前のファイルができていたら書かずに ErrExists を返します。
	// 途中で失敗したら、自分が作った書きかけだけを消します（ファイルの識別が作ったときと同じときだけ）。
	CreateNew(path string, content []byte, mod time.Time) error
}

// ErrExists は、同じ名前のファイルがすでにあるので置かなかったことを表します（INV-0150）。
var ErrExists = errors.New("同じ名前のファイルがすでにあります")

// MountRecord は、置き場所を含むマウントの、マウント先のパスとファイルシステムの種類の組です（INV-0150 のマウントの覚え）。
type MountRecord struct {
	Point string
	Type  string
}

// MountTable は、置き場所を含むマウントを答えるファイルの層です（Linux）。
type MountTable interface {
	// MountOf は、設定ファイルのフォルダー（無ければ、いちばん近くにある上のフォルダー）を含むマウントを返します。
	// known が false なら、この PC ではマウントを見分けません（Windows など）。
	MountOf(path string) (m MountRecord, known bool, err error)
}

// Clock は時計です（試験では差し替えます）。
type Clock interface{ Now() time.Time }

// Autostart は、常駐をログイン時に自動で起動する登録です（REQ-0006-05・INV-0131）。
type Autostart interface {
	Register() error // 登録だけをする
	Start() error    // 登録した常駐を、すぐに起動する
	Unregister() error
}

// OverwriteKind は、上書きの通知の種類です。
type OverwriteKind string

// 上書きの通知の種類（POL-0110）。
const (
	NoticeOverwritten      OverwriteKind = "overwritten"       // 書き換えが上書きされた
	NoticeDeletionReverted OverwriteKind = "deletion-reverted" // 消したことが戻った
	NoticeRestoredOver     OverwriteKind = "restored-over"     // 版を戻したことで上書きされた
	NoticeSyncEnded        OverwriteKind = "sync-ended"        // 項目が外れて、書き換えが写らなくなった
	NoticeKindChanged      OverwriteKind = "kind-changed"      // 種類がほかの PC の指定にそろって、書き換えが写らなくなった
)

// OverwriteNoticeRequested は、選ばれなかった変更があった PC で、通知を頼むイベントです。
type OverwriteNoticeRequested struct {
	Item  ItemName
	Kind  OverwriteKind
	Files int // フォルダーの項目での、中のファイルの数（ファイルの項目では 0）
}

// FolderNoticeRequested は、フォルダーの項目を止めていて、利用者の操作が要ることを知らせるイベントです。
type FolderNoticeRequested struct {
	Item ItemName
	Text string
}

// PendingChoiceNoticeRequested は、選び待ちを画面でも端末でも見せていないので、通知を頼むイベントです。
type PendingChoiceNoticeRequested struct{ Item ItemName }

// Events は、写しが出すイベントの受け口です。
type Events interface {
	OverwriteNoticeRequested(OverwriteNoticeRequested)
	PendingChoiceNoticeRequested(PendingChoiceNoticeRequested)
	FolderNoticeRequested(FolderNoticeRequested)
}

// ErrAuth は、AWS の認証に失敗して保管庫を使えないことを表します。ErrOffline と一緒に包みます（POL-0106）。
var ErrAuth = errors.New("AWS の認証に失敗しました")

// SyncHealth は、同期の様子の印の組です（POL-0106）。印が 1 つも無ければ、ふつうに動いています。
type SyncHealth struct {
	Running       bool   // 常駐が見回っている
	Offline       bool   // 保管庫につながっていない
	Auth          bool   // つながっていない理由が AWS の認証の失敗
	OfflineText   string // つながっていない理由の文
	NoticesOnly   bool   // つながっていないのは、変更の知らせの受け取りだけ（保管庫は読み書きでき、同期は続いている）
	NotJoined     bool
	Removed       bool // ほかの PC から外された
	LeavePending  bool // やめたことをまだ保管庫に書けていない
	BadEntry      bool // 項目の記載の形の誤りがある
	PendingChoice bool // 置き場所の選び待ちがある
	Held          bool // 入れ替え待ちの停止をしている
	HeldReason    string
	// Folders は、フォルダーの項目で起きていること（マウントが外れている・最初の分を待っているなど）の文です。1 行に 1 つ。
	Folders string
	// Uncopyable は、同期できない置き場所が 1 分より長く続いていることです（POL-0161 の uncopyable-location）。
	Uncopyable bool
	// UncopyablePlaces は、置き場所ごとのメニュー用の短い文と表用の欄です。replication が作り、受け取る側はそのまま出します。
	UncopyablePlaces []UncopyablePlace `json:",omitempty"`
}

// UncopyablePlace は、同期できない置き場所 1 つの、利用者に見せる文です（POL-0161）。
type UncopyablePlace struct {
	Item   ItemName // 項目の名前
	Path   string   // 置き場所のパス
	Reason string   // 理由（読めない・マウントが外れている・書けない）
	Fix    string   // 直し方
	Menu   string   // メニュー用の短い文
}

// SyncHealthChanged は、同期の様子の印のどれかが変わったことを知らせる公開のイベントです（REL-0005）。
type SyncHealthChanged struct{ Health SyncHealth }
