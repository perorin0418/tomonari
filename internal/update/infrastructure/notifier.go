package infrastructure

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// DesktopNotifier は、OS のデスクトップ通知を頼みます。写しの部品には依存せず、自分で持ちます（LAW-0034）。
// Linux は notify-send、Windows は PowerShell のトーストを使います。画面に出ることは視野の外です。
type DesktopNotifier struct{}

// Notify は通知を頼みます。頼めなければ、標準エラーに書きます。
func (DesktopNotifier) Notify(title, body string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second) // 通知の命令が固まっても、待ち続けない
	defer cancel()
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		ps := "powershell.exe"
		script := `[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] > $null;` +
			`$t = [Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02);` +
			`$x = $t.GetElementsByTagName('text'); $x.Item(0).AppendChild($t.CreateTextNode($env:TOMONARI_TITLE)) > $null; $x.Item(1).AppendChild($t.CreateTextNode($env:TOMONARI_BODY)) > $null;` +
			`[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('tomonari').Show([Windows.UI.Notifications.ToastNotification]::new($t))`
		cmd = exec.CommandContext(ctx, ps, "-NoProfile", "-Command", script)
		cmd.Env = append(os.Environ(), "TOMONARI_TITLE="+title, "TOMONARI_BODY="+body)
	default:
		cmd = exec.CommandContext(ctx, "notify-send", "--app-name=tomonari", title, body)
	}
	cmd.WaitDelay = time.Second
	hideWindow(cmd)
	if err := cmd.Run(); err != nil {
		_, _ = os.Stderr.WriteString(title + "：" + body + "\n")
	}
	return nil
}
