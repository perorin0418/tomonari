package infrastructure

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/perorin0418/tomonari/internal/syncset/domain"
)

// AC-0001-06-SAME-FILE（親フォルダーがリンクで、ファイルがまだ届いていなくても、同じ実ファイルだと分かる）
func TestAC_0001_06_RealPathBeforeArrival(t *testing.T) {
	home := t.TempDir()
	real := filepath.Join(home, "dotfiles", "claude")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, ".claude")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("この PC ではリンクを作れません：", err)
	}
	f := RealPath
	for _, rest := range []string{"CLAUDE.md", filepath.Join("new", "deep.md")} {
		a, b := f(filepath.Join(link, rest)), f(filepath.Join(real, rest))
		t.Logf("実際: リンクから=%s、実体から=%s", a, b)
		if a != b {
			t.Fatal("同じファイルになる置き場所を、別のものとして扱いました")
		}
	}
}

// AC-0001-15-BAD-ENTRY-UNREADABLE（記載の場所にファイルでないものがあれば、黙って飛ばさず、読めない記載として返す）
func TestAC_0001_15_EntryIsDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "a"), 0o700); err != nil {
		t.Fatal(err)
	}
	got, err := EntryDir{Dir: dir}.List()
	data, ok := got["a"]
	t.Logf("実際: 記載=%v、誤り=%v", got, err)
	if err != nil || !ok || data != nil {
		t.Fatal("ファイルでない記載が、一覧から黙って消えました")
	}
}

// AC-0011-24-OLD-LOCATION（前の版の置き場所はファイルの種類。フォルダーの置き場所は別のファイルに書き、前の版が読む形を変えない）
func TestAC_0011_24_OldLocation(t *testing.T) {
	dir := t.TempDir()
	lf := LocationFile{Path: filepath.Join(dir, "locations.json"), Folders: filepath.Join(dir, "folder-locations.json")}
	old := []byte("{\n  \"a\": [\n    \"/w/D\"\n  ]\n}")
	if err := os.WriteFile(lf.Path, old, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := lf.Load()
	if err != nil {
		t.Fatal(err)
	}
	kind := d.KindOf("a")
	d.Restore("skills", "/w/skills", domain.FolderItem)
	if err := lf.Save(d); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(lf.Path)
	again, err := lf.Load()
	t.Logf("実際: 前の版の置き場所の種類=%s、前の版のファイルが同じ=%v、読み戻した種類=%s（誤り=%v）", kind, string(after) == string(old), again.KindOf("skills"), err)
	if kind != domain.FileItem || string(after) != string(old) || again.KindOf("skills") != domain.FolderItem {
		t.Fatal("置き場所の種類の覚え方が違います")
	}
}
