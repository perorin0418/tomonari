package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/gofrs/flock"

	"github.com/perorin0418/tomonari/internal/conflict/domain"
	rapp "github.com/perorin0418/tomonari/internal/replication/application"
)

// EngineHost は、写しの公開の口（REL-0002）を、ぶつかりの解決の Host としてつなぎます。
type EngineHost struct{ Engine *rapp.Engine }

// Conflicts は、止めているぶつかりの一覧です。
func (h EngineHost) Conflicts() ([]domain.Conflict, error) { return h.Engine.ConflictList() }

// Resolve は、選んだ結果を写しへ渡します。
func (h EngineHost) Resolve(r domain.Resolution) error { return h.Engine.Resolve(r) }

// ReviewFile は、この PC の ConflictReview を JSON のファイルに覚えます。
// 常駐とコマンドの両方が読み書きするので、ファイルのロックで、読んでから書くまでを 1 つにまとめます（WithLock）。
type ReviewFile struct{ Path string }

// WithLock は、覚えの読み書きの間、ほかのプロセスを待たせます。
func (f ReviewFile) WithLock(fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
		return err
	}
	l := flock.New(f.Path + ".lock")
	if err := l.Lock(); err != nil {
		return err
	}
	defer func() { _ = l.Unlock() }()
	return fn()
}

// Load は覚えを読みます。壊れていたら、空の覚えで続けます（通知が止まらないように。誤りは標準エラーに書く）。
func (f ReviewFile) Load() (map[domain.ConflictId]*domain.ConflictReview, error) {
	out := map[domain.ConflictId]*domain.ConflictReview{}
	b, err := os.ReadFile(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &out); err != nil {
		fmt.Fprintf(os.Stderr, "tomonari: ぶつかりの覚え %s が壊れていたので、空の覚えで続けます：%v\n", f.Path, err)
		return map[domain.ConflictId]*domain.ConflictReview{}, nil
	}
	return out, nil
}

// Save は覚えを書きます。
func (f ReviewFile) Save(m map[domain.ConflictId]*domain.ConflictReview) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
		return err
	}
	tmp := f.Path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, f.Path)
}

// DesktopNotifier は、OS のデスクトップ通知を頼みます。
// Linux は notify-send、Windows と WSL は PowerShell のトーストを使います。画面に出ることは視野の外です。
type DesktopNotifier struct{}

// Notify は通知を頼みます。頼めなければ、標準エラーに書きます。写しのロックを取ったまま呼ばれるので、命令が終わるのを
// 待ちません（待つと、固まった命令が見回りと求める版の印の確かめを止める。REQ-0007-04）。20 秒たっても終わらなければやめさせます。
func (DesktopNotifier) Notify(title, body string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	var cmd *exec.Cmd
	switch {
	case runtime.GOOS == "windows" || isWSL():
		ps := "powershell.exe"
		script := `[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] > $null;` +
			`$t = [Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02);` +
			`$x = $t.GetElementsByTagName('text'); $x.Item(0).AppendChild($t.CreateTextNode($env:TOMONARI_TITLE)) > $null; $x.Item(1).AppendChild($t.CreateTextNode($env:TOMONARI_BODY)) > $null;` +
			`[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('tomonari').Show([Windows.UI.Notifications.ToastNotification]::new($t))`
		cmd = exec.CommandContext(ctx, ps, "-NoProfile", "-Command", script)
		cmd.Env = append(os.Environ(), "TOMONARI_TITLE="+title, "TOMONARI_BODY="+body, "WSLENV=TOMONARI_TITLE:TOMONARI_BODY")
	default:
		cmd = exec.CommandContext(ctx, "notify-send", "--app-name=tomonari", title, body)
	}
	cmd.WaitDelay = time.Second
	failed := func() { _, _ = os.Stderr.WriteString(title + "：" + body + "\n") }
	if err := cmd.Start(); err != nil {
		cancel()
		failed()
		return nil
	}
	go func() {
		defer cancel()
		if err := cmd.Wait(); err != nil {
			failed()
		}
	}()
	return nil
}

func isWSL() bool {
	b, err := os.ReadFile("/proc/version")
	return err == nil && strings.Contains(strings.ToLower(string(b)), "microsoft")
}
