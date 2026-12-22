package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

// Repository は、リリースを取ってくるリポジトリです。作者のものに固定します（人から聞いた）。
const Repository = "perorin0418/tomonari"

// ReleaseDigest は、GitHub のリリースの API が実行ファイルごとに出す SHA-256 の値です。
type ReleaseDigest struct{ hex string }

// ParseReleaseDigest は、API の値（sha256: に 64 桁の 16 進数）を読みます。無い・形が違うときは ok=false です。
func ParseReleaseDigest(s string) (d ReleaseDigest, ok bool) {
	h, found := strings.CutPrefix(s, "sha256:")
	if !found || len(h) != 64 {
		return ReleaseDigest{}, false
	}
	b, err := hex.DecodeString(h)
	if err != nil {
		return ReleaseDigest{}, false
	}
	return ReleaseDigest{hex: hex.EncodeToString(b)}, true
}

// DigestOf は、実行ファイルの中身の SHA-256 です。
func DigestOf(b []byte) ReleaseDigest {
	h := sha256.Sum256(b)
	return ReleaseDigest{hex: hex.EncodeToString(h[:])}
}

// Matches は、値が 1 バイトの違いも無く同じかを返します。値が無ければ合いません。
func (d ReleaseDigest) Matches(o ReleaseDigest) bool { return d.hex != "" && d.hex == o.hex }

func (d ReleaseDigest) String() string { return d.hex }

// Asset は、リリースに置いた 1 つの実行ファイルです。Digest は API の値のままです。
type Asset struct {
	Name   string
	URL    string
	Digest string
}

// Release は、GitHub のリリースです。
type Release struct {
	Version    AppVersion
	Prerelease bool
	Draft      bool
	Assets     []Asset
}

// Usable は、入れ替える先・印の資格になるリリース（プレリリース・下書きでない）かを返します。
func (r Release) Usable() bool { return !r.Draft && !r.Prerelease && r.Version.IsRelease() }

// AssetFor は、名前の実行ファイルを返します。
func (r Release) AssetFor(name string) (Asset, bool) {
	for _, a := range r.Assets {
		if a.Name == name {
			return a, true
		}
	}
	return Asset{}, false
}

// AssetName は、OS と CPU 向けの実行ファイルの名前です（リリースを作る仕組みが付ける名前と同じ）。
func AssetName(goos, goarch string) string {
	n := "tomonari_" + goos + "_" + goarch
	if goos == "windows" {
		n += ".exe"
	}
	return n
}

// FindRelease は、一覧から、使えるリリースのうち同じ版のものを探します。
func FindRelease(rs []Release, v AppVersion) (Release, bool) {
	for _, r := range rs {
		if r.Usable() && r.Version.Compare(v) == 0 {
			return r, true
		}
	}
	return Release{}, false
}

// Floor は、入れ替える先の版の下限です。nil のものは当てはめません。
type Floor struct {
	AtLeast *AppVersion // この版以上（求める版の印・失敗した版）
	Above   *AppVersion // この版より新しい（取り下げられた版）
}

// PickRelease は、今の版より新しく、下限に合うリリースのうち、版がいちばん大きいものを選びます（POL-0501）。
func PickRelease(rs []Release, current AppVersion, floors ...Floor) (Release, bool) {
	var best Release
	found := false
next:
	for _, r := range rs {
		if !r.Usable() || !current.OlderThan(r.Version) {
			continue
		}
		for _, f := range floors {
			if f.AtLeast != nil && r.Version.OlderThan(*f.AtLeast) || f.Above != nil && !f.Above.OlderThan(r.Version) {
				continue next
			}
		}
		if !found || best.Version.OlderThan(r.Version) {
			best, found = r, true
		}
	}
	return best, found
}

// 入れ替えに失敗した理由（INV-0505）。文はそのまま状態に示します。
var (
	ErrFetch      = errors.New("取ってこられない")
	ErrNoRelease  = errors.New("印の版以上のリリースが無い")
	ErrNoAsset    = errors.New("自分向けの実行ファイルが無い")
	ErrDigest     = errors.New("GitHub の値と合わない")
	ErrTrial      = errors.New("試しに動かせない")
	ErrReplace    = errors.New("置き換えられない")
	ErrRestart    = errors.New("起動し直せない")
	ErrWithdrawn  = errors.New("失敗した版が取り下げられた")
	ErrRateLimit  = errors.New("GitHub が問い合わせを断っている")
	ErrNoGitHub   = errors.New("GitHub につながらない")
	ErrNoVault    = errors.New("保管庫につながらない")
	ErrMarkRead   = errors.New("求める版の印を保管庫から読み出せない")
	ErrVaultWrite = errors.New("保管庫に印を書けない")
)

// Qualification は、今動いている実行ファイルで求める版の印を上げてよいか（資格）です（INV-0501）。
type Qualification string

// 資格の確かめの結果。
const (
	Unknown       Qualification = ""             // まだ確かめていない
	Qualified     Qualification = "qualified"    // リリースの自分向けの実行ファイルと同じ
	DevBuild      Qualification = "dev"          // タグの無い開発用の版
	PrereleaseRun Qualification = "prerelease"   // プレリリースの版
	NotInRelease  Qualification = "not-released" // リリースに無い版
	DigestDiffers Qualification = "digest"       // GitHub の値と合わない版
)

// QualifyByForm は、版の形だけで資格が無いと分かるときに、それを返します（GitHub に問い合わせない）。
func QualifyByForm(v AppVersion) Qualification {
	switch {
	case v.IsDev():
		return DevBuild
	case v.IsPrerelease():
		return PrereleaseRun
	}
	return Unknown
}

// Qualify は、一覧と今の実行ファイルの SHA-256 から資格を決めます。
func Qualify(rs []Release, v AppVersion, asset string, running ReleaseDigest) Qualification {
	if q := QualifyByForm(v); q != Unknown {
		return q
	}
	r, ok := FindRelease(rs, v)
	if !ok {
		return NotInRelease
	}
	a, ok := r.AssetFor(asset)
	if !ok {
		return DigestDiffers
	}
	d, ok := ParseReleaseDigest(a.Digest)
	if !ok || !d.Matches(running) {
		return DigestDiffers
	}
	return Qualified
}

// Label は、資格の無い版で動いていることを状態に示す文です。資格があるか、まだ確かめていなければ空です。
func (q Qualification) Label() string {
	switch q {
	case DevBuild:
		return "タグの無い開発用の版で動いている（ほかの PC と版が混ざりうる）"
	case PrereleaseRun:
		return "プレリリースの版で動いている（ほかの PC と版が混ざりうる）"
	case NotInRelease:
		return "リリースに無い版で動いている（ほかの PC と版が混ざりうる）"
	case DigestDiffers:
		return "GitHub の値と合わない版で動いている（ほかの PC と版が混ざりうる）"
	}
	return ""
}
