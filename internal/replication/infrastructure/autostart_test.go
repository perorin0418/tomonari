package infrastructure_test

import (
	"strings"
	"testing"

	"github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// AC-0006-01-JOIN（加わった直後の停止は常駐が解くので、登録と一緒に常駐をすぐ起動する）
func TestAutostartStartsNow(t *testing.T) {
	var ran []string
	run := func(n string, a ...string) error { ran = append(ran, n+" "+strings.Join(a, " ")); return nil }
	if err := (infrastructure.TaskAutostart{Exe: `C:\t.exe`, Run: run}).Register(); err != nil {
		t.Fatal(err)
	}
	win := len(ran)
	if err := (infrastructure.SystemdAutostart{UnitDir: t.TempDir(), Exe: "/t", Run: run}).Register(); err != nil {
		t.Fatal(err)
	}
	t.Logf("実際: 頼んだ命令=%q", ran)
	if win != 2 || !strings.Contains(ran[1], "/Run /TN tomonari") || !strings.Contains(ran[len(ran)-1], "enable --now") {
		t.Fatal("登録したときに常駐を起動していません")
	}
}
