package infrastructure

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// Runner は、外のコマンドを動かします（試験では差し替える）。
type Runner func(name string, args ...string) error

// ExecRunner は、本物のコマンドを動かします。
func ExecRunner(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s：%v：%s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// SystemdUnitName は、Linux の systemd のユーザーサービスの名前です。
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

// Register は、ユーザーサービスを書いて有効にします。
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
	return s.Run("systemctl", "--user", "enable", SystemdUnitName)
}

// Start は、登録した常駐をすぐに起動します。
func (s SystemdAutostart) Start() error {
	return s.Run("systemctl", "--user", "start", SystemdUnitName)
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
	Exe  string
	User string // ログインする利用者（空なら、設定を細かく指定しない）
	Run  Runner
}

// XML は、タスクの設定の中身です。schtasks の既定では、電池で動いているときに始まらず、3 日で止められるので、どちらも外します。
func (t TaskAutostart) XML() string {
	esc := func(s string) string {
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <Triggers><LogonTrigger><Enabled>true</Enabled><UserId>` + esc(t.User) + `</UserId></LogonTrigger></Triggers>
  <Principals><Principal id="Author"><UserId>` + esc(t.User) + `</UserId><LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Enabled>true</Enabled>
  </Settings>
  <Actions Context="Author"><Exec><Command>` + esc(t.Exe) + `</Command><Arguments>daemon</Arguments></Exec></Actions>
</Task>
`
}

// Register は、ログイン時のタスクを登録します。
func (t TaskAutostart) Register() error { return t.create() }

// Start は、登録した常駐をすぐに起動します（加わった直後は停止していて、常駐が印を確かめるまで解けないため）。
func (t TaskAutostart) Start() error {
	return t.Run("schtasks", "/Run", "/TN", WindowsTaskName)
}

func (t TaskAutostart) create() error {
	if t.User != "" && t.createXML() == nil {
		return nil
	}
	// 設定を細かく指定した登録ができなければ、既定の設定で登録する。
	return t.Run("schtasks", "/Create", "/F", "/SC", "ONLOGON", "/RL", "LIMITED", "/TN", WindowsTaskName, "/TR", fmt.Sprintf(`"%s" daemon`, t.Exe))
}

func (t TaskAutostart) createXML() error {
	f, err := os.CreateTemp("", "tomonari-task-*.xml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	data := []byte{0xff, 0xfe} // schtasks は UTF-16 のファイルを読む
	for _, u := range utf16.Encode([]rune(t.XML())) {
		data = append(data, byte(u), byte(u>>8))
	}
	_, err = f.Write(data)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return t.Run("schtasks", "/Create", "/F", "/TN", WindowsTaskName, "/XML", f.Name())
}

// Unregister は、ログイン時のタスクを消します。
func (t TaskAutostart) Unregister() error {
	return t.Run("schtasks", "/Delete", "/F", "/TN", WindowsTaskName)
}
