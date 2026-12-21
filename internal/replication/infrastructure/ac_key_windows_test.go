//go:build windows

package infrastructure

import (
	"path/filepath"
	"testing"
)

// AC-0005-08-KEY-PRIVATE-WIN
func TestAC_0005_08_KeyPrivateWin(t *testing.T) {
	ks := KeyStore{Keyring: nil, FilePath: filepath.Join(t.TempDir(), "tomonari", "key")}
	if err := ks.Save([]byte("0123456789abcdef0123456789abcdef")); err != nil {
		t.Fatal(err)
	}
	ok, sd, err := fileACLOwnerOnly(ks.FilePath)
	t.Logf("実際: ACL=%s、その利用者だけ=%v、誤り=%v", sd, ok, err)
	if err != nil || !ok {
		t.Fatal("鍵のファイルの ACL が、その利用者だけになっていません")
	}
}
