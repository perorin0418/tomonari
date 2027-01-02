//go:build linux

package infrastructure_test

import (
	"os"
	"testing"

	"github.com/perorin0418/tomonari/internal/syncset/infrastructure"
)

// AC-0XFB3YT0-12-NO-WAIT（書けないフォルダーは、何も書かずに分かる）
func TestAC_0XFB3YT0_12_CanRewrite(t *testing.T) {
	dir := t.TempDir()
	d := infrastructure.EntryDir{Dir: dir}
	open := d.CanRewrite("b")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	closed := d.CanRewrite("b")
	left, err := os.ReadDir(dir)
	t.Logf("実際: 書ける=%v、書けない=%v、残ったファイル=%d、err=%v", open, closed, len(left), err)
	if open != nil || len(left) != 0 {
		t.Fatal("書けるフォルダーを断ったか、書いています")
	}
	if os.Geteuid() != 0 && closed == nil {
		t.Fatal("書けないフォルダーが分かりません")
	}
}
