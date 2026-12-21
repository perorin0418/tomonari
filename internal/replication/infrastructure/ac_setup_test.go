package infrastructure_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// AC-0006-04-SETUP
func TestAC_0006_04_SetupConfig(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIAEXAMPLEKEY12345")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secretExampleValue/abc")
	paths := rinfra.Paths{Dir: filepath.Join(t.TempDir(), "tomonari")}
	if err := rinfra.SaveConfig(paths.Config(), rinfra.Config{Bucket: "tomonari-test", Region: "ap-northeast-1"}); err != nil {
		t.Fatal(err)
	}
	cfg, ok, err := rinfra.LoadConfig(paths.Config())
	b, _ := os.ReadFile(paths.Config())
	w := rinfra.NewWorld()
	w.AddDevice("desk", "P1")
	inFile := strings.Contains(string(b), "AKIAEXAMPLEKEY12345") || strings.Contains(string(b), "secretExampleValue")
	inVault := w.VaultHasPlain("AKIAEXAMPLEKEY12345") || w.VaultHasPlain("secretExampleValue")
	t.Logf("実際: 設定=%+v（読めた=%v、誤り=%v）、設定ファイルに認証情報=%v、保管庫に認証情報=%v", cfg, ok, err, inFile, inVault)
	if !ok || cfg.Bucket != "tomonari-test" || cfg.Region != "ap-northeast-1" || inFile || inVault {
		t.Fatal("設定が残らないか、認証情報が書かれました")
	}
}
