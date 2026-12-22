package infrastructure_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// AC-0006-01-JOIN（登録と、すぐに起動することは、別々に頼める。INV-0131）
func TestAutostartStartsNow(t *testing.T) {
	var ran []string
	run := func(n string, a ...string) error { ran = append(ran, n+" "+strings.Join(a, " ")); return nil }
	task := infrastructure.TaskAutostart{Exe: `C:\t.exe`, Run: run}
	if err := task.Register(); err != nil {
		t.Fatal(err)
	}
	registered := len(ran)
	if err := task.Start(); err != nil {
		t.Fatal(err)
	}
	win := len(ran)
	// 設定を細かく指定した登録ができないときは、既定の設定で登録する。
	var tried []string
	refuse := func(n string, a ...string) error {
		tried = append(tried, strings.Join(a, " "))
		if strings.Contains(strings.Join(a, " "), "/XML") {
			return errors.New("拒まれた")
		}
		return nil
	}
	if err := (infrastructure.TaskAutostart{Exe: `C:\t.exe`, User: `PC\me`, Run: refuse}).Register(); err != nil || len(tried) != 2 || !strings.Contains(tried[1], "ONLOGON") {
		t.Fatal("既定の設定で登録し直していません：", err, tried)
	}
	unit := infrastructure.SystemdAutostart{UnitDir: t.TempDir(), Exe: "/t", Run: run}
	if err := errors.Join(unit.Register(), unit.Start()); err != nil {
		t.Fatal(err)
	}
	t.Logf("実際: 頼んだ命令=%q", ran)
	if registered != 1 || win != 2 || !strings.Contains(ran[1], "/Run /TN tomonari") || !strings.Contains(ran[len(ran)-1], "start tomonari.service") || !strings.Contains(ran[len(ran)-2], "enable tomonari.service") {
		t.Fatal("登録か起動の命令が違います")
	}
}
