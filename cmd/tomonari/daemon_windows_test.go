package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// 本物の実行ファイルで、まだ設定していない PC でもトレイを兼ねた常駐が残ることと、2 つ目がすぐに終わることを確かめる
// （AC-0010-01・AC-0010-04 を、部品をつないだ形で）。
func TestDaemonOnWindows(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "tomonari.exe")
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	home := filepath.Join(dir, "home")
	daemon := func() (*exec.Cmd, *bytes.Buffer) {
		c, out := exec.Command(exe, "daemon", "--no-auto-update"), &bytes.Buffer{}
		c.Env = append(os.Environ(), "TOMONARI_HOME="+home)
		c.Stdout, c.Stderr = out, out
		return c, out
	}
	first, _ := daemon()
	first.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP} // 終わるよう頼む相手を、これだけにする
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- first.Wait() }()
	defer func() { _ = first.Process.Kill(); <-ended }()
	lock := rinfra.DaemonLock{Path: filepath.Join(home, "daemon.lock")}
	for end := time.Now().Add(20 * time.Second); !lock.Alive(); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("常駐が始まりません")
		}
	}
	second, out := daemon()
	begin := time.Now()
	err := second.Run()
	log, _ := os.ReadFile(filepath.Join(home, "daemon.log"))
	t.Logf("実際: 2 つ目の誤り=%v、終わるまで=%s、表示=%q、ログ=%q", err, time.Since(begin), out, log)
	if err != nil || !strings.Contains(out.String(), "すでに動いています") || !strings.Contains(string(log), "常駐を始めます") {
		t.Error("2 つ目の案内か、ログがありません")
	}
	select {
	case err := <-ended:
		ended <- err
		t.Fatalf("設定していない PC の常駐が終わりました：%v", err)
	case <-time.After(2 * time.Second):
	}

	// 終わるよう頼むと、常駐を終えてから、プロセスも終わる（AC-0010-16）。
	if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(first.Process.Pid)); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("CI で、終わるよう頼めません：", err)
		}
		t.Skip("終わるよう頼めない環境です：", err)
	}
	select {
	case err = <-ended:
		ended <- err
	case <-time.After(30 * time.Second):
		t.Fatal("終わるよう頼んでも、プロセスが終わりません")
	}
	log, _ = os.ReadFile(filepath.Join(home, "daemon.log"))
	t.Logf("実際: 終わり方=%v、ロックが残っている=%v、ログ=%q", err, lock.Alive(), log)
	if err != nil || lock.Alive() || !strings.Contains(string(log), "常駐を終えます") {
		t.Error("きれいに終わっていません")
	}
}
