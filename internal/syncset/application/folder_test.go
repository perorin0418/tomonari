package application_test

import (
	"errors"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/perorin0418/tomonari/internal/syncset/application"
	"github.com/perorin0418/tomonari/internal/syncset/domain"
	"github.com/perorin0418/tomonari/internal/syncset/infrastructure"
)

const exDir = "/excludes"

func newFolderService() (*application.Service, *memFS, *notes) {
	s, fs, nt := newService()
	s.Excludes = func(f string) application.EntryStore {
		return infrastructure.DirStore{FS: fs, Dir: path.Join(exDir, f)}
	}
	s.Kinds = &infrastructure.MemoryKinds{}
	return s, fs, nt
}

func view(t *testing.T, s *application.Service, name string) application.ItemView {
	t.Helper()
	items, _, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if string(it.Name) == name {
			return it
		}
	}
	return application.ItemView{}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func refused(t *testing.T, what string, err error, words ...string) {
	t.Helper()
	t.Logf("実際: %s → 誤り=%v", what, err)
	if err == nil {
		t.Fatalf("%s が受け付けられました", what)
	}
	for _, w := range words {
		if !strings.Contains(err.Error(), w) {
			t.Fatalf("%s の理由に「%s」がありません", what, w)
		}
	}
}

func excludeCount(fs *memFS) int {
	n := 0
	for p := range fs.files {
		if strings.HasPrefix(p, exDir+"/") {
			n++
		}
	}
	return n
}

func addFolder(t *testing.T, s *application.Service, name string, excludes ...string) application.Added {
	t.Helper()
	a, err := s.AddItem(name, domain.FolderItem, excludes...)
	must(t, err)
	return a
}

// AC-0011-02-NOT-GUESSED（種類を明示しなければ、ファイルの項目になる）
func TestAC_0011_02_NotGuessed(t *testing.T) {
	s, fs, _ := newFolderService()
	_, err := s.Add("a")
	must(t, err)
	_, err = s.SetLocation("a", "/w/D")
	got := string(fs.files[path.Join(dir, "a")])
	t.Logf("実際: 誤り=%v、種類=%s、記載=%q", err, view(t, s, "a").Kind, got)
	if err != nil || view(t, s, "a").Kind != domain.FileItem || got != "tomonari-entry 1\nname a\nremoved false\n" {
		t.Fatal("ファイルの項目になりません")
	}
}

// AC-0011-03-OTHER-KIND
func TestAC_0011_03_OtherKind(t *testing.T) {
	for _, now := range []domain.ItemKind{domain.FileItem, domain.FolderItem} {
		for _, removed := range []bool{false, true} {
			s, fs, _ := newFolderService()
			_, err := s.AddItem("a", now)
			must(t, err)
			if removed {
				_, err = s.Remove("a")
				must(t, err)
			}
			before := string(fs.files[path.Join(dir, "a")])
			other := domain.FileItem
			if now == domain.FileItem {
				other = domain.FolderItem
			}
			_, err = s.AddItem("a", other)
			refused(t, now.String()+"の項目を違う種類で足す", err, now.String()+"の項目です")
			if after := string(fs.files[path.Join(dir, "a")]); !errors.Is(err, domain.ErrOtherKind) || after != before {
				t.Fatalf("記載が変わりました：%q → %q", before, after)
			}
		}
	}
}

// AC-0011-04-OLD-REMOVED（前の版が、ファイルの書き方で外したフォルダーの項目）
func TestAC_0011_04_OldRemoved(t *testing.T) {
	old := domain.ItemEntry{Name: "skills", Removed: true}.Encode()
	for _, c := range []struct {
		name     string
		location bool
		excludes []string
		ok       bool
	}{{"置き場所が覚えている", true, nil, true}, {"除外の記載がある", false, []string{"*.key"}, true}, {"どちらも無い", false, nil, false}} {
		s, fs, _ := newFolderService()
		addFolder(t, s, "skills", c.excludes...)
		if c.location {
			_, err := s.SetLocation("skills", "/w/skills")
			must(t, err)
		}
		fs.files[path.Join(dir, "skills")] = old
		_, err := s.AddItem("skills", domain.FolderItem)
		v := view(t, s, "skills")
		t.Logf("実際: %s：誤り=%v、状態=%s、種類=%s", c.name, err, v.State, v.Kind)
		if c.ok != (err == nil) || c.ok && (v.State != domain.Listed || v.Kind != domain.FolderItem) {
			t.Fatal("フォルダーとしての足し直しの受け付けが違います")
		}
		if !c.ok && !strings.Contains(err.Error(), "ファイルの項目です") {
			t.Fatal("ファイルの項目であることが示されません")
		}
	}
}

// AC-0011-05-REPAIR・AC-0011-28-INVALID（形の誤った記載の、種類の手がかり）
func TestAC_0011_05_28_Invalid(t *testing.T) {
	broken := []byte("壊れた")
	setup := func(last domain.ItemKind) (*application.Service, *memFS) {
		s, fs, _ := newFolderService()
		if last != "" {
			_, err := s.AddItem("a", last)
			must(t, err)
		}
		fs.files[path.Join(dir, "a")] = broken
		_, _, err := s.Reload()
		must(t, err)
		return s, fs
	}
	for last, ok := range map[domain.ItemKind]bool{domain.FolderItem: true, domain.FileItem: false, "": true} {
		s, fs := setup(last)
		_, err := s.AddItem("a", domain.FolderItem)
		got := string(fs.files[path.Join(dir, "a")])
		t.Logf("実際: 手がかり=%q：フォルダーと明示して足す → 誤り=%v、記載=%q", last, err, got)
		if ok != (err == nil) || ok && view(t, s, "a").Kind != domain.FolderItem || !ok && (got != string(broken) || !strings.Contains(err.Error(), "ファイルの項目です")) {
			t.Fatal("形の誤った記載の直り方が違います")
		}
	}
	for last, want := range map[domain.ItemKind]domain.ItemKind{domain.FolderItem: domain.FolderItem, "": domain.FileItem} {
		s, fs := setup(last)
		_, err := s.SetLocation("a", "/w/new")
		refused(t, "形の誤った項目への置き場所の指定", err, "先に記載を直して")
		_, err = s.Remove("a")
		must(t, err)
		got := string(fs.files[path.Join(dir, "a")])
		t.Logf("実際: 手がかり=%q：外した記載=%q", last, got)
		if got != string(domain.ItemEntry{Name: "a", Kind: want, Removed: true}.Encode()) {
			t.Fatal("外した記載の種類が違います")
		}
	}
}

// AC-0011-07-CONFLICT-RESET・AC-0011-30-KIND-VIEW（種類が合わない印と、その消え方）
func TestAC_0011_07_KindMismatched(t *testing.T) {
	setup := func() *application.Service {
		s, fs, _ := newFolderService()
		_, err := s.Add("a")
		must(t, err)
		_, err = s.SetLocation("a", "/w/a")
		must(t, err)
		fs.files[path.Join(dir, "a")] = domain.ItemEntry{Name: "a", Kind: domain.FolderItem}.Encode() // ほかの PC のフォルダーの記載が勝った
		v := view(t, s, "a")
		t.Logf("実際: 種類=%s、置き場所=%v、種類が合わない=%v", v.Kind, v.Locations, v.KindMismatched)
		if len(v.Locations) != 1 || !slices.Equal(v.KindMismatched, v.Locations) {
			t.Fatal("種類が合わない印が付きません")
		}
		return s
	}
	for what, op := range map[string]func(*application.Service) error{
		"外す":    func(s *application.Service) error { _, err := s.UnsetLocation("a", "/w/a"); return err },
		"指定し直す": func(s *application.Service) error { _, err := s.SetLocation("a", "/w/a"); return err },
	} {
		s := setup()
		must(t, op(s))
		v := view(t, s, "a")
		t.Logf("実際: %s → 置き場所=%v、種類が合わない=%v", what, v.Locations, v.KindMismatched)
		if len(v.KindMismatched) != 0 {
			t.Fatal("印が消えません")
		}
	}
}

// AC-0011-09-LOCATION-FILE
func TestAC_0011_09_LocationFile(t *testing.T) {
	s, _, _ := newFolderService()
	s.IsFile = func(p string) bool { return p == "/w/F" }
	addFolder(t, s, "skills")
	_, err := s.SetLocation("skills", "/w/F")
	refused(t, "普通のファイルの指定", err, "フォルダーではありません")
	if n := len(view(t, s, "skills").Locations); n != 0 {
		t.Fatalf("置き場所が %d 個あります", n)
	}
}

// AC-0011-10-NESTED・AC-0011-11-NOT-NESTED
func TestAC_0011_10_11_Nested(t *testing.T) {
	s, _, _ := newFolderService()
	s.Own = []string{"/home/u/.config/tomonari"}
	addFolder(t, s, "skills")
	addFolder(t, s, "agents")
	for _, n := range []string{"a", "b"} {
		_, err := s.Add(n)
		must(t, err)
	}
	_, err := s.SetLocation("skills", "/w/skills")
	must(t, err)
	_, err = s.SetLocation("a", "/w/claude/a.md")
	must(t, err)
	for _, c := range []struct{ item, path, other string }{
		{"agents", "/w/skills", "項目 skills の置き場所 /w/skills"}, {"agents", "/w/skills/sub", "項目 skills の置き場所 /w/skills"},
		{"agents", "/w", "/w/"}, {"agents", "/w/claude", "項目 a の置き場所 /w/claude/a.md"}, {"b", "/w/skills/b.md", "項目 skills の置き場所 /w/skills"},
		{"agents", "/home/u/.config/tomonari", "tomonari 自身"}, {"agents", "/home/u/.config", "tomonari 自身"},
		{"skills", "/w/skills/sub", "項目 skills の置き場所 /w/skills"},
	} {
		_, err := s.SetLocation(c.item, c.path)
		refused(t, c.item+" に "+c.path, err, c.other)
		if c.path == "/w/claude" && !strings.Contains(err.Error(), "30 日戻せる版は消えません") {
			t.Fatal("置き場所の指定だけを外せばよいことが示されません")
		}
	}
	_, err = s.SetLocation("agents", "/w/skills2")
	t.Logf("実際: /w/skills2 → 誤り=%v", err)
	must(t, err)
}

// AC-0011-12-NESTED-LINK・AC-0011-13-NESTED-EXCLUDED
func TestAC_0011_12_13_NestedLinkAndExcluded(t *testing.T) {
	s, _, _ := newFolderService()
	s.RealPath = func(p string) string { return strings.Replace(p, "/w/link", "/w/skills", 1) }
	addFolder(t, s, "skills")
	addFolder(t, s, "agents")
	addFolder(t, s, "claude", "skills/")
	_, err := s.SetLocation("skills", "/w/skills")
	must(t, err)
	_, err = s.SetLocation("agents", "/w/link/new")
	refused(t, "リンクの中のまだ無いパス", err, "項目 skills の置き場所 /w/skills")
	_, err = s.SetLocation("claude", "/w/claude")
	must(t, err)
	_, err = s.SetLocation("agents", "/w/claude/skills")
	refused(t, "除外に当たる場所", err, "項目 claude の置き場所 /w/claude")
}

// AC-0011-14-OVERLAP・AC-0011-15-OVERLAP-BACK（一覧が付ける印）
func TestAC_0011_14_15_OverlapMarks(t *testing.T) {
	s, _, _ := newFolderService()
	link := "/w/one"
	s.RealPath = func(p string) string {
		if p == "/w/s" {
			return link
		}
		return p
	}
	addFolder(t, s, "skills")
	addFolder(t, s, "agents")
	_, err := s.SetLocation("skills", "/w/s")
	must(t, err)
	_, err = s.SetLocation("agents", "/w/two")
	must(t, err)
	link = "/w/two/sub"
	a, b := view(t, s, "skills"), view(t, s, "agents")
	t.Logf("実際: 重なり=%v・%v、置き場所=%v・%v", a.Overlapping, b.Overlapping, a.Locations, b.Locations)
	if len(a.Overlapping) != 1 || len(b.Overlapping) != 1 || len(a.Locations) != 1 || !strings.Contains(a.Overlapping[0].With, "agents") || !strings.Contains(b.Overlapping[0].With, "skills") {
		t.Fatal("重なる相手の印が付きません")
	}
	link = "/w/one"
	if v := view(t, s, "skills"); len(v.Overlapping) != 0 {
		t.Fatalf("重なりが消えません：%v", v.Overlapping)
	}
}

// AC-0011-25-SCREEN（種類を渡さなければ断る。画面の口が呼ぶ同期の一覧の側）
func TestAC_0011_25_KindRequired(t *testing.T) {
	s, _, _ := newFolderService()
	_, err := s.AddItem("skills", "")
	refused(t, "種類を渡さずに足す", err, "ファイルかフォルダーかを選んで")
	if len(names(t, s)) != 0 {
		t.Fatal("足されました")
	}
}

// AC-0012-06-FORM・AC-0012-07-TRIM（断ったら、何も変わらない）
func TestAC_0012_06_07_FormAndTrim(t *testing.T) {
	s, fs, _ := newFolderService()
	addFolder(t, s, "skills")
	for _, p := range []string{"", "  ", "/projects/", "a//b", "./a", "../a", "!a", `a\b`, "a\nb", "[ab].md", "{a,b}.md", "a**b", "***"} {
		_, err := s.AddExcludes("skills", "*.ok", p)
		refused(t, "除外 "+p, err)
	}
	t.Logf("実際: 除外の記載=%d", excludeCount(fs))
	if excludeCount(fs) != 0 {
		t.Fatal("断ったのに記載が作られました")
	}
	_, err := s.AddExcludes("skills", "*.log")
	must(t, err)
	_, err = s.AddExcludes("skills", " *.log ")
	must(t, err)
	t.Logf("実際: 除外の記載=%d、除外=%q", excludeCount(fs), view(t, s, "skills").Excludes)
	if excludeCount(fs) != 1 {
		t.Fatal("同じ指定で記載が増えました")
	}
}

// AC-0012-09-WITH-ITEM-FAIL
func TestAC_0012_09_WithItemFail(t *testing.T) {
	s, fs, _ := newFolderService()
	fs.full = true
	_, err := s.AddItem("skills", domain.FolderItem, "*.key")
	fs.full = false
	refused(t, "除外を書けないときに足す", err, "項目を足していません")
	if len(names(t, s)) != 0 {
		t.Fatal("一覧に出ました")
	}
}

// AC-0012-10-EXISTING・AC-0012-32-ONLY-FOLDER
func TestAC_0012_10_32_WrongTarget(t *testing.T) {
	s, fs, _ := newFolderService()
	addFolder(t, s, "skills")
	_, err := s.Add("a")
	must(t, err)
	_, err = s.AddItem("skills", domain.FolderItem, "*.key")
	refused(t, "一覧にある項目を除外と一緒に足す", err, "item exclude skills")
	_, err = s.AddItem("c", domain.FileItem, "*.key")
	refused(t, "ファイルの項目を除外と一緒に足す", err, "フォルダーの項目にだけ")
	_, err = s.AddExcludes("a", "*.key")
	refused(t, "ファイルの項目に除外を足す", err, "ファイルの項目です")
	_, err = s.AddExcludes("b", "*.key")
	refused(t, "一覧に無い名前に除外を足す", err, "一覧にありません")
	if excludeCount(fs) != 0 {
		t.Fatal("除外の記載が作られました")
	}
}

// AC-0012-26-INHERIT（引き継いだ指定が示される）
func TestAC_0012_26_Inherit(t *testing.T) {
	s, _, _ := newFolderService()
	addFolder(t, s, "skills", "*.key")
	_, err := s.Remove("skills")
	must(t, err)
	a := addFolder(t, s, "skills")
	t.Logf("実際: 引き継いだ指定=%q、除外=%q", a.Inherited, a.Excludes)
	if !slices.Equal(a.Inherited, []domain.ExcludePattern{"*.key"}) || !slices.Equal(a.Excludes, a.Inherited) {
		t.Fatal("前の除外が引き継がれません")
	}
}

// AC-0012-28-BAD-FIX・AC-0012-29-DISCARD・AC-0012-35-BAD-TOLD（この PC での止め方・知らせ方・直し方）
func TestAC_0012_28_29_35_Bad(t *testing.T) {
	file := domain.ExcludePattern("*.log").FileName()
	fixes := map[string]func(*application.Service) error{
		"足し直す": func(s *application.Service) error { _, err := s.AddExcludes("skills", "*.log"); return err },
		"外す":   func(s *application.Service) error { _, err := s.RemoveExcludes("skills", "*.log"); return err },
		"捨てる":  func(s *application.Service) error { _, err := s.DiscardExclude("skills", file); return err },
	}
	want := map[string][]domain.ExcludePattern{"足し直す": {"*.key", "*.log"}, "外す": {"*.key"}, "捨てる": {"*.key"}}
	for what, fix := range fixes {
		s, fs, nt := newFolderService()
		addFolder(t, s, "skills", "*.log", "*.key")
		fs.files[path.Join(exDir, "skills", file)] = []byte("壊れた")
		for i := 0; i < 3; i++ {
			_, _, err := s.Reload()
			must(t, err)
		}
		t.Logf("実際: 置き場所の無い間：通知=%d、誤りの印=%v", len(nt.n), s.HasBadEntry())
		if len(nt.n) != 0 || s.HasBadEntry() {
			t.Fatal("置き場所の無い項目の、除外の誤りを知らせました")
		}
		_, err := s.SetLocation("skills", "/home/u/skills")
		must(t, err)
		for i := 0; i < 3; i++ {
			_, _, err := s.Reload()
			must(t, err)
		}
		items, problems, _ := s.Reload()
		it := items[0]
		t.Logf("実際: 読めない=%v、渡した除外=%q、読めない記載=%v、通知=%q", it.ExcludesUnreadable, it.Excludes, it.UnreadableExcludes, nt.n)
		if !it.ExcludesUnreadable || len(it.Excludes) != 0 || !slices.Equal(it.UnreadableExcludes, []string{file}) || len(nt.n) != 1 || !s.HasBadEntry() {
			t.Fatal("読めない除外の扱いが違います")
		}
		if len(problems) != 1 || !problems[0].Exclude || !strings.Contains(application.Remedy(problems[0], false), "discard-exclude skills "+file) || problems[0].Fixable() {
			t.Fatalf("直し方が示されません：%+v", problems)
		}
		must(t, fix(s))
		v := view(t, s, "skills")
		t.Logf("実際: %s → 読めない=%v、除外=%q", what, v.ExcludesUnreadable, v.Excludes)
		if v.ExcludesUnreadable || !slices.Equal(v.Excludes, want[what]) {
			t.Fatal("直りません")
		}
	}
	s, _, _ := newFolderService()
	addFolder(t, s, "skills", "*.log")
	_, err := s.DiscardExclude("skills", file)
	refused(t, "読める記載を捨てる", err)
	_, err = s.RemoveExcludes("skills", "*.md")
	refused(t, "指定していない除外を外す", err, "指定されていません")
}

// AC-0012-34-HELD（停止の間は断り、数を尋ねる前の確かめは断らない）
func TestAC_0012_34_Held(t *testing.T) {
	s, fs, _ := newFolderService()
	addFolder(t, s, "skills", "*.log")
	before := string(fs.files[path.Join(exDir, "skills", domain.ExcludePattern("*.log").FileName())])
	s.Refuse = func() error { return errors.New("入れ替え待ちで止めています") }
	_, e1 := s.AddExcludes("skills", "*.key")
	_, e2 := s.RemoveExcludes("skills", "*.log")
	_, e3 := s.DiscardExclude("skills", "x")
	for _, err := range []error{e1, e2, e3} {
		refused(t, "停止中の操作", err, "入れ替え待ち")
	}
	more, err := s.CheckExcludes("skills", "*.key", "*.log")
	t.Logf("実際: 確かめ=%q（誤り=%v）、除外の記載=%d", more, err, excludeCount(fs))
	if err != nil || !slices.Equal(more, []domain.ExcludePattern{"*.key"}) || excludeCount(fs) != 1 || before == "" {
		t.Fatal("停止中の扱いが違います")
	}
}

// REQ-0012-10・INV-0007：同じ誤りは、置き場所を外して指定し直しても、項目を外して足し直しても、直るまでもう知らせない。
func TestExcludeNoticeOnce(t *testing.T) {
	file := domain.ExcludePattern("*.log").FileName()
	s, fs, nt := newFolderService()
	addFolder(t, s, "skills", "*.log")
	reload := func() {
		for range 2 {
			_, _, err := s.Reload()
			must(t, err)
		}
	}
	set := func() { _, err := s.SetLocation("skills", "/home/u/skills"); must(t, err); reload() }
	set()
	fs.files[path.Join(exDir, "skills", file)] = []byte("壊れた")
	reload()
	first := len(nt.n)
	fs.noList = path.Join(exDir, "skills")
	reload()
	closed := len(nt.n) // フォルダーを開けないことを 1 回知らせる
	fs.noList = ""
	reload()
	t.Logf("実際: 開けなくなった=%d、また開けた=%d", closed, len(nt.n))
	if closed != 2 || len(nt.n) != 2 {
		t.Fatal("直っていない誤りを、もう一度知らせました")
	}
	nt.n = nt.n[:1]
	_, err := s.UnsetLocation("skills", "/home/u/skills")
	must(t, err)
	reload()
	set()
	again := len(nt.n)
	_, err = s.Remove("skills")
	must(t, err)
	reload()
	addFolder(t, s, "skills")
	reload()
	back := len(nt.n)
	_, err = s.AddExcludes("skills", "*.log")
	must(t, err)
	reload()
	fs.files[path.Join(exDir, "skills", file)] = []byte("また壊れた")
	reload()
	t.Logf("実際: 通知の数：初め=%d、指定し直した後=%d、足し直した後=%d、直ってまた誤った後=%d", first, again, back, len(nt.n))
	if first != 1 || again != 1 || back != 1 || len(nt.n) != 2 {
		t.Fatal("通知の回数が違います")
	}
}

// POL-0006：種類の合わない置き場所だけの PC では、除外の誤りを状態に出すだけにする。
func TestExcludeQuietOnMismatch(t *testing.T) {
	s, fs, nt := newFolderService()
	_, err := s.Add("skills")
	must(t, err)
	_, err = s.SetLocation("skills", "/home/u/skills")
	must(t, err)
	other, from, _ := newFolderService() // ほかの PC の記載が届いて、フォルダーの項目に替わった
	addFolder(t, other, "skills")
	fs.files[path.Join(dir, "skills")] = from.files[path.Join(dir, "skills")]
	fs.files[path.Join(exDir, "skills", domain.ExcludePattern("*.log").FileName())] = []byte("壊れた")
	_, problems, err := s.Reload()
	must(t, err)
	t.Logf("実際: 誤り=%+v、通知=%d、印=%v", problems, len(nt.n), s.HasBadEntry())
	if len(problems) != 1 || !problems[0].Exclude || len(nt.n) != 0 || s.HasBadEntry() || !strings.Contains(application.Remedy(problems[0], false), "同期している置き場所がありません") {
		t.Fatal("種類の合わない置き場所だけの項目の扱いが違います")
	}
}

// POL-0006・E2E-0012：除外を開けない・書き直せないときは、その項目だけを止め、印を出す。
func TestExcludeFolderTrouble(t *testing.T) {
	s, fs, _ := newFolderService()
	addFolder(t, s, "skills", "*.log")
	_, err := s.SetLocation("skills", "/home/u/skills")
	must(t, err)
	_, err = s.Add("b")
	must(t, err)
	fs.noList = path.Join(exDir, "skills")
	items, problems, err := s.Reload()
	t.Logf("実際: 開けない：項目=%d、誤り=%+v、印=%v、%v", len(items), problems, s.HasBadEntry(), err)
	if err != nil || len(items) != 2 || len(problems) != 1 || !s.HasBadEntry() {
		t.Fatal("ほかの項目まで止まるか、印が出ません")
	}
	for _, it := range items {
		if it.Name == "skills" && (!it.ExcludesUnreadable || len(it.Excludes) != 0) {
			t.Fatal("除外を読めないのに、読めたものとして写しに渡します")
		}
	}
	entry := fs.files[path.Join(dir, "skills")]
	fs.files[path.Join(dir, "skills")] = []byte("こわれた")
	items, problems, err = s.Reload()
	t.Logf("実際: 記載も壊れた：項目=%d、誤り=%+v、%v", len(items), problems, err)
	if err != nil || len(items) != 2 || len(problems) != 1 || problems[0].Hint != domain.FolderItem {
		t.Fatal("記載も壊れると、ほかの項目まで止まります")
	}
	fs.files[path.Join(dir, "skills")] = entry
	_, err = s.Remove("skills")
	t.Logf("実際: 開けないまま外す=%v", err)
	must(t, err)
	fs.noList = ""
	addFolder(t, s, "skills")
	f := path.Join(exDir, "skills", domain.ExcludePattern("*.log").FileName())
	fs.files[f] = append(fs.files[f], '\n', '\n')
	fs.full = true
	_, problems, err = s.Reload()
	t.Logf("実際: 書き直せない：誤り=%+v、印=%v、%v", problems, s.HasBadEntry(), err)
	if err != nil || len(problems) != 1 || problems[0].Kind != application.NotRewritten || !s.HasBadEntry() {
		t.Fatal("印が出ません")
	}
}

// INV-0009：読めない記載の案内は、フォルダーと分かっていれば --folder を付ける。
func TestAgainKeepsFolder(t *testing.T) {
	s, fs, _ := newFolderService()
	addFolder(t, s, "skills")
	_, _, err := s.Reload()
	must(t, err)
	fs.unreadable[path.Join(dir, "skills")] = true
	_, problems, err := s.Reload()
	must(t, err)
	cli, tray := application.Remedy(problems[0], false), application.Remedy(problems[0], true)
	t.Logf("実際: 端末=%q、画面=%q", cli, tray)
	if !strings.Contains(cli, "item add --folder skills") || !strings.Contains(tray, "フォルダーとして足し直して") {
		t.Fatal("案内どおりにすると、ファイルの項目になります")
	}
}

// REQ-0012-02：断るときに示す書き方は、断った指定が指していたものに当たる。
func TestLeadingSlashAdvice(t *testing.T) {
	for p, want := range map[string]string{"/secret.key": "secret.key", "/x/a.md": "x/a.md"} {
		_, err := domain.NewExcludePattern(p)
		refused(t, p, err, "「"+want+"」")
		q, err := domain.NewExcludePattern(want)
		must(t, err)
		if hit := domain.NewExcludeSet([]domain.ExcludePattern{q}).Match(want, false); !hit {
			t.Fatalf("案内した %s が %s に当たりません", q, want)
		}
	}
	_, err := domain.NewExcludePattern("/projects/")
	refused(t, "/projects/", err, "projects/**", "「projects/」")
	_, err = domain.NewExcludePattern("/x/cache/")
	refused(t, "/x/cache/", err, "「x/cache/**」", "「**/x/cache/」")
	q, err := domain.NewExcludePattern("**/x/cache/")
	must(t, err)
	set := domain.NewExcludeSet([]domain.ExcludePattern{q})
	top, deep := set.Match("x/cache/a", false), set.Match("y/x/cache/a", false)
	t.Logf("実際: 案内した **/x/cache/ が当たる：いちばん上=%v、深いところ=%v", top, deep)
	if !top || !deep {
		t.Fatal("案内した指定が、どの深さにも当たりません")
	}
}

// INV-0009・REQ-0011-14：フォルダーの書き方で外された項目の、ファイルの置き場所には、断られる足し直しを案内しない。
func TestRemovedAsFolder(t *testing.T) {
	s, fs, _ := newService()
	_, err := s.Add("a")
	must(t, err)
	_, err = s.SetLocation("a", "/w/a")
	must(t, err)
	other, from, _ := newFolderService()
	addFolder(t, other, "a")
	_, err = other.Remove("a")
	must(t, err)
	fs.files[path.Join(dir, "a")] = from.files[path.Join(dir, "a")]
	_, _, err = s.Reload()
	must(t, err)
	notes := application.KindNotes(view(t, s, "a"))
	_, again := s.AddItem("a", domain.FileItem)
	t.Logf("実際: 案内=%q、ファイルとして足し直し=%v", notes, again)
	if len(notes) != 1 || strings.Contains(notes[0], "足し直して") || !strings.Contains(notes[0], "指定を外して") || again == nil {
		t.Fatal("断られる操作を案内しています")
	}
}

// INV-0009・REQ-0011-02：前の版の PC が外したフォルダーの項目は、替わったと言わず、足し直せることを示す。
func TestRemovedByOldVersion(t *testing.T) {
	s, fs, _ := newFolderService()
	addFolder(t, s, "skills")
	_, err := s.SetLocation("skills", "/w/skills")
	must(t, err)
	old, from, _ := newService()
	_, err = old.Add("skills")
	must(t, err)
	_, err = old.Remove("skills")
	must(t, err)
	fs.files[path.Join(dir, "skills")] = from.files[path.Join(dir, "skills")]
	_, _, err = s.Reload()
	must(t, err)
	notes := application.KindNotes(view(t, s, "skills"))
	_, again := s.AddItem("skills", domain.FolderItem)
	t.Logf("実際: 案内=%q、足し直し=%v", notes, again)
	if len(notes) != 1 || !strings.Contains(notes[0], "フォルダーの項目として足し直して") || again != nil {
		t.Fatal("案内どおりに足し直せません")
	}
}
