package infrastructure

import (
	"os"
	"path/filepath"
	"strings"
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
	f := RealPath(false)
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

// AC-0001-06-SAME-FILE（WSL から見た Windows のパスでも、まだ無いファイル・無いドライブを同じ場所として扱う）
func TestAC_0001_06_RealPathWSL(t *testing.T) {
	f := RealPath(true)
	for _, drive := range []string{"c", "q"} {
		win := strings.ToUpper(drive) + `:\Users\no-such-user\new.md`
		a := domain.Location(f(win)).CanonicalOn(domain.WSL)
		b := domain.Location(f("/mnt/" + drive + "/Users/no-such-user/new.md")).CanonicalOn(domain.WSL)
		t.Logf("実際: %s → %s、WSL の書き方 → %s", win, a, b)
		if a != b {
			t.Fatal("同じファイルを、別の置き場所として扱いました")
		}
	}
}
