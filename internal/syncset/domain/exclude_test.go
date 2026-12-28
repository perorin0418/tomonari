package domain

import (
	"errors"
	"strings"
	"testing"
)

func excludeSet(t *testing.T, patterns ...string) ExcludeSet {
	t.Helper()
	var ps []ExcludePattern
	for _, s := range patterns {
		p, err := NewExcludePattern(s)
		if err != nil {
			t.Fatalf("%q を受け付けません：%v", s, err)
		}
		ps = append(ps, p)
	}
	return NewExcludeSet(ps)
}

// checkMatch は、当たるパスと当たらないパスを確かめます。/ で終わるパスは、フォルダーそのものです。
func checkMatch(t *testing.T, patterns []string, hit, miss []string) {
	t.Helper()
	set := excludeSet(t, patterns...)
	got := func(p string) bool { return set.Match(strings.TrimSuffix(p, "/"), strings.HasSuffix(p, "/")) }
	for _, p := range hit {
		t.Logf("実際: 指定=%q、パス=%s、当たる=%v", patterns, p, got(p))
		if !got(p) {
			t.Errorf("%q が %s に当たりません", patterns, p)
		}
	}
	for _, p := range miss {
		t.Logf("実際: 指定=%q、パス=%s、当たる=%v", patterns, p, got(p))
		if got(p) {
			t.Errorf("%q が %s に当たりました", patterns, p)
		}
	}
}

// AC-0012-01-NAME
func TestAC_0012_01_Name(t *testing.T) {
	checkMatch(t, []string{"*.log"}, []string{"a.log", "x/a.log", "x/y/.log", "b.log/c.md"}, []string{"a.LOG", "a.log.md"})
}

// AC-0012-02-FOLDER
func TestAC_0012_02_Folder(t *testing.T) {
	checkMatch(t, []string{"projects/"}, []string{"projects/a.md", "x/projects/b/c.md", "projects/"}, []string{"projects2/a.md", "x/y/projects"})
}

// AC-0012-03-PATH
func TestAC_0012_03_Path(t *testing.T) {
	for _, p := range []string{"x/a.md", "x/*.md"} {
		checkMatch(t, []string{p}, []string{"x/a.md", "x/a.md/b"}, []string{"y/x/a.md", "x/z/a.md"})
	}
}

// AC-0012-04-STARS
func TestAC_0012_04_Stars(t *testing.T) {
	checkMatch(t, []string{"x/**/a.md"}, []string{"x/a.md", "x/y/a.md", "x/y/z/a.md"}, []string{"a.md", "x/b.md"})
	checkMatch(t, []string{"**/a.md"}, []string{"x/a.md", "x/y/a.md", "x/y/z/a.md", "a.md"}, []string{"x/b.md"})
	checkMatch(t, []string{"x/**"}, []string{"x/a.md", "x/y/a.md", "x/y/z/a.md", "x/b.md"}, []string{"a.md", "x/", "x"})
	checkMatch(t, []string{"?.md"}, []string{"x/a.md", "x/y/a.md", "x/y/z/a.md", "a.md", "x/b.md"}, nil)
}

// AC-0012-05-ANY（判定は動いている OS を見ない。同じテストを Windows の CI でも動かす）
func TestAC_0012_05_Any(t *testing.T) {
	for _, ps := range [][]string{{"*.log", "cache/"}, {"cache/", "*.log"}} {
		checkMatch(t, ps, []string{"a.log", "cache/a.md"}, []string{"b.md"})
	}
}

// AC-0012-33-PATH-FOLDER
func TestAC_0012_33_PathFolder(t *testing.T) {
	checkMatch(t, []string{"x/b/"}, []string{"x/b/c.md"}, []string{"y/x/b/c.md", "projects/a.md", "y/projects/a.md", "x/b"})
	checkMatch(t, []string{"projects/**"}, []string{"projects/a.md"}, []string{"x/b/c.md", "y/x/b/c.md", "y/projects/a.md", "x/b"})
}

// AC-0012-01-NAME・AC-0012-04-STARS（? は 1 文字で、日本語も 1 文字と数える。* が多くても、すぐに終わる）
func TestAC_0012_01_RunesAndManyStars(t *testing.T) {
	checkMatch(t, []string{"?.md"}, []string{"あ.md"}, []string{"ああ.md", ".md"})
	many := strings.Repeat("*a", 40) + "b"
	checkMatch(t, []string{many}, nil, []string{strings.Repeat("a", 5000)})
	checkMatch(t, []string{strings.Repeat("**/a/", 20) + "b"}, nil, []string{strings.Repeat("a/", 1000) + "c"})
}

// AC-0012-06-FORM（書き方の確かめ。記載を作らないことは application のテストで確かめる）
func TestAC_0012_06_Form(t *testing.T) {
	for in, hint := range map[string]string{
		"": "", "  ": "", "/projects/": "projects/**", "a//b": "", "./a": "", "../a": "", "!a": "", `a\b`: "/",
		"a\nb": "", "[ab].md": "?", "{a,b}.md": "?", "a**b": "", "***": "",
		"/": "", "a//": "", "a\x00b": "", "a\xffb": "",
	} {
		p, err := NewExcludePattern(in)
		t.Logf("実際: 指定=%q、受け付けた=%q、理由=%v", in, p, err)
		if !errors.Is(err, ErrBadPattern) || p != "" {
			t.Errorf("%q を受け付けました", in)
		} else if !strings.Contains(err.Error(), hint) {
			t.Errorf("%q の代わりの書き方が示されません：%v", in, err)
		}
	}
	_, err := NewExcludePattern("/projects/")
	if err == nil || !strings.Contains(err.Error(), "「projects/」") {
		t.Errorf("どの深さでも当たる書き方が示されません：%v", err)
	}
}

// AC-0012-07-TRIM（前後の空白を取り除き、同じ指定なら同じ記載になる）
func TestAC_0012_07_Trim(t *testing.T) {
	a, errA := NewExcludePattern("*.log")
	b, errB := NewExcludePattern(" *.log\t")
	t.Logf("実際: %q と %q、ファイル名=%s と %s", a, b, a.FileName(), b.FileName())
	if errA != nil || errB != nil || a != b || a.FileName() != b.FileName() {
		t.Fatal("前後の空白だけが違う指定が、別の指定になりました")
	}
}

// AC-0012-15-SHARE（どの PC でも同じ名前・同じバイト列。名前の計算は変えられないので、値で確かめる）
func TestAC_0012_15_ExcludeEntryCanonical(t *testing.T) {
	e := ExcludeEntry{Item: "skills", Pattern: "my logs/*.log"}
	want := "tomonari-exclude 1\nitem skills\npattern my logs/*.log\nremoved false\n"
	t.Logf("実際: 中身=%q、ファイル名=%s", e.Encode(), e.Pattern.FileName())
	if string(e.Encode()) != want {
		t.Fatal("決まった書き方と違います")
	}
	// FNV-1a 128 ビットの公開されている値（"a"）。
	if got := ExcludePattern("a").FileName(); got != "d228cb696f1a8caf78912b704e4a8964" {
		t.Fatalf("ファイル名の計算が変わりました：%s", got)
	}
	r := ReadExclude("skills", e.Pattern.FileName(), e.Encode())
	if r.Err != nil || !r.Canonical || r.Entry != e {
		t.Fatalf("書いた記載を読み戻せません：%+v", r)
	}
	crlf := ReadExclude("skills", e.Pattern.FileName(), []byte(strings.ReplaceAll(want, "\n", "\r\n")))
	if crlf.Err != nil || crlf.Canonical || crlf.Entry != e {
		t.Fatalf("改行だけが違う記載：%+v", crlf)
	}
}

// AC-0012-27-BAD・AC-0012-29-DISCARD（読めない記載の見分けと、捨てたことを表す中身）
func TestAC_0012_27_ReadExclude(t *testing.T) {
	ok := ExcludeEntry{Item: "skills", Pattern: "*.log"}
	file := ok.Pattern.FileName()
	for name, c := range map[string]struct{ file, data string }{
		"版が無い":    {file, "item skills\npattern *.log\nremoved false\n"},
		"新しい版":    {file, "tomonari-exclude 2\nitem skills\npattern *.log\nremoved false\n"},
		"項目が違う":   {file, "tomonari-exclude 1\nitem agents\npattern *.log\nremoved false\n"},
		"名前が違う":   {ExcludePattern("*.key").FileName(), string(ok.Encode())},
		"使えない書き方": {file, "tomonari-exclude 1\nitem skills\npattern [ab]\nremoved false\n"},
		"印が無い":    {file, "tomonari-exclude 1\nitem skills\npattern *.log\n"},
		"空":       {file, ""},
	} {
		r := ReadExclude("skills", c.file, []byte(c.data))
		t.Logf("実際: %s：状態=%s、理由=%v", name, r.State(), r.Err)
		if r.State() != Invalid {
			t.Errorf("%s の記載を読めたことにしました", name)
		}
	}
	d := DiscardedExclude("skills")
	r := ReadExclude("skills", file, d.Encode())
	t.Logf("実際: 捨てた記載=%q、状態=%s", d.Encode(), r.State())
	if string(d.Encode()) != "tomonari-exclude 1\nitem skills\ndiscarded true\n" || r.State() != Removed || !r.Canonical {
		t.Fatal("捨てた記載が、読めるものとして扱われません")
	}
}
