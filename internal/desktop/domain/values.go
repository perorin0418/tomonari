package domain

// Passphrase は、画面で入れた合言葉です。写しの口へ渡すだけで、残しません（INV-0302）。
// 誤ってログや誤りの文に出しても中身が見えないように、文字にすると伏せ字になります。
type Passphrase string

// String は伏せ字を返します。
func (Passphrase) String() string { return "（合言葉）" }

// GoString は伏せ字を返します。
func (Passphrase) GoString() string { return "（合言葉）" }

// MarshalText は、書き出そうとしても伏せ字にします。
func (Passphrase) MarshalText() ([]byte, error) { return []byte("（合言葉）"), nil }

// ItemName は、同期の一覧の項目の名前です。決まりは同期の一覧（syncset）が確かめます。
type ItemName string

// AppVersion は、画面に出す版です。desktop は版を比べません（INV-0308）。
type AppVersion string
