package infrastructure

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// DesktopNotifier は、OS のデスクトップ通知を頼みます。ぶつかりの解決の部品には依存せず、自分で持ちます（LAW-0034）。
// Linux は notify-send、Windows と WSL は PowerShell のトーストを使います。画面に出ることは視野の外です。
type DesktopNotifier struct{}

// Notify は通知を頼みます。頼めなければ、標準エラーに書きます。
func (DesktopNotifier) Notify(title, body string) error {
	var cmd *exec.Cmd
	switch {
	case runtime.GOOS == "windows" || isWSL():
		ps := "powershell.exe"
		script := `[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] > $null;` +
			`$t = [Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02);` +
			`$x = $t.GetElementsByTagName('text'); $x.Item(0).AppendChild($t.CreateTextNode($env:TOMONARI_TITLE)) > $null; $x.Item(1).AppendChild($t.CreateTextNode($env:TOMONARI_BODY)) > $null;` +
			`[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('tomonari').Show([Windows.UI.Notifications.ToastNotification]::new($t))`
		cmd = exec.Command(ps, "-NoProfile", "-Command", script)
		cmd.Env = append(os.Environ(), "TOMONARI_TITLE="+title, "TOMONARI_BODY="+body, "WSLENV=TOMONARI_TITLE:TOMONARI_BODY")
	default:
		cmd = exec.Command("notify-send", "--app-name=tomonari", title, body)
	}
	if err := cmd.Run(); err != nil {
		_, _ = os.Stderr.WriteString(title + "：" + body + "\n")
	}
	return nil
}

func isWSL() bool {
	b, err := os.ReadFile("/proc/version")
	return err == nil && strings.Contains(strings.ToLower(string(b)), "microsoft")
}
