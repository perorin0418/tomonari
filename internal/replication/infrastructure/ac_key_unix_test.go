//go:build !windows

package infrastructure_test

import (
	"os"
	"path/filepath"
	"testing"

	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// AC-0005-07-KEY-PRIVATE
func TestAC_0005_07_KeyPrivate(t *testing.T) {
	dir := t.TempDir()
	ks := rinfra.KeyStore{Keyring: nil, FilePath: filepath.Join(dir, "tomonari", "key")}
	if err := ks.Save([]byte("0123456789abcdef0123456789abcdef")); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(ks.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := ks.Load()
	t.Logf("実際: 鍵のファイルの権限=%o、読み戻せた=%v", fi.Mode().Perm(), len(got) == 32)
	if fi.Mode().Perm() != 0o600 {
		t.Fatal("鍵のファイルの権限が 0600 ではありません")
	}
}
