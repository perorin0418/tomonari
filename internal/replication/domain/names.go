package domain

import ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"

// SyncItem は、同期の一覧から受け取る項目です（REL-0001 の運ぶ値）。写しは記載の中身を読みません。
type SyncItem = ssdomain.SyncItem

// Location は、この PC の中での置き場所です（REL-0001 の運ぶ値）。保管庫には置きません（INV-0118）。
type Location = ssdomain.Location

// Device は、同期に加わる 1 台の PC です。同じ機械の WSL と Windows は同じ PC として扱います。
type Device struct {
	ID   string // 加わるたびに作る識別
	Name string // 利用者が付ける PC の名前
}

// Tombstone は消した印です。消した時刻を添えて保管庫に置きます（INV-0105）。
type Tombstone struct {
	Item      ItemName
	DeletedAt int64 // Unix 秒
}

// Passphrase は合言葉です。保管庫にもこの PC のファイルにも置きません（INV-0110）。
type Passphrase string

// VaultObjectName は、鍵から作る保管庫での名前です。名前には戻せません（INV-0109）。
type VaultObjectName string
