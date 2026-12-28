package domain

import (
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
)

// Location は、ある PC の中での設定ファイルの絶対パスです（INV-0005-LOCATION-ABSOLUTE）。
type Location string

// ErrRelativeLocation は、置き場所が絶対パスでないことを表します。
var ErrRelativeLocation = errors.New("置き場所は絶対パスで指定してください（例：/home/u/.claude/CLAUDE.md、C:\\Users\\u\\.claude\\CLAUDE.md）")

// Platform は、置き場所を書く PC の OS です（絶対パスの形と、大文字と小文字の扱いが違う）。
type Platform string

// PC の OS。
const (
	Linux   Platform = "linux"   // / で始まるパスだけ
	Windows Platform = "windows" // ドライブ付きのパスだけ
)

// NewLocation は、置き場所が絶対パスかを確かめます（Linux として）。
func NewLocation(p string) (Location, error) { return NewLocationOn(p, Linux) }

// NewLocationOn は、その PC の OS で絶対パスかを確かめます（INV-0005）。
func NewLocationOn(p string, on Platform) (Location, error) {
	if !IsAbsoluteOn(p, on) {
		return "", fmt.Errorf("%w：%q", ErrRelativeLocation, p)
	}
	return Location(p), nil
}

// IsAbsolute は、Linux の絶対パスかを返します。
func IsAbsolute(p string) bool { return IsAbsoluteOn(p, Linux) }

// IsAbsoluteOn は、その PC の OS で絶対パスかを返します。
func IsAbsoluteOn(p string, on Platform) bool {
	if on == Windows {
		return len(p) >= 3 && isLetter(p[0]) && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
	}
	return strings.HasPrefix(p, "/")
}

func isLetter(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

// Canonical は、同じ実ファイルかを比べるための正規の形にそろえます（Linux として）。
func (l Location) Canonical() string { return l.CanonicalOn(Linux) }

// CanonicalOn は、同じ実ファイルかを比べるための正規の形にそろえます（INV-0006）。
// Windows のパスは、区切りを / にそろえ、大文字と小文字を区別しないので小文字にします。
func (l Location) CanonicalOn(on Platform) string {
	if on == Windows {
		return strings.ToLower(path.Clean(strings.ReplaceAll(string(l), "\\", "/")))
	}
	return path.Clean(string(l))
}

// ErrSameFile は、同じ実ファイルがすでに指定されていることを表します。
var ErrSameFile = errors.New("同じファイルがすでに置き場所として指定されています")

// ErrNested は、フォルダーの置き場所が、ほかの場所と含む・含まれる関係になることを表します（INV-0010-LOCATIONS-NOT-NESTED）。
var ErrNested = errors.New("置き場所が重なっています")

// placed は、指定した置き場所と、指定したときの項目の種類です（INV-0011-LOCATION-KIND）。
type placed struct {
	loc  Location
	kind ItemKind
}

// DeviceLocations は、この PC で、どの項目をどの置き場所に置くかの組です。ほかの PC へは写しません。
type DeviceLocations struct {
	byItem map[ItemName][]placed
}

// NewDeviceLocations は空の組を作ります。
func NewDeviceLocations() *DeviceLocations {
	return &DeviceLocations{byItem: map[ItemName][]placed{}}
}

// Space は、置き場所を比べるときの、この PC の様子です。
type Space struct {
	On Platform
	// Real は、実体のパス（シンボリックリンクを辿った先）に直します。ファイルに触れるので、インフラストラクチャ層が渡します。
	Real func(Location) Location
	// Own は、tomonari 自身の設定・状態のフォルダーです。
	Own []Location
}

func (s Space) key(l Location) string {
	if s.Real != nil {
		l = s.Real(l)
	}
	return l.CanonicalOn(s.On)
}

// contains は、正規の形のパス a が b を含むか、同じかです。パスの段ごとに比べます（/a/b は /a/bc を含まない）。
func contains(a, b string) bool {
	return a == b || strings.HasPrefix(b, strings.TrimSuffix(a, "/")+"/")
}

func nested(a, b string) bool { return contains(a, b) || contains(b, a) }

// SetLocation は、項目に、種類 kind の置き場所を足します。同じ実ファイルが、どこかの項目（同じ項目を含む）にすでにあれば
// 受け付けません（INV-0006-LOCATION-ONE-ITEM）。フォルダーの置き場所は、ほかの置き場所や tomonari 自身のフォルダーと
// 重なれば受け付けません（INV-0010）。種類が合わなくなった同じ置き場所を指定し直したときは、種類だけを直します（INV-0011）。
func (d *DeviceLocations) SetLocation(name ItemName, loc Location, kind ItemKind, in Space) error {
	c := in.key(loc)
	if kind == FolderItem {
		for _, own := range in.Own {
			if nested(c, in.key(own)) {
				return fmt.Errorf("%w：tomonari 自身の設定のフォルダー（%s）と重なるので、同期できません", ErrNested, own)
			}
		}
	}
	redo := -1
	for _, other := range d.Names() {
		for i, p := range d.byItem[other] {
			k := in.key(p.loc)
			switch {
			case k == c && other == name && p.kind != kind:
				redo = i
			case k == c && other == name:
				return fmt.Errorf("%w：項目 %s にすでに指定してあります（%s）", ErrSameFile, name, p.loc)
			case k == c && kind == FileItem && p.kind == FileItem:
				return fmt.Errorf("%w：項目 %s と同じファイルです（%s）", ErrSameFile, other, p.loc)
			case (kind == FolderItem || p.kind == FolderItem) && nested(c, k):
				hint := ""
				if p.kind == FileItem {
					hint = fmt.Sprintf("。フォルダーごと同期するなら、先に tomonari item unset-location %s %s で、置き場所の指定だけを外してください（項目を外さなければ、30 日戻せる版は消えません）", other, p.loc)
				}
				return fmt.Errorf("%w：%s の項目 %s の置き場所 %s と、含む・含まれるか同じになります%s", ErrNested, p.kind, other, p.loc, hint)
			}
		}
	}
	if redo >= 0 {
		d.byItem[name][redo] = placed{loc: loc, kind: kind}
		return nil
	}
	d.byItem[name] = append(d.byItem[name], placed{loc: loc, kind: kind})
	return nil
}

// Restore は、保存しておいた組を読み戻します（指定したときに確かめ済みなので、比べ直さない。
// 比べ直すと、OS ごとの比べ方の違いで、読み戻せなくなることがある）。
func (d *DeviceLocations) Restore(name ItemName, loc Location, kind ItemKind) {
	d.byItem[name] = append(d.byItem[name], placed{loc: loc, kind: kind})
}

// UnsetLocation は、その PC の OS の決まりで比べて、項目から置き場所を外します。外した後に置き場所が残っているかを返します。
func (d *DeviceLocations) UnsetLocation(name ItemName, loc Location, on Platform) (remaining int, found bool) {
	c := loc.CanonicalOn(on)
	var out []placed
	for _, p := range d.byItem[name] {
		if p.loc.CanonicalOn(on) == c {
			found = true
			continue
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		delete(d.byItem, name)
	} else {
		d.byItem[name] = out
	}
	return len(out), found
}

// Of は、項目のこの PC での置き場所を返します。
func (d *DeviceLocations) Of(name ItemName) []Location {
	var out []Location
	for _, p := range d.byItem[name] {
		out = append(out, p.loc)
	}
	return out
}

// OfKind は、項目の置き場所のうち、種類 kind と指定したものを返します。
func (d *DeviceLocations) OfKind(name ItemName, kind ItemKind) []Location {
	var out []Location
	for _, p := range d.byItem[name] {
		if p.kind == kind {
			out = append(out, p.loc)
		}
	}
	return out
}

// KindOf は、項目の置き場所が覚えている種類です。フォルダーが 1 つでもあればフォルダー、置き場所が無ければ空です。
func (d *DeviceLocations) KindOf(name ItemName) ItemKind {
	switch {
	case len(d.OfKind(name, FolderItem)) > 0:
		return FolderItem
	case len(d.byItem[name]) > 0:
		return FileItem
	}
	return ""
}

// Overlap は、指定した後に、ほかの場所と重なったフォルダーの置き場所です。
type Overlap struct {
	Location Location
	With     string // 重なる相手（利用者に見せる文）
}

// Overlaps は、重なっているフォルダーの置き場所を、項目ごとに返します（INV-0010）。リンクの先が変わったときのために、SyncItem を作るたびに比べます。
func (d *DeviceLocations) Overlaps(in Space) map[ItemName][]Overlap {
	type spot struct {
		name ItemName
		placed
		key string
	}
	var spots []spot
	folders := false
	for _, n := range d.Names() {
		for _, p := range d.byItem[n] {
			folders = folders || p.kind == FolderItem
			spots = append(spots, spot{name: n, placed: p})
		}
	}
	if !folders {
		return nil
	}
	for i := range spots {
		spots[i].key = in.key(spots[i].loc)
	}
	out := map[ItemName][]Overlap{}
	for i, s := range spots {
		if s.kind != FolderItem {
			continue
		}
		with := ""
		for _, own := range in.Own {
			if nested(s.key, in.key(own)) {
				with = fmt.Sprintf("tomonari 自身の設定のフォルダー（%s）", own)
			}
		}
		for j, o := range spots {
			if i != j && with == "" && nested(s.key, o.key) {
				with = fmt.Sprintf("項目 %s の置き場所 %s", o.name, o.loc)
			}
		}
		if with != "" {
			out[s.name] = append(out[s.name], Overlap{Location: s.loc, With: with})
		}
	}
	return out
}

// Names は、置き場所のある項目の名前を並べて返します。
func (d *DeviceLocations) Names() []ItemName {
	var names []ItemName
	for n := range d.byItem {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool { return names[i] < names[j] })
	return names
}

// ItemMarks は、項目の除外と、写さない置き場所の印です。
type ItemMarks struct {
	Excludes           []ExcludePattern // 外していない指定。ファイルの項目ではいつも空
	ExcludesUnreadable bool             // 読めない除外の記載がある：除外なしとは扱わず、どれも写さない（POL-0006）
	UnreadableExcludes []string         // 読めない除外の記載のファイル名（写しは、これを保管庫へ送らない）
	KindMismatched     []Location       // 覚えている種類が、記載の種類と合わない置き場所（INV-0011）
	Overlapping        []Overlap        // ほかの場所と重なっている置き場所（INV-0010）
}

// SyncItem は、項目の記載（状態）と、この PC の置き場所を合わせた読み取り用の値です（POL-0001）。
// 写しへ渡します。写しは記載の中身を読みません。
type SyncItem struct {
	Name      ItemName
	State     EntryState
	Kind      ItemKind // 空は、記載が invalid で種類も読めないときだけ
	Locations []Location
	ItemMarks
	// EntryFile は、項目の記載のファイル名です（写しが、設定ファイルの変更を記載の比べる時刻に映し、外した記載を確かめるため。INV-0128）。
	EntryFile string
}

// SyncItemChanged は、項目の状態か置き場所が変わったことを表す公開のイベントです（版 2）。
type SyncItemChanged struct {
	ItemName  ItemName
	State     EntryState
	Kind      ItemKind
	Locations []Location
	ItemMarks
}

// BadEntryNotificationRequested は、記載の形の誤りを知らせる通知を頼むイベントです（INV-0007）。
type BadEntryNotificationRequested struct {
	FileName string
	Reason   string
}
