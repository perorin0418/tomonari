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
	WSL     Platform = "wsl"     // WSL 側のパスと Windows 側のパスのどちらも書ける
	Linux   Platform = "linux"   // / で始まるパスだけ
	Windows Platform = "windows" // ドライブ付きのパスだけ
)

// NewLocation は、置き場所が絶対パスかを確かめます（WSL として。どちらの形も書ける）。
func NewLocation(p string) (Location, error) { return NewLocationOn(p, WSL) }

// NewLocationOn は、その PC の OS で絶対パスかを確かめます（INV-0005）。
func NewLocationOn(p string, on Platform) (Location, error) {
	if !IsAbsoluteOn(p, on) {
		return "", fmt.Errorf("%w：%q", ErrRelativeLocation, p)
	}
	return Location(p), nil
}

// IsAbsolute は、WSL・Linux の絶対パスか、Windows のドライブ付きの絶対パスかを返します。
func IsAbsolute(p string) bool { return IsAbsoluteOn(p, WSL) }

// IsAbsoluteOn は、その PC の OS で絶対パスかを返します。
func IsAbsoluteOn(p string, on Platform) bool {
	unix := strings.HasPrefix(p, "/")
	drive := len(p) >= 3 && isLetter(p[0]) && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
	switch on {
	case Linux:
		return unix
	case Windows:
		return drive
	}
	return unix || drive
}

func isLetter(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

// Canonical は、同じ実ファイルかを比べるための正規の形にそろえます（WSL として）。
func (l Location) Canonical() string { return l.CanonicalOn(WSL) }

// CanonicalOn は、同じ実ファイルかを比べるための正規の形にそろえます（INV-0006）。
// Windows のパスは WSL の形（/mnt/<小文字のドライブ>/…）に直し、Windows 側のドライブの中は大文字と小文字を区別しないので
// 小文字にします（WSL と Windows のときだけ。Linux の /mnt の下は区別する）。
func (l Location) CanonicalOn(on Platform) string {
	p := string(l)
	if len(p) >= 3 && isLetter(p[0]) && p[1] == ':' {
		drive := strings.ToLower(p[:1])
		rest := strings.ReplaceAll(p[2:], "\\", "/")
		p = "/mnt/" + drive + rest
	}
	p = path.Clean(p)
	if on != Linux && strings.HasPrefix(p, "/mnt/") && len(p) >= 6 && isLetter(p[5]) && (len(p) == 6 || p[6] == '/') {
		p = strings.ToLower(p)
	}
	return p
}

// ErrSameFile は、同じ実ファイルがすでに指定されていることを表します。
var ErrSameFile = errors.New("同じファイルがすでに置き場所として指定されています")

// DeviceLocations は、この PC で、どの項目をどの置き場所に置くかの組です。ほかの PC へは写しません。
type DeviceLocations struct {
	byItem map[ItemName][]Location
}

// NewDeviceLocations は空の組を作ります。
func NewDeviceLocations() *DeviceLocations {
	return &DeviceLocations{byItem: map[ItemName][]Location{}}
}

// SetLocation は、項目に置き場所を足します。同じ実ファイルが、どこかの項目（同じ項目を含む）に
// すでにあれば受け付けません（INV-0006-LOCATION-ONE-ITEM）。
func (d *DeviceLocations) SetLocation(name ItemName, loc Location) error {
	return d.SetLocationWith(name, loc, nil)
}

// SetLocationWith は、real で実体のパス（シンボリックリンクを辿った先）に直してから比べます（compare=canonical-real-file）。
// 実体のパスを求めるのはファイルに触れるので、インフラストラクチャ層が渡します。
func (d *DeviceLocations) SetLocationWith(name ItemName, loc Location, real func(Location) Location) error {
	return d.SetLocationOn(name, loc, real, WSL)
}

// SetLocationOn は、その PC の OS の決まりで正規の形にそろえて比べます。
func (d *DeviceLocations) SetLocationOn(name ItemName, loc Location, real func(Location) Location, on Platform) error {
	key := func(l Location) string {
		if real != nil {
			l = real(l)
		}
		return l.CanonicalOn(on)
	}
	c := key(loc)
	for other, locs := range d.byItem {
		for _, l := range locs {
			if key(l) == c {
				if other == name {
					return fmt.Errorf("%w：項目 %s にすでに指定してあります（%s）", ErrSameFile, name, l)
				}
				return fmt.Errorf("%w：項目 %s と同じファイルです（%s）", ErrSameFile, other, l)
			}
		}
	}
	d.byItem[name] = append(d.byItem[name], loc)
	return nil
}

// Restore は、保存しておいた組を読み戻します（指定したときに確かめ済みなので、比べ直さない。
// 比べ直すと、OS ごとの比べ方の違いで、読み戻せなくなることがある）。
func (d *DeviceLocations) Restore(name ItemName, loc Location) {
	d.byItem[name] = append(d.byItem[name], loc)
}

// UnsetLocation は、項目から置き場所を外します。外した後に置き場所が残っているかを返します。
func (d *DeviceLocations) UnsetLocation(name ItemName, loc Location) (remaining int, found bool) {
	return d.UnsetLocationOn(name, loc, WSL)
}

// UnsetLocationOn は、その PC の OS の決まりで比べて、項目から置き場所を外します。
func (d *DeviceLocations) UnsetLocationOn(name ItemName, loc Location, on Platform) (remaining int, found bool) {
	c := loc.CanonicalOn(on)
	locs := d.byItem[name]
	out := locs[:0]
	for _, l := range locs {
		if l.CanonicalOn(on) == c {
			found = true
			continue
		}
		out = append(out, l)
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
	return append([]Location(nil), d.byItem[name]...)
}

// All は、すべての組を名前の順に返します。
func (d *DeviceLocations) All() map[ItemName][]Location {
	out := map[ItemName][]Location{}
	for k, v := range d.byItem {
		out[k] = append([]Location(nil), v...)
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

// SyncItem は、項目の記載（状態）と、この PC の置き場所を合わせた読み取り用の値です（POL-0001）。
// 写しへ渡します。写しは記載の中身を読みません。
type SyncItem struct {
	Name      ItemName
	State     EntryState
	Locations []Location
	// EntryFile は、項目の記載のファイル名です（写しが、記載のぶつかりを項目の名前で見せるため）。
	EntryFile string
}

// SyncItemChanged は、項目の状態か置き場所が変わったことを表す公開のイベントです（版 1）。
type SyncItemChanged struct {
	ItemName  ItemName
	State     EntryState
	Locations []Location
}

// BadEntryNotificationRequested は、記載の形の誤りを知らせる通知を頼むイベントです（INV-0007）。
type BadEntryNotificationRequested struct {
	FileName string
	Reason   string
}
