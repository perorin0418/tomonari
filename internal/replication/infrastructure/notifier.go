package infrastructure

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// DesktopNotifier は、OS のデスクトップ通知を頼みます。
// Linux は notify-send、Windows は PowerShell のトーストを使います。画面に出ることは視野の外です。
type DesktopNotifier struct{}

// Notify は通知を頼みます。頼めなければ、標準エラーに書きます。写しのロックを取ったまま呼ばれるので、命令が終わるのを
// 待ちません（待つと、固まった命令が見回りと求める版の印の確かめを止める。REQ-0007-04）。20 秒たっても終わらなければやめさせます。
func (DesktopNotifier) Notify(title, body string) error {
	_, err := StartNotice(title, body)
	return err
}

// StartNotice は通知を頼み、命令が終わったら閉じる合図を返します（すぐに終わるコマンドが、通知を待つため）。
func StartNotice(title, body string) (done <-chan struct{}, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	end := make(chan struct{})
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
	failed := func() { _, _ = os.Stderr.WriteString(title + "：" + body + "\n") }
	if err := cmd.Start(); err != nil {
		cancel()
		failed()
		close(end)
		return end, nil
	}
	go func() {
		defer close(end)
		defer cancel()
		if err := cmd.Wait(); err != nil {
			failed()
		}
	}()
	return end, nil
}
