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
	List(prefix string) ([]string, error)
	// EnsureExpiryRules は、タグごとの期限切れの設定（タグの値 → 日数）を確かめ、無ければ足します。
	EnsureExpiryRules(rules map[string]int) error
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
	ObjectName(kind, name string) string // 鍵から作る名前。名前には戻せない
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
	Write(path string, content []byte) error // フォルダーが無ければ作る
	Remove(path string) error                // 無ければ何もしない
	List(dir string) ([]string, error)       // フォルダーの中のファイル名。無ければ空
}

// Clock は時計です（試験では差し替えます）。
type Clock interface{ Now() time.Time }

// Autostart は、常駐をすぐに起動し、ログイン時にも自動で起動する登録です（REQ-0006-05）。
type Autostart interface {
	Register() error
	Unregister() error
}

// Events は、写しが公開するイベントの受け口です（REL-0002 の公開のイベント）。
// ぶつかりの解決がこれを受けます。写しはぶつかりの解決に依存しません。
type Events interface {
	ConflictDetected(c Conflict)
	ConflictResolved(id ConflictId)
	ConflictWithdrawn(id ConflictId)
	ResolutionRejected(c Conflict)
}
