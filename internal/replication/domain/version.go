package domain

import "time"

// FileVersion は、設定ファイルか項目の記載の、ある時点の中身 1 つ、または「無い」（消した印）です。
type FileVersion struct {
	Exists bool   `json:"e"`
	Hash   string `json:"h,omitempty"` // 中身の指紋（SHA-256）。無いときは空
	// At は比べる時刻です（INV-0125）。ゼロは「分からない」で、どの変わった版よりも古いとみなします。
	At    time.Time `json:"t,omitzero"`
	Maker string    `json:"m,omitempty"` // この版を作った PC の名前
	// Resent は、利用者の変更ではなく、覚えていた中身をそのまま送っただけの版です（負けても知らせない。INV-0132）。
	Resent bool `json:"r,omitempty"`
	// Before は、消したときの、消す前の中身の指紋です。
	Before string `json:"b,omitempty"`
}

// Version は、FileVersion の短い名前です。
type Version = FileVersion

// BaseVersion は、そろった版です。変わったかを、これと比べて決めます（INV-0115）。
type BaseVersion = FileVersion

// Same は、中身が同じか（どちらも「無い」を含む）を返します。
func (v Version) Same(o Version) bool {
	return v.Exists == o.Exists && (!v.Exists || v.Hash == o.Hash)
}

// CompareTime は、ある時刻から時計のずれを引き、秒に切り捨てた比べる時刻です。
// noticed（気づいた時刻。ずれを引いたもの）より未来なら、気づいた時刻とみなします（INV-0125）。
func CompareTime(raw time.Time, skew time.Duration, noticed time.Time) time.Time {
	t := raw.Add(-skew)
	if t.After(noticed) {
		t = noticed
	}
	return t.Truncate(time.Second).UTC()
}

// OperationTime は、版を戻した・選んだときの比べる時刻です。今の版より前になるなら、今の版の 1 秒後です（INV-0125）。
func OperationTime(now, current time.Time) time.Time {
	t := now.Truncate(time.Second).UTC()
	if !t.After(current) {
		return current.Add(time.Second)
	}
	return t
}

// DeletionTime は、消したときの比べる時刻です。最後にあると確かめた時刻ですが、そろった版より前にはしません（INV-0125）。
func DeletionTime(lastSeen, base, noticed time.Time) time.Time {
	t := CompareTime(lastSeen, 0, noticed)
	if t.Before(base) {
		return base
	}
	return t
}

// Place は、1 つの置き場所について覚えることです（INV-0115）。
type Place struct {
	Base  *BaseVersion `json:",omitempty"` // そろった版。無ければ、一度もそろっていない
	Vault *Version     `json:",omitempty"` // 保管庫と最後にそろったときの版
	// Stale は、そろった版を書く前の中身です。書けたら消します。今の中身がこれと同じ間は、変わったとは数えず書き直します。
	Stale *Version `json:",omitempty"`
	// Missing は、加え直す前に写していたのに、ファイルが無くなっていることです（INV-0127 の (3)）。
	Missing bool `json:",omitempty"`
	// Ask は、選び待ちのまま項目が外れたか、外れている間に足した置き場所です。版が届く前でも選ばせます（INV-0127）。
	Ask bool `json:",omitempty"`
	// Compared は、保管庫と一度は比べ終えたことです。
	Compared bool `json:",omitempty"`
	// ここから下は、中のファイルの置き場所だけが使います。
	Paused bool      `json:",omitempty"` // 除外に当たったか飛ばしたので、同期していなかった（POL-0149）
	Late   bool      `json:",omitempty"` // 最初の突き合わせで後回しにして、まだ比べていない（POL-0147）
	Absent *Version  `json:",omitempty"` // 見分けられない置き場所で、この版のまま無い（POL-0151）
	Was    *Version  `json:",omitempty"` // 加え直す前にそろっていた版（INV-0127 の (3)）
	Gone   time.Time `json:",omitzero"`  // 初めて見つからなかったときの、その前に並べ終えた時刻（INV-0126）
	Exec   *bool     `json:",omitempty"` // 最後に確かめた実行権（付け外しできる置き場所だけ）
}

// PendingReason は、選び待ちの理由です。
type PendingReason string

// 選び待ちの理由（INV-0127）。
const (
	PendingDiffers    PendingReason = "differs"     // (1) 共有の中身（消した印を含む）と違うファイルがある
	PendingExpired    PendingReason = "expired"     // (2) 全 PC で消してから 30 日を過ぎた
	PendingMissing    PendingReason = "missing"     // (3) 加え直す前に写していたファイルが無い
	PendingNotArrived PendingReason = "not-arrived" // 足し直した項目の共有の中身がまだ届いていない
)

// PendingChoice は、置き場所の選び待ちです。常駐の再起動や記載の形の誤りをまたいで残ります。
type PendingChoice struct {
	Reason  PendingReason
	Since   time.Time
	Shown   bool   // 画面か端末で一覧を見せた
	Token   string `json:",omitempty"` // 最後に見せた版の識別（共有の中身を見せられなかったときは空）
	Noticed bool   // 通知を頼んだ
}

// LocalSide は、判定に使う、1 つの置き場所の今の様子です。
type LocalSide struct {
	Loc   string
	Place *Place
	Now   Version // 今の中身（At は使わない）
}

// VaultSide は、判定に使う、保管庫の今の様子です。
type VaultSide struct {
	Version
	Known  bool // 中身の版か消した印がある
	Shared bool // 配ったことのある印がある（INV-0129。Known なら見ない）
	Based  bool // この PC がもとにした版のまま
}

// PendingReasonOf は、時刻で比べずに利用者に選ばせるかを決めます（INV-0127）。空なら、選ばせません。
// migrated は、前の tomonari の版から移して、まだ比べ終えていない項目です。
func PendingReasonOf(locals []LocalSide, v VaultSide, migrated bool, now PendingReason) PendingReason {
	for _, l := range locals {
		p := l.Place
		switch {
		case !l.Now.Exists:
			if p.Missing && v.Known && v.Exists {
				return PendingMissing
			}
		case v.Known:
			if p.Vault == nil && !l.Now.Same(v.Version) {
				return PendingDiffers
			}
		case p.Ask && p.Vault == nil:
			return PendingNotArrived
		case now == PendingExpired, v.Shared && (p.Vault == nil || p.Vault.Exists), migrated && p.Vault != nil && p.Vault.Exists:
			return PendingExpired
		}
	}
	return ""
}

// Candidate は、いちばん新しい版を選ぶときの、この PC の側の版です。
type Candidate struct {
	Version
	Loc    string   // 置き場所（送り待ちの版なら空）
	Since  *Version // もとにしたそろった版
	Change bool     // 利用者の変更（false なら、変わっていない、覚えていた中身）
	Unseen bool     // 届いた中身を書けていない置き場所の変更：保管庫の版を見ていない
}

func (c Candidate) old() bool { return c.Change && c.Since != nil && c.At.Before(c.Since.At) }

// Conflict は、変わった版どうし（ぶつかり）から、いちばん新しい版を選んだ結果です。止めずに、選ばれなかった版は残します。
type Conflict struct {
	Found     bool // 版が 1 つでもある
	Winner    Version
	Loc       string      // 勝った版のある置き場所（送り待ち・そろった版・保管庫なら空）
	Local     bool        // この PC の側の版（送り待ちを含む）が勝った
	Put       bool        // 保管庫へ送る
	Unseen    bool        // 勝った版が、保管庫の版を見ていない変更
	Lost      []Candidate // 選ばれなかった、この PC の変更
	VaultLost bool        // もとにしていない保管庫の版が、時刻で負けた
}

// Decide は、変わった版のうち、比べる時刻がいちばん新しいものを選びます（INV-0101）。
// floor は、変わった版が 1 つも使えないときの、この PC のそろった版です。
func Decide(cands []Candidate, floor *Version, v VaultSide) Conflict {
	var best *Candidate
	for i := range cands {
		if c := &cands[i]; !c.old() && (best == nil || c.newerThan(*best)) {
			best = c
		}
	}
	v.Based = v.Based && (best == nil || !best.Unseen)
	var d Conflict
	switch {
	case v.Known && (best == nil || best.Same(v.Version)):
		d = Conflict{Found: true, Winner: v.Version}
	case v.Known && !v.Based && !laterThanVault(*best, v):
		d = Conflict{Found: true, Winner: v.Version}
	case v.Known:
		d = Conflict{Found: true, Winner: best.Version, Loc: best.Loc, Local: true, Put: true, VaultLost: !v.Based, Unseen: best.Unseen}
	case best != nil:
		// 保管庫に何も無い：全 PC で消した後（配ったことのある印だけが残る）なら、消したことは送らない（INV-0107）。
		d = Conflict{Found: true, Winner: best.Version, Loc: best.Loc, Local: true, Put: best.Exists || !v.Shared, Unseen: best.Unseen}
	case floor != nil:
		d = Conflict{Found: true, Winner: *floor}
	default:
		return d
	}
	seen := map[string]bool{}
	for _, c := range cands {
		key := ""
		if c.Exists {
			key = c.Hash
		}
		if c.Change && !c.Same(d.Winner) && !seen[key] {
			seen[key] = true
			d.Lost = append(d.Lost, c)
		}
	}
	return d
}

func (c Candidate) newerThan(o Candidate) bool {
	if !c.At.Equal(o.At) {
		return c.At.After(o.At)
	}
	if c.Change != o.Change {
		return c.Change // 同じ秒なら、変わった方を新しいとみなす
	}
	return c.Loc > o.Loc
}

// laterThanVault は、保管庫の版より新しいかを返します。同じ秒なら PC の名前の並びで後の方です。
// 同じ PC が作った版なら、後に気づいたこの PC の版を使います。
func laterThanVault(c Candidate, v VaultSide) bool {
	if !c.At.Equal(v.At) {
		return c.At.After(v.At)
	}
	return c.Maker >= v.Maker
}
