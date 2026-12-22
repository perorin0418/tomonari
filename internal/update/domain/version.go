// Package domain は、自動アップデート（update）のドメイン層です。
// 版の比べ方、リリースの選び方、求める版の印の読み解き、入れ替えの進み具合（Rollout）と停止の決定（UpdateHold）を持ちます。
package domain

import (
	"encoding/json"
	"errors"
	"strings"
)

// AppVersion は tomonari の版です。semver の優先順位で比べます。
// タグを付けずに作った版（semver でない文字列）は、どのリリースよりも古いとみなします。
type AppVersion struct {
	text string // 利用者に見せる形（v1.2.3）
	core [3]string
	pre  []string
	ok   bool
}

// ParseVersion は版の文字列を読みます。先頭の v はあってもなくても同じです。semver でなければ、タグの無い開発用の版です。
func ParseVersion(s string) AppVersion {
	raw := strings.TrimSpace(s)
	dev := AppVersion{text: raw}
	if raw == "" {
		dev.text = "dev"
	}
	rest := strings.TrimPrefix(raw, "v")
	rest, build, hasBuild := strings.Cut(rest, "+")
	if hasBuild && !validIDs(build, false) {
		return dev
	}
	core, pre, hasPre := strings.Cut(rest, "-")
	if hasPre && !validIDs(pre, true) {
		return dev
	}
	nums := strings.Split(core, ".")
	if len(nums) != 3 {
		return dev
	}
	v := AppVersion{text: "v" + strings.TrimPrefix(raw, "v"), ok: true}
	for i, n := range nums {
		if !isNumber(n) || len(n) > 1 && n[0] == '0' {
			return dev
		}
		v.core[i] = n
	}
	if hasPre {
		v.pre = strings.Split(pre, ".")
	}
	return v
}

func validIDs(s string, noLeadingZero bool) bool {
	for _, id := range strings.Split(s, ".") {
		if id == "" || noLeadingZero && isNumber(id) && len(id) > 1 && id[0] == '0' {
			return false
		}
		for _, r := range id {
			if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-') {
				return false
			}
		}
	}
	return true
}

func isNumber(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// String は、利用者に見せる版の文字列です。
func (v AppVersion) String() string {
	if v.text == "" {
		return "dev"
	}
	return v.text
}

// IsDev は、タグの無い開発用の版かを返します。
func (v AppVersion) IsDev() bool { return !v.ok }

// IsPrerelease は、プレリリースの版かを返します。
func (v AppVersion) IsPrerelease() bool { return v.ok && len(v.pre) > 0 }

// IsRelease は、リリースになりうる版（タグが付き、プレリリースでない）かを返します。
func (v AppVersion) IsRelease() bool { return v.ok && len(v.pre) == 0 }

func compareNumber(a, b string) int {
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

// Compare は、semver の優先順位で比べます（-1：古い、0：同じ、1：新しい）。
func (v AppVersion) Compare(o AppVersion) int {
	switch {
	case !v.ok && !o.ok:
		return 0
	case !v.ok:
		return -1
	case !o.ok:
		return 1
	}
	for i := range v.core {
		if c := compareNumber(v.core[i], o.core[i]); c != 0 {
			return c
		}
	}
	switch {
	case len(v.pre) == 0 && len(o.pre) == 0:
		return 0
	case len(v.pre) == 0:
		return 1
	case len(o.pre) == 0:
		return -1
	}
	for i := 0; i < len(v.pre) && i < len(o.pre); i++ {
		a, b := v.pre[i], o.pre[i]
		if a == b {
			continue
		}
		switch an, bn := isNumber(a), isNumber(b); {
		case an && bn:
			return compareNumber(a, b)
		case an:
			return -1
		case bn:
			return 1
		}
		return strings.Compare(a, b)
	}
	switch {
	case len(v.pre) < len(o.pre):
		return -1
	case len(v.pre) > len(o.pre):
		return 1
	}
	return 0
}

// OlderThan は、o より古いかを返します。
func (v AppVersion) OlderThan(o AppVersion) bool { return v.Compare(o) < 0 }

// MarkFormat は、この版が知っている求める版の印の形の番号です。
const MarkFormat = 1

// RequiredVersion は、求める版の印の中身です。版は update だけが読み解きます（REL-0006）。
type RequiredVersion struct{ Version AppVersion }

// ErrUnknownMarkFormat は、印の形が自分の知らない新しいものであることを表します（INV-0509）。
var ErrUnknownMarkFormat = errors.New("求める版の印が読めない")

// ErrCorruptMark は、印の形は知っているのに中身が壊れていることを表します（INV-0509）。
var ErrCorruptMark = errors.New("求める版の印が壊れている")

type markJSON struct {
	Format  int    `json:"format"`
	Version string `json:"version"`
}

// ParseRequiredVersion は、写しから渡されたバイト列を読み解きます。
func ParseRequiredVersion(b []byte) (RequiredVersion, error) {
	// 新しい形では version の型が変わっているかもしれないので、形の番号だけを先に読む。
	var f struct {
		Format int `json:"format"`
	}
	if err := json.Unmarshal(b, &f); err != nil || f.Format < 1 {
		return RequiredVersion{}, ErrCorruptMark
	}
	if f.Format > MarkFormat {
		return RequiredVersion{}, ErrUnknownMarkFormat
	}
	var m markJSON
	if err := json.Unmarshal(b, &m); err != nil {
		return RequiredVersion{}, ErrCorruptMark
	}
	v := ParseVersion(m.Version)
	if !v.IsRelease() {
		return RequiredVersion{}, ErrCorruptMark // 印になるのはリリースの版だけ（INV-0501）
	}
	return RequiredVersion{Version: v}, nil
}

// Bytes は、保管庫に置く印の中身です。
func (r RequiredVersion) Bytes() []byte {
	b, _ := json.Marshal(markJSON{Format: MarkFormat, Version: r.Version.String()})
	return b
}
