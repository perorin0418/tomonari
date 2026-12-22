package infrastructure

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 書き方だけを直すとき、本物のファイルでも更新時刻が変わらないことを確かめる（INV-0008）。
func TestRewriteKeepsModTime(t *testing.T) {
	dir := EntryDir{Dir: t.TempDir()}
	p := filepath.Join(dir.Dir, "a")
	if err := dir.Write("a", []byte("old")); err != nil {
		t.Fatal(err)
	}
	mod := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	if err := os.Chtimes(p, mod, mod); err != nil {
		t.Fatal(err)
	}
	if err := dir.Rewrite("a", []byte("new")); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	fi, _ := os.Stat(p)
	t.Logf("実際: 中身=%q、更新時刻=%s", b, fi.ModTime().UTC())
	if string(b) != "new" || !fi.ModTime().Equal(mod) {
		t.Fatal("中身か更新時刻が違います")
	}
}
