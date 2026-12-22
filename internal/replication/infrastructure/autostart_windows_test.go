package infrastructure_test

import (
	"os"
	"os/exec"
	"os/user"
	"strings"
	"testing"

	"github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// AC-0006-06-AUTOSTART（本物の schtasks。利用者の PC の登録を書き換えないよう、GitHub Actions の中だけで動かす）
func TestTaskAutostartOnWindows(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("本物のログイン時のタスクを書き換えるので、GitHub Actions の中だけで動かす")
	}
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	var ran []string
	run := func(n string, a ...string) error {
		ran = append(ran, strings.Join(a, " "))
		if a[0] == "/Run" {
			return nil // 実行ファイルは無いので、動かすところまではしない
		}
		return infrastructure.ExecRunner(n, a...)
	}
	auto := infrastructure.TaskAutostart{Exe: `C:\tomonari-test\tomonari.exe`, User: u.Username, Run: run}
	if err := auto.Register(); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("schtasks", "/Query", "/TN", infrastructure.WindowsTaskName, "/XML").CombinedOutput()
	t.Logf("実際: 頼んだ命令=%q、登録された設定=%s（%v）", ran, out, err)
	text := string(out)
	if err != nil || len(ran) != 2 || !strings.Contains(text, "<DisallowStartIfOnBatteries>false") || !strings.Contains(text, "PT0S") {
		t.Fatal("指定した設定で登録されていません")
	}
	if err := auto.Unregister(); err != nil {
		t.Fatal(err)
	}
}
