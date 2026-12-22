package infrastructure

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Runner は、外のコマンドを動かします（試験では差し替える）。
type Runner func(name string, args ...string) error

// ExecRunner は、本物のコマンドを動かします。
func ExecRunner(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s：%v：%s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// SystemdUnitName は、Linux・WSL の systemd のユーザーサービスの名前です。
const SystemdUnitName = "tomonari.service"

// WindowsTaskName は、Windows のログイン時のタスクの名前です。
const WindowsTaskName = "tomonari"

// SystemdAutostart は、systemd のユーザーサービスで、ログイン時に常駐を起動します（REQ-0006-05）。
type SystemdAutostart struct {
	UnitDir string // ~/.config/systemd/user
	Exe     string // tomonari の実行ファイル
	Run     Runner
}

// UnitText は、ユーザーサービスの設定の中身です。
func (s SystemdAutostart) UnitText() string {
	return fmt.Sprintf(`[Unit]
Description=tomonari（設定ファイルの同期の常駐）
After=network-online.target

[Service]
ExecStart=%s daemon
Restart=on-failure
RestartSec=10

[Install]
WantedBy=default.target
`, s.Exe)
}

// Register は、ユーザーサービスを書いて有効にし、すぐに起動します。
func (s SystemdAutostart) Register() error {
	if err := os.MkdirAll(s.UnitDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(s.UnitDir, SystemdUnitName), []byte(s.UnitText()), 0o644); err != nil {
		return err
	}
	if err := s.Run("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	return s.Run("systemctl", "--user", "enable", "--now", SystemdUnitName)
}

// Unregister は、ユーザーサービスを止めて無効にし、設定を消します。
func (s SystemdAutostart) Unregister() error {
	_ = s.Run("systemctl", "--user", "disable", "--now", SystemdUnitName)
	if err := os.Remove(filepath.Join(s.UnitDir, SystemdUnitName)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return s.Run("systemctl", "--user", "daemon-reload")
}

// TaskAutostart は、Windows のログイン時のタスクで常駐を起動します（REQ-0006-05）。
type TaskAutostart struct {
	Exe string
	Run Runner
}

// Register は、ログイン時のタスクを登録し、すぐに起動します（加わった直後は停止していて、常駐が印を確かめるまで解けないため）。
func (t TaskAutostart) Register() error {
	err := t.Run("schtasks", "/Create", "/F", "/SC", "ONLOGON", "/RL", "LIMITED", "/TN", WindowsTaskName, "/TR", fmt.Sprintf(`"%s" daemon`, t.Exe))
	if err != nil {
		return err
	}
	return t.Run("schtasks", "/Run", "/TN", WindowsTaskName)
}

// Unregister は、ログイン時のタスクを消します。
func (t TaskAutostart) Unregister() error {
	return t.Run("schtasks", "/Delete", "/F", "/TN", WindowsTaskName)
}
