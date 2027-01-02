package application_test

import (
	"errors"
	"path"
	"sort"
	"strings"
	"testing"

	"github.com/perorin0418/tomonari/internal/syncset/application"
	"github.com/perorin0418/tomonari/internal/syncset/domain"
	"github.com/perorin0418/tomonari/internal/syncset/infrastructure"
)

type memFS struct {
	files      map[string][]byte
	unreadable map[string]bool
	full       bool   // 書けない
	noList     string // 開けないフォルダー
}

func (m *memFS) List(dir string) ([]string, error) {
	if dir == m.noList {
		return nil, errors.New("permission denied")
	}
	var out []string
	for p := range m.files {
		if path.Dir(p) == dir {
			out = append(out, path.Base(p))
		}
	}
	sort.Strings(out)
	return out, nil
}
func (m *memFS) Read(p string) ([]byte, error) {
	if m.unreadable[p] {
		return nil, errors.New("permission denied")
	}
	return m.files[p], nil
}
func (m *memFS) Write(p string, b []byte) error {
	if m.full {
		return errors.New("no space left on device")
	}
	m.files[p] = append([]byte(nil), b...)
	return nil
}

func (m *memFS) Rewrite(p string, b []byte) error { return m.Write(p, b) }

// CanRewrite は、書かずに確かめる口です（空き容量が無ければ書けないと答える）。
func (m *memFS) CanRewrite(string) error {
	if m.full {
		return errors.New("no space left on device")
	}
	return nil
}

type notes struct{ n []string }

func (n *notes) Notify(title, body string) error { n.n = append(n.n, body); return nil }

const dir = "/entries"

func newService() (*application.Service, *memFS, *notes) {
	fs := &memFS{files: map[string][]byte{}, unreadable: map[string]bool{}}
	nt := &notes{}
	return &application.Service{
		Entries:   infrastructure.DirStore{FS: fs, Dir: dir},
		Locations: &infrastructure.MemoryLocations{},
		Notifier:  nt,
		Memory:    &infrastructure.MemoryNotified{},
	}, fs, nt
}

func names(t *testing.T, s *application.Service) []string {
	t.Helper()
	items, _, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, it := range items {
		out = append(out, string(it.Name))
	}
	return out
}

// AC-0001-02-NAME-OK
func TestAC_0001_02_NameOK(t *testing.T) {
	s, _, _ := newService()
	_, err := s.Add("Claude_settings.v2-json")
	got := names(t, s)
	t.Logf("実際: 誤り=%v、一覧=%v", err, got)
	if err != nil || len(got) != 1 || got[0] != "Claude_settings.v2-json" {
		t.Fatal("足されません")
	}
}

// AC-0001-29-NAME-CASE
func TestAC_0001_29_NameCase(t *testing.T) {
	s, fs, _ := newService()
	if _, err := s.Add("claude-md"); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("a", 100)
	_, e1 := s.Add("Claude-md")
	_, e2 := s.Add(long)
	got := names(t, s)
	// Windows の大文字と小文字を区別しないファイルシステムで、記載のファイル名がぶつからないか。
	folded := map[string]int{}
	for p := range fs.files {
		folded[strings.ToLower(path.Base(p))]++
	}
	collide := false
	for _, n := range folded {
		if n > 1 {
			collide = true
		}
	}
	t.Logf("実際: 誤り=%v/%v、一覧=%d 件（claude-md と Claude-md を含む）、記載のファイル名=%v、大文字小文字を区別しないときのぶつかり=%v", e1, e2, len(got), keys(fs.files), collide)
	if e1 != nil || e2 != nil || len(got) != 3 || collide {
		t.Fatal("別の項目として並ばないか、ファイル名がぶつかります")
	}
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, path.Base(k))
	}
	sort.Strings(out)
	return out
}

// AC-0001-03-NAME-NG
func TestAC_0001_03_NameNG(t *testing.T) {
	s, _, _ := newService()
	for _, n := range []string{"設定", "a b", "a/b", "", strings.Repeat("x", 101)} {
		_, err := s.Add(n)
		t.Logf("実際: 名前=%q の誤り=%v", n, err)
		if !errors.Is(err, domain.ErrBadName) || !strings.Contains(err.Error(), "英数字・-・_・. だけの 1〜100 文字") {
			t.Fatalf("%q が足されました", n)
		}
	}
	got := names(t, s)
	t.Logf("実際: 一覧=%v", got)
	if len(got) != 0 {
		t.Fatal("一覧が空ではありません")
	}
}

// AC-0001-06-SAME-FILE
func TestAC_0001_06_SameFile(t *testing.T) {
	s, _, _ := newService()
	s.Platform = domain.Windows
	_, _ = s.Add("a")
	_, _ = s.Add("b")
	if _, err := s.SetLocation("a", `C:\Users\u\.claude\CLAUDE.md`); err != nil {
		t.Fatal(err)
	}
	_, err := s.SetLocation("b", "c:/Users/U/.claude/claude.md")
	t.Logf("実際: 誤り=%v", err)
	if err == nil || !strings.Contains(err.Error(), "項目 a と同じファイル") {
		t.Fatal("同じファイルとして拒まれません")
	}
}

// AC-0001-22-SAME-FILE-IN-ITEM
func TestAC_0001_22_SameFileInItem(t *testing.T) {
	s, _, _ := newService()
	_, _ = s.Add("a")
	_, _ = s.SetLocation("a", "/home/u/.claude/CLAUDE.md")
	_, err := s.SetLocation("a", "/home/u/.claude/CLAUDE.md")
	t.Logf("実際: 誤り=%v", err)
	if err == nil || !strings.Contains(err.Error(), "すでに指定してあります") {
		t.Fatal("すでに指定してあることが示されません")
	}
}

// AC-0001-20-RELATIVE
func TestAC_0001_20_Relative(t *testing.T) {
	s, _, _ := newService()
	_, _ = s.Add("a")
	_, err := s.SetLocation("a", ".claude/CLAUDE.md")
	t.Logf("実際: 誤り=%v", err)
	if err == nil || !strings.Contains(err.Error(), "絶対パスで指定") {
		t.Fatal("絶対パスで指定するよう示されません")
	}
}

// AC-0001-24-RELIST
func TestAC_0001_24_Relist(t *testing.T) {
	s, fs, _ := newService()
	_, _ = s.Add("a")
	_, _ = s.Remove("a")
	ev, err := s.Add("a")
	first := string(fs.files[path.Join(dir, "a")])
	_, err2 := s.Add("a")
	second := string(fs.files[path.Join(dir, "a")])
	t.Logf("実際: 1 回目の状態=%s（誤り=%v）、2 回目の誤り=%v、記載が変わらない=%v", ev.State, err, err2, first == second)
	if err != nil || err2 != nil || ev.State != domain.Listed || first != second {
		t.Fatal("外した項目が戻らないか、2 回目で記載が変わります")
	}
}

// AC-0001-17-BAD-ENTRY-ONCE（この PC の通知の回数）
func TestAC_0001_17_BadEntryOnce(t *testing.T) {
	s, fs, nt := newService()
	_, _ = s.Add("a")
	fs.files[path.Join(dir, "a")] = []byte("tomonari-entry 1\nname b\nremoved false\n")
	_, _, _ = s.Reload()
	first := len(nt.n)
	for i := 0; i < 3; i++ {
		_, _, _ = s.Reload()
	}
	afterThree := len(nt.n)
	_, _ = s.Add("a") // 直す
	_, _, _ = s.Reload()
	fs.files[path.Join(dir, "a")] = []byte("tomonari-entry 1\nname b\nremoved false\n") // 前と同じ誤り
	_, _, _ = s.Reload()
	t.Logf("実際: 誤った直後の通知=%d、突き合わせ 3 回後=%d、直して再び誤った後=%d", first, afterThree, len(nt.n))
	if first != 1 || afterThree != 1 || len(nt.n) != 2 {
		t.Fatal("通知の回数が違います")
	}
}

// AC-0001-15-BAD-ENTRY-UNREADABLE（この PC の通知と状態の表示）
func TestAC_0001_15_BadEntryUnreadable(t *testing.T) {
	s, fs, nt := newService()
	_, _ = s.Add("a")
	fs.files[path.Join(dir, "a")] = []byte{0xff, 0xfe, 0x00}
	_, problems, _ := s.List()
	t.Logf("実際: 通知=%d、状態の表示=%+v", len(nt.n), problems)
	if len(nt.n) != 1 || len(problems) != 1 || problems[0].Item != "a" || !strings.Contains(problems[0].Reason, "記載が読めない") {
		t.Fatal("記載が読めないことが示されません")
	}
}

// AC-0001-16-BAD-ENTRY-NAME（この PC の通知と状態の表示）
func TestAC_0001_16_BadEntryName(t *testing.T) {
	s, fs, nt := newService()
	fs.files[path.Join(dir, "a b")] = domain.ItemEntry{Name: "a"}.Encode()
	items, problems, _ := s.List()
	t.Logf("実際: 項目=%v、通知=%d、状態の表示=%+v", items, len(nt.n), problems)
	if len(items) != 0 || len(nt.n) != 1 || len(problems) != 1 || problems[0].FileName != "a b" || !strings.Contains(problems[0].Reason, "名前の決まりに合わない") {
		t.Fatal("名前の決まりに合わないことが示されません")
	}
}

// AC-0001-19-REMOVE-INVALID（この PC での書き直し）
func TestAC_0001_19_RemoveInvalid(t *testing.T) {
	s, fs, _ := newService()
	_, _ = s.Add("a")
	fs.files[path.Join(dir, "a")] = []byte("壊れた")
	ev, err := s.Remove("a")
	got := string(fs.files[path.Join(dir, "a")])
	t.Logf("実際: 状態=%s、誤り=%v、記載=%q", ev.State, err, got)
	if err != nil || ev.State != domain.Removed || got != string(domain.ItemEntry{Name: "a", Removed: true}.Encode()) {
		t.Fatal("外した印を付けた正しい中身に書き直されません")
	}
}

// AC-0001-06-SAME-FILE（シンボリックリンクで同じ実ファイルを指す置き場所）
func TestAC_0001_06_SameRealFile(t *testing.T) {
	s, _, _ := newService()
	s.RealPath = func(p string) string {
		if p == "/home/u/dotfiles/CLAUDE.md" {
			return "/home/u/.claude/CLAUDE.md" // リンクの先
		}
		return p
	}
	_, _ = s.Add("a")
	_, _ = s.Add("b")
	_, _ = s.SetLocation("a", "/home/u/.claude/CLAUDE.md")
	_, err := s.SetLocation("b", "/home/u/dotfiles/CLAUDE.md")
	t.Logf("実際: 誤り=%v", err)
	if err == nil || !strings.Contains(err.Error(), "項目 a と同じファイル") {
		t.Fatal("リンクで同じ実ファイルを指す置き場所が受け付けられました")
	}
}

// AC-0001-29-NAME-CASE（末尾が . の名前・予約名・_ で始まる名前の記載のファイル名）
func TestAC_0001_29_FileNameEdges(t *testing.T) {
	names := []domain.ItemName{"a.", ".", "..", "con", "Con", "_x", "x_", "A", "a"}
	seen := map[string]domain.ItemName{}
	for _, n := range names {
		f := domain.EncodeFileName(n)
		back, err := domain.DecodeFileName(f)
		folded := strings.ToLower(f)
		t.Logf("実際: 名前=%q → ファイル名=%q → 戻した名前=%q（誤り=%v）、末尾が .=%v", n, f, back, err, strings.HasSuffix(f, "."))
		if err != nil || back != n || strings.HasSuffix(f, ".") {
			t.Fatalf("%q のファイル名が戻せないか、末尾が . です", n)
		}
		if other, dup := seen[folded]; dup {
			t.Fatalf("%q と %q のファイル名が、大文字小文字を区別しないとぶつかります", n, other)
		}
		seen[folded] = n
	}
}

// AC-0001-20-RELATIVE（その PC の OS で絶対パスにならない形も受け付けない）
func TestAC_0001_20_RelativeOnPlatform(t *testing.T) {
	cases := []struct {
		on   domain.Platform
		path string
		ok   bool
	}{
		{domain.Linux, `C:\Users\u\x`, false},
		{domain.Linux, "/home/u/x", true},
		{domain.Windows, "/home/u/x", false},
		{domain.Windows, `C:\Users\u\x`, true},
	}
	for _, c := range cases {
		s, _, _ := newService()
		s.Platform = c.on
		_, _ = s.Add("a")
		_, err := s.SetLocation("a", c.path)
		t.Logf("実際: %s で %q → 誤り=%v", c.on, c.path, err)
		if (err == nil) != c.ok {
			t.Fatalf("%s で %q の受け付けが違います", c.on, c.path)
		}
	}
	// Linux では /mnt の下も大文字と小文字を区別する。
	s, _, _ := newService()
	s.Platform = domain.Linux
	_, _ = s.Add("a")
	_, _ = s.Add("b")
	_, _ = s.SetLocation("a", "/mnt/c/Data/x")
	_, err := s.SetLocation("b", "/mnt/c/data/x")
	t.Logf("実際: Linux で /mnt/c/Data/x と /mnt/c/data/x → 誤り=%v", err)
	if err != nil {
		t.Fatal("Linux で大文字と小文字だけが違うファイルを同じとみなしました")
	}
	// 同じ項目に大文字と小文字だけが違う置き場所を 2 つ持ち、片方だけを外す。
	s2, _, _ := newService()
	s2.Platform = domain.Linux
	_, _ = s2.Add("a")
	_, _ = s2.SetLocation("a", "/mnt/c/Data/x")
	_, _ = s2.SetLocation("a", "/mnt/c/data/x")
	_, uerr := s2.UnsetLocation("a", "/mnt/c/data/x")
	items, _, _ := s2.List()
	t.Logf("実際: Linux で片方を外す→誤り=%v、残った置き場所=%v", uerr, items[0].Locations)
	if uerr != nil || len(items[0].Locations) != 1 || items[0].Locations[0] != "/mnt/c/Data/x" {
		t.Fatal("Linux で置き場所を外すと、大文字と小文字だけが違う置き場所まで外れました")
	}
}

// AC-0001-15-BAD-ENTRY-UNREADABLE（読めない記載が 1 つあっても、ほかの項目は使い続ける）
func TestAC_0001_15_UnreadableFileKeepsOthers(t *testing.T) {
	s, fs, _ := newService()
	_, _ = s.Add("a")
	_, _ = s.Add("b")
	fs.unreadable[path.Join(dir, "a")] = true
	items, problems, err := s.List()
	t.Logf("実際: 誤り=%v、一覧=%+v、状態の表示=%+v", err, items, problems)
	if err != nil || len(items) != 2 || items[1].State != domain.Listed || len(problems) != 1 || problems[0].Item != "a" {
		t.Fatal("読めない記載のせいで、ほかの項目が止まりました")
	}
}

// AC-0001-16-BAD-ENTRY-NAME（直し方の案内）
func TestAC_0001_16_BadNameRemedy(t *testing.T) {
	p := application.Problem{FileName: "a b", Kind: application.BadFileName}
	r := application.Remedy(p, false) + application.Remedy(p, true)
	t.Logf("実際: 案内=%q", r)
	if strings.Contains(r, "item add") || !strings.Contains(r, "a b") {
		t.Fatal("ファイル名が決まりに合わない記載に、効かない直し方を案内しました")
	}
}

// INV-0008（決まった書き方でない正しい記載は、中身を変えずに決まった書き方へ書き直し、通知しない）
func TestRewriteCanonical(t *testing.T) {
	for _, removed := range []bool{false, true} {
		s, fs, nt := newService()
		want := string(domain.ItemEntry{Name: "a", Removed: domain.RemovedMark(removed)}.Encode())
		fs.files[path.Join(dir, "a")] = []byte(strings.ReplaceAll(want, "\n", "\r\n"))
		items, problems, err := s.Reload()
		got := string(fs.files[path.Join(dir, "a")])
		t.Logf("実際: 外した印=%v → 記載=%q、状態=%+v、誤り=%v・%v、通知=%d", removed, got, items, problems, err, len(nt.n))
		if err != nil || got != want || len(problems) != 0 || len(nt.n) != 0 || len(items) != 1 || (items[0].State == domain.Removed) != removed {
			t.Fatal("決まった書き方に書き直されません")
		}
	}
}

// INV-0008（書き直せないときは、記載の誤りとは別の案内を出す。外した項目を足し直させない）
func TestRewriteFails(t *testing.T) {
	s, fs, _ := newService()
	fs.files[path.Join(dir, "a")] = []byte(strings.ReplaceAll(string(domain.ItemEntry{Name: "a", Removed: true}.Encode()), "\n", "\r\n"))
	fs.full = true
	_, problems, err := s.Reload()
	if err != nil || len(problems) != 1 {
		t.Fatalf("誤り=%v、状態の表示=%+v", err, problems)
	}
	r := application.Remedy(problems[0], false) + application.Remedy(problems[0], true)
	t.Logf("実際: 理由=%q、案内=%q", problems[0].Reason, r)
	if strings.Contains(r, "item add") || !strings.Contains(r, "書き込めるように") {
		t.Fatal("外した項目を足し直す案内を出しました")
	}
}

type brokenMemory struct{}

func (brokenMemory) Notified() (map[string]string, error) { return map[string]string{}, nil }
func (brokenMemory) SetNotified(map[string]string) error {
	return errors.New("no space left on device")
}

// INV-0007・E2E-0012（通知の覚えを書けなくても、通知は 1 回だけで、ほかの項目は使い続ける）
func TestNotifyOnceWithoutMemory(t *testing.T) {
	s, fs, nt := newService()
	s.Memory = brokenMemory{}
	_, _ = s.Add("b")
	fs.files[path.Join(dir, "a")] = []byte(strings.ReplaceAll(string(domain.ItemEntry{Name: "a"}.Encode()), "\n", "\r\n"))
	fs.full = true
	var items []domain.SyncItem
	var err error
	for i := 0; i < 3; i++ {
		if items, _, err = s.Reload(); err != nil {
			break
		}
	}
	t.Logf("実際: 誤り=%v、項目=%+v、通知=%q", err, items, nt.n)
	if err != nil || len(items) != 2 || items[1].State != domain.Listed || len(nt.n) != 1 {
		t.Fatal("ほかの項目が止まったか、何度も通知しました")
	}
}
