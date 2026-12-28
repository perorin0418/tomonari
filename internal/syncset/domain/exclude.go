package domain

import (
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ExcludePattern は、除外の指定です（POL-0007-EXCLUDE-PATTERN-FORM）。例：*.log、projects/。
type ExcludePattern string

// ErrBadPattern は、除外の指定が決まりに合わないことを表します。
var ErrBadPattern = errors.New("除外の指定に使えない書き方です")

func badPattern(s, why string) error { return fmt.Errorf("%w（%q）：%s", ErrBadPattern, s, why) }

// NewExcludePattern は、前後の空白を取り除き、使える書き方かを確かめます。
func NewExcludePattern(s string) (ExcludePattern, error) {
	p := strings.TrimSpace(s)
	switch {
	case p == "":
		return "", badPattern(s, "空です。*.log や projects/ のように指定してください")
	case !utf8.ValidString(p) || strings.ContainsFunc(p, unicode.IsControl):
		return "", badPattern(s, "改行などの制御文字は使えません")
	case strings.Contains(p, `\`):
		return "", badPattern(s, `\ は使えません。フォルダーの区切りには / を使ってください`)
	case strings.HasPrefix(p, "!"):
		return "", badPattern(s, "! で始まる打ち消しは使えません")
	case strings.HasPrefix(p, "/"):
		name := strings.Trim(p, "/")
		if name == "" {
			return "", badPattern(s, "/ だけでは指定できません")
		}
		any := name // 途中に / のある指定は、いちばん上からのパスになる：どの深さにも当てるには **/ が要る
		if strings.Contains(name, "/") {
			any = "**/" + name
		}
		how := fmt.Sprintf("いちばん上のフォルダーだけなら「%s/**」、どの深さのフォルダーでもなら「%s/」と書いてください", name, any)
		switch {
		case strings.HasSuffix(p, "/"):
		case strings.Contains(name, "/"):
			how = fmt.Sprintf("先頭の / を取って「%s」と書いてください（置き場所のフォルダーからのパスになります）", name)
		default:
			how = fmt.Sprintf("ファイルなら「%s」（どの深さの同じ名前にも当たります）、いちばん上のフォルダーだけなら「%s/**」と書いてください", name, name)
		}
		return "", badPattern(s, "先頭の / は使えません。"+how)
	case strings.ContainsAny(p, "[]{}"):
		return "", badPattern(s, "[ ] { } は使えません。指定を分けるか、? か * を使ってください（その文字を名前に含むファイルは、その文字を ? にすると指定できます）")
	}
	for _, seg := range strings.Split(strings.TrimSuffix(p, "/"), "/") {
		switch {
		case seg == "":
			return "", badPattern(s, "/ が続いていて、空の段があります")
		case seg == "." || seg == "..":
			return "", badPattern(s, ". と .. の段は使えません。置き場所のフォルダーからのパスで書いてください")
		case strings.Contains(seg, "**") && seg != "**":
			return "", badPattern(s, "** は、x/**/a.md のように、/ で区切った 1 つの段にそれだけで書いてください")
		}
	}
	return ExcludePattern(p), nil
}

// FileName は、除外の記載のファイル名です。同じ指定なら、どの PC でも同じ名前になります（POL-0005）。
func (p ExcludePattern) FileName() string {
	h := fnv.New128a()
	_, _ = h.Write([]byte(p))
	return fmt.Sprintf("%x", h.Sum(nil))
}

// compiledExclude は、読み解いた 1 つの指定です。
type compiledExclude struct {
	segs       []segPattern
	anyDepth   bool // 途中に / が無い：どの深さの名前とも比べる
	folderOnly bool // / で終わる
}

// segPattern は、パスの 1 つの段と比べるものです。
type segPattern struct {
	runes []rune
	deep  bool // 0 個以上の段に当たる
}

func (s segPattern) match(name []rune) bool {
	return wildcard(s.runes, name, func(r rune) bool { return r == '*' }, func(p, r rune) bool { return p == '?' || p == r })
}

// ExcludeSet は、読み解いた除外の並びです。1 つの項目で何千回も尋ねるので、先に読み解いておきます。
type ExcludeSet struct{ list []compiledExclude }

// NewExcludeSet は、除外の並びを読み解きます。
func NewExcludeSet(patterns []ExcludePattern) ExcludeSet {
	var set ExcludeSet
	for _, p := range patterns {
		body := strings.TrimSuffix(string(p), "/")
		c := compiledExclude{folderOnly: body != string(p), anyDepth: !strings.Contains(body, "/")}
		segs := strings.Split(body, "/")
		for i, s := range segs {
			switch {
			case s != "**":
				c.segs = append(c.segs, segPattern{runes: []rune(s)})
			case i == len(segs)-1: // 終わりの ** は 1 個以上の段に当たる
				c.segs = append(c.segs, segPattern{runes: []rune("*")}, segPattern{deep: true})
			default:
				c.segs = append(c.segs, segPattern{deep: true})
			}
		}
		if c.anyDepth {
			c.segs = append([]segPattern{{deep: true}}, c.segs...)
		}
		set.list = append(set.list, c)
	}
	return set
}

// Match は、フォルダーの中のパス（区切りは /）が除外に当たるかを決めます（POL-0003-EXCLUDE-MATCH）。
// folder は、パスがフォルダーかです。上のフォルダーが当たれば、その下のすべてに当たります。
func (s ExcludeSet) Match(path string, folder bool) bool {
	if len(s.list) == 0 {
		return false
	}
	var segs [][]rune
	for _, seg := range strings.Split(path, "/") {
		segs = append(segs, []rune(seg))
	}
	for _, c := range s.list {
		for n := 1; n <= len(segs); n++ {
			if c.folderOnly && n == len(segs) && !folder {
				continue
			}
			if wildcard(c.segs, segs[:n], func(p segPattern) bool { return p.deep }, segPattern.match) {
				return true
			}
		}
	}
	return false
}

// wildcard は、0 個以上に当たるもの（star）を含む並びを比べます。戻るのは最後の star までなので、長くても時間がかかりません。
func wildcard[P, T any](pat []P, in []T, star func(P) bool, eq func(P, T) bool) bool {
	p, i, back, from := 0, 0, -1, 0
	for i < len(in) {
		switch {
		case p < len(pat) && star(pat[p]):
			back, from = p, i
			p++
		case p < len(pat) && eq(pat[p], in[i]):
			p++
			i++
		case back >= 0:
			from++
			p, i = back+1, from
		default:
			return false
		}
	}
	for p < len(pat) && star(pat[p]) {
		p++
	}
	return p == len(pat)
}

// ExcludeFormatVersion は、除外の記載の決まった書き方の版です。
const ExcludeFormatVersion = 1

// ExcludeEntry は、除外の記載です。指定 1 つごとに 1 つ持ちます（POL-0005-EXCLUDE-PER-PATTERN）。
type ExcludeEntry struct {
	Item      ItemName
	Pattern   ExcludePattern
	Removed   RemovedMark
	Discarded bool // どの指定のものか分からない記載を捨てた（指定を持たない。POL-0006）
}

// DiscardedExclude は、捨てたことを表す記載です。何にも当たらず、読めるものとして扱います。
func DiscardedExclude(item ItemName) ExcludeEntry { return ExcludeEntry{Item: item, Discarded: true} }

// Encode は、決まった書き方のバイト列にします。
func (e ExcludeEntry) Encode() []byte {
	head := fmt.Sprintf("tomonari-exclude %d\nitem %s\n", ExcludeFormatVersion, e.Item)
	if e.Discarded {
		return []byte(head + "discarded true\n")
	}
	return []byte(head + fmt.Sprintf("pattern %s\nremoved %t\n", e.Pattern, bool(e.Removed)))
}

// ExcludeRead は、除外の記載を読んだ結果です。
type ExcludeRead struct {
	Entry     ExcludeEntry
	Canonical bool  // 決まった書き方のとおり
	Err       error // 読めない（invalid）
}

// State は、記載の状態です。捨てた記載は removed です。
func (r ExcludeRead) State() EntryState {
	switch {
	case r.Err != nil:
		return Invalid
	case r.Entry.Discarded || bool(r.Entry.Removed):
		return Removed
	}
	return Listed
}

// ReadExclude は、項目 item の場所にある、ファイル名 file の除外の記載を読みます（POL-0006-BAD-EXCLUDE-STOPS-ITEM）。
func ReadExclude(item ItemName, file string, data []byte) ExcludeRead {
	e, err := decodeExclude(data)
	switch {
	case err != nil:
	case e.Item != item:
		err = errors.New("記載の中の項目の名前が、置いてある場所と違う")
	case !e.Discarded && e.Pattern.FileName() != file:
		err = errors.New("記載の中の指定が、ファイル名と合わない")
	}
	if err != nil {
		return ExcludeRead{Err: err}
	}
	return ExcludeRead{Entry: e, Canonical: string(e.Encode()) == string(data)}
}

// ExcludeText は、除外の記載の指定と、外した印の無い正しい記載か（listed）を答えます。読めなければ、どちらも空です。
// 写しが、復号できない記載を書き直してよいかと、どの指定のものかを示すときだけに使います。写しは記載の書き方を読み解きません（POL-0148）。
func ExcludeText(item, file string, data []byte) (pattern string, listed bool) {
	r := ReadExclude(ItemName(item), file, data)
	return string(r.Entry.Pattern), r.State() == Listed
}

func decodeExclude(data []byte) (ExcludeEntry, error) {
	fields, err := decodeFields(data)
	if err != nil {
		return ExcludeEntry{}, err
	}
	switch v := fields["tomonari-exclude"]; v {
	case fmt.Sprint(ExcludeFormatVersion):
	case "":
		return ExcludeEntry{}, errors.New("除外の記載の書き方の版がありません")
	default:
		return ExcludeEntry{}, fmt.Errorf("読めない書き方の版 %s です", v)
	}
	item, err := NewItemName(fields["item"])
	if err != nil {
		return ExcludeEntry{}, fmt.Errorf("記載の中の項目の名前: %w", err)
	}
	if fields["discarded"] == "true" {
		return DiscardedExclude(item), nil
	}
	p, err := NewExcludePattern(fields["pattern"])
	if err != nil {
		return ExcludeEntry{}, err
	}
	switch fields["removed"] {
	case "true", "false":
		return ExcludeEntry{Item: item, Pattern: p, Removed: fields["removed"] == "true"}, nil
	}
	return ExcludeEntry{}, errors.New("記載の外した印を読めません")
}

// Excluder は、この項目の除外に、フォルダーの中のパスが当たるかを決める判定です。写しは、これを呼ぶだけで、書き方を読み解きません（REL-0001）。
func (it SyncItem) Excluder() func(path string, folder bool) bool {
	return NewExcludeSet(it.Excludes).Match
}

// ExcluderIf は、指定を足すと新しく当たるようになるパスの判定です。使えない書き方があれば、誤りを返します。
func (it SyncItem) ExcluderIf(patterns []string) (func(path string, folder bool) bool, error) {
	var ps []ExcludePattern
	for _, s := range patterns {
		p, err := NewExcludePattern(s)
		if err != nil {
			return nil, err
		}
		ps = append(ps, p)
	}
	add, now := NewExcludeSet(ps), NewExcludeSet(it.Excludes)
	return func(path string, folder bool) bool { return add.Match(path, folder) && !now.Match(path, folder) }, nil
}

// ExcludesID は、除外の並びの違いによらない、除外の組の識別です（組が変わったかを確かめるため）。
func (it SyncItem) ExcludesID() string {
	var ss []string
	for _, p := range it.Excludes {
		ss = append(ss, string(p))
	}
	slices.Sort(ss)
	return "=" + strings.Join(ss, "\n")
}
