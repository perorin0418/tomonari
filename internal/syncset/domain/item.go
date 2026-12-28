// Package domain は、同期の一覧（syncset）のドメイン層です。
// 項目の名前・項目の記載・PC の置き場所の決まりを持ちます。
package domain

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ItemName は項目の名前です（INV-0001-ITEM-NAME-FORM）。
// 英数字・-・_・. だけの 1〜100 文字で、大文字と小文字を区別します。
type ItemName string

// MaxItemNameLength は項目の名前の最大の長さです。
const MaxItemNameLength = 100

// ErrBadName は、項目の名前が決まりに合わないことを表します。
var ErrBadName = errors.New("項目の名前は、英数字・-・_・. だけの 1〜100 文字で指定してください")

// NewItemName は、名前の決まりを確かめて ItemName を作ります。
func NewItemName(s string) (ItemName, error) {
	if len(s) == 0 || len(s) > MaxItemNameLength {
		return "", fmt.Errorf("%w（%d 文字）", ErrBadName, len([]rune(s)))
	}
	for _, r := range s {
		if !isNameRune(r) {
			return "", fmt.Errorf("%w（使えない文字 %q）", ErrBadName, r)
		}
	}
	return ItemName(s), nil
}

func isNameRune(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return true
	case r == '-' || r == '_' || r == '.':
		return true
	}
	return false
}

// String は名前をそのまま返します。
func (n ItemName) String() string { return string(n) }

// EntryState は項目の記載の状態です。
type EntryState string

// 項目の記載の状態。
const (
	Listed  EntryState = "listed"
	Removed EntryState = "removed"
	Invalid EntryState = "invalid"
)

// EntryFormatVersion は、記載の決まった書き方の版です（INV-0008-ENTRY-CANONICAL）。
const EntryFormatVersion = 1

// ItemEntry は項目の記載です。名前と外した印の有無だけを持ちます。
type ItemEntry struct {
	Name    ItemName
	Removed RemovedMark
}

// State は記載の状態（listed か removed）を返します。
func (e ItemEntry) State() EntryState {
	if e.Removed {
		return Removed
	}
	return Listed
}

// Encode は、記載を決まった書き方のバイト列にします（INV-0008）。
// 同じ名前で外した印の有無が同じなら、どの PC で書いても同じバイト列になります。
func (e ItemEntry) Encode() []byte {
	removed := "false"
	if e.Removed {
		removed = "true"
	}
	return []byte(fmt.Sprintf("tomonari-entry %d\nname %s\nremoved %s\n", EntryFormatVersion, e.Name, removed))
}

// decodeFields は、記載の「名前 値」の行を読みます。
func decodeFields(b []byte) (map[string]string, error) {
	fields := map[string]string{}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	for i, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, " ")
		if !ok {
			return nil, fmt.Errorf("記載の %d 行目を読めません", i+1)
		}
		fields[key] = strings.TrimSpace(value)
	}
	return fields, nil
}

// DecodeEntry は、記載のバイト列を読みます。canonical は、読んだバイト列が
// この PC が今書いている決まった書き方のとおりかを表します。
func DecodeEntry(b []byte) (entry ItemEntry, canonical bool, err error) {
	fields, err := decodeFields(b)
	if err != nil {
		return ItemEntry{}, false, err
	}
	version := fields["tomonari-entry"]
	if version == "" {
		return ItemEntry{}, false, errors.New("記載の書き方の版がありません")
	}
	if version != fmt.Sprint(EntryFormatVersion) {
		return ItemEntry{}, false, fmt.Errorf("読めない書き方の版 %s です", version)
	}
	name, err := NewItemName(fields["name"])
	if err != nil {
		return ItemEntry{}, false, fmt.Errorf("記載の中の名前: %w", err)
	}
	var removed bool
	switch fields["removed"] {
	case "true":
		removed = true
	case "false":
		removed = false
	default:
		return ItemEntry{}, false, errors.New("記載の外した印を読めません")
	}
	entry = ItemEntry{Name: name, Removed: RemovedMark(removed)}
	return entry, string(entry.Encode()) == string(b), nil
}

// windowsReserved は Windows の予約名です。
var windowsReserved = map[string]bool{"con": true, "prn": true, "aux": true, "nul": true}

func init() {
	for i := 1; i <= 9; i++ {
		windowsReserved[fmt.Sprintf("com%d", i)] = true
		windowsReserved[fmt.Sprintf("lpt%d", i)] = true
	}
}

// EncodeFileName は、項目の名前を記載のファイル名に置き換えます。
// Windows の大文字と小文字を区別しないファイルシステムでもぶつからないよう、大文字を「^ と小文字」に置き換えます。
// Windows の予約名と、_ で始まる名前には先頭に _ を付けます（_ で始まる名前に付けるのは、名前に戻せるようにするため）。
// 末尾が . の名前は、Windows が末尾の . を落とすので、末尾に ^ を足します（spec/detail/features.md）。
// 置き換えた名前に使う文字は、英小文字・数字・. _ - ^ だけです（一時ファイルの印 ~ とぶつからない）。
func EncodeFileName(n ItemName) string {
	var b strings.Builder
	for _, r := range string(n) {
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('^')
			b.WriteRune(r + ('a' - 'A'))
			continue
		}
		b.WriteRune(r)
	}
	s := b.String()
	base := strings.ToLower(strings.SplitN(s, ".", 2)[0])
	if windowsReserved[base] || strings.HasPrefix(s, "_") {
		s = "_" + s
	}
	if strings.HasSuffix(s, ".") {
		s += "^"
	}
	return s
}

// DecodeFileName は、記載のファイル名を項目の名前に戻します。戻せない名前は誤りです。
func DecodeFileName(file string) (ItemName, error) {
	s := file
	if strings.HasSuffix(s, ".^") {
		s = strings.TrimSuffix(s, "^")
	}
	if strings.HasPrefix(s, "_") {
		s = s[1:]
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '^':
			if i+1 >= len(s) || s[i+1] < 'a' || s[i+1] > 'z' {
				return "", fmt.Errorf("%w（戻せないファイル名 %q）", ErrBadName, file)
			}
			b.WriteByte(s[i+1] - ('a' - 'A'))
			i++
		case c >= 'A' && c <= 'Z':
			return "", fmt.Errorf("%w（置き換えていない大文字があるファイル名 %q）", ErrBadName, file)
		default:
			b.WriteByte(c)
		}
	}
	name, err := NewItemName(b.String())
	if err != nil {
		return "", err
	}
	if EncodeFileName(name) != file {
		return "", fmt.Errorf("%w（戻せないファイル名 %q）", ErrBadName, file)
	}
	return name, nil
}

// EntryRead は、項目の記載のファイルを読んだ結果です。
type EntryRead struct {
	Exists    bool
	Entry     ItemEntry
	Canonical bool  // この PC が今書いている決まった書き方のとおり
	Err       error // 読めない、または中の名前がファイル名と違う（invalid）
}

// ErrNameMismatch は、記載の中の名前がファイル名と違うことを表します（INV-0002）。
var ErrNameMismatch = errors.New("記載の中の名前がファイル名と違う")

// ReadEntry は、ファイル名から戻した名前 name の記載を読みます（INV-0002・INV-0003）。
func ReadEntry(name ItemName, data []byte, exists bool) EntryRead {
	if !exists {
		return EntryRead{}
	}
	e, canonical, err := DecodeEntry(data)
	if err != nil {
		return EntryRead{Exists: true, Err: err}
	}
	if e.Name != name {
		return EntryRead{Exists: true, Err: ErrNameMismatch}
	}
	return EntryRead{Exists: true, Entry: e, Canonical: canonical}
}

// State は、記載の状態です（無ければ空）。外したかどうかは、外した印でだけ決めます（INV-0003）。
func (r EntryRead) State() EntryState {
	switch {
	case !r.Exists:
		return ""
	case r.Err != nil:
		return Invalid
	}
	return r.Entry.State()
}

// AddEntry は、項目を足したときの次の記載を決めます（INV-0004）。
// 無い名前は listed で作り、removed は relist、invalid は repair で正しい中身に書き直します。
// すでに listed で決まった書き方なら、何も変えません（write=false）。
func AddEntry(name ItemName, cur EntryRead) (next ItemEntry, write bool) {
	next = ItemEntry{Name: name}
	if cur.State() == Listed && cur.Canonical {
		return next, false
	}
	return next, true
}

// ErrNotInList は、項目が一覧に無いことを表します。
var ErrNotInList = errors.New("項目は一覧にありません")

// RemoveEntry は、項目を外したときの次の記載を決めます（INV-0004）。記載は消さず、外した印を付けた正しい中身にします
// （invalid の記載も、外した印を付けた正しい中身に書き直す）。
func RemoveEntry(name ItemName, cur EntryRead) (ItemEntry, error) {
	if !cur.Exists {
		return ItemEntry{}, fmt.Errorf("%w：%s", ErrNotInList, name)
	}
	return ItemEntry{Name: name, Removed: true}, nil
}

// RemovedMark は、記載の中の外した印です。外したかどうかは、これだけで決めます（INV-0003）。
type RemovedMark bool

// ProblemKind は、記載の形の誤りの区分です（spec/detail/strategy.md の「項目の記載の形」）。
type ProblemKind string

// 記載の形の誤りの区分。
const (
	BadFileName  ProblemKind = "bad-file-name"
	Unreadable   ProblemKind = "unreadable"
	NameMismatch ProblemKind = "name-mismatch"
	NotRewritten ProblemKind = "not-rewritten" // 正しい記載だが、決まった書き方に書き直せない（INV-0008）
)

// Classify は、記載のファイル名と中身から、形の誤りの区分を決めます（INV-0001〜0003）。誤りが無ければ空です。
func Classify(file string, data []byte, readErr error) (ItemName, EntryRead, ProblemKind) {
	name, err := DecodeFileName(file)
	if err != nil {
		return "", EntryRead{}, BadFileName
	}
	if readErr != nil {
		return name, EntryRead{Exists: true, Err: readErr}, Unreadable
	}
	r := ReadEntry(name, data, true)
	switch {
	case errors.Is(r.Err, ErrNameMismatch):
		return name, r, NameMismatch
	case r.Err != nil:
		return name, r, Unreadable
	}
	return name, r, ""
}

// NotifyOnce は、記載の誤りごとに 1 回だけ通知を頼むかを決めます（INV-0007）。
// seen は前に通知した誤り（ファイル名 → 区分）、now は今の誤りです。通知するものと、次に覚えるものを返します。
// 直った記載の覚えは消えるので、また誤ればもう一度知らせます。
func NotifyOnce(seen, now map[string]ProblemKind) (notify []string, next map[string]ProblemKind) {
	next = map[string]ProblemKind{}
	for file, kind := range now {
		if seen[file] != kind {
			notify = append(notify, file)
		}
		next[file] = kind
	}
	sort.Strings(notify)
	return notify, next
}
