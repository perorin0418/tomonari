package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/update/domain"
)

// TrialTimeout は、試しに動かした実行ファイルが版を答えるまで待つ時間です（INV-0504）。
const TrialTimeout = 10 * time.Second

// Installer は、この PC の実行ファイルを、同じフォルダーの中で名前を付け替えて置き換えます。
type Installer struct {
	Exe     string // 今動いている実行ファイル。動き出したときに求めておく（置き換えた後は、OS が別の名前を答えるため）
	Timeout time.Duration
	Ask     func() error // 常駐の起動し直しを頼む

	unrestored bool // 前の入れ替えを、まだ戻しきれていない
}

func (i *Installer) staged() string {
	// Windows は拡張子が .exe でないと動かせないので、元の拡張子を残す。
	ext := filepath.Ext(i.Exe)
	if ext != ".exe" {
		ext = ""
	}
	return strings.TrimSuffix(i.Exe, ext) + ".new" + ext
}

// Old は、置き換える前の実行ファイルを残す名前です。
func (i *Installer) Old() string { return i.Exe + ".old" }

// Running は、今動いている実行ファイルの SHA-256 です。
func (i *Installer) Running() (domain.ReleaseDigest, error) {
	b, err := os.ReadFile(i.Exe)
	if err != nil {
		return domain.ReleaseDigest{}, err
	}
	return domain.DigestOf(b), nil
}

// Stage は、確かめた実行ファイルを、同じフォルダーに別名で書きます。
func (i *Installer) Stage(bin []byte) error {
	i.Discard()
	f, err := os.OpenFile(i.staged(), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	_, err = f.Write(bin)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		i.Discard()
	}
	return err
}

// Trial は、別名の実行ファイルを試しに動かして、版を答えさせます。
func (i *Installer) Trial() (string, error) {
	limit := i.Timeout
	if limit == 0 {
		limit = TrialTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, i.staged(), "version")
	hideWindow(cmd)
	cmd.WaitDelay = time.Second // 子が出力をつかんだままでも、待ち続けない
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", fmt.Errorf("%s たっても版を答えません", limit)
	}
	return strings.TrimSpace(string(out)), err
}

// Discard は、別名の実行ファイルを消します。
func (i *Installer) Discard() { _ = os.Remove(i.staged()) }

// Swap は、今の実行ファイルを .old にしてから、別名の実行ファイルを元の名前にします。
// 前の入れ替えを戻しきれていなければ、先に戻します（.old が、動いていた最後の実行ファイルかもしれないので、消さない）。
func (i *Installer) Swap() error {
	if _, err := os.Stat(i.Exe); i.unrestored || errors.Is(err, fs.ErrNotExist) {
		if err := i.Rollback(); err != nil {
			return err
		}
	}
	if err := os.Remove(i.Old()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(i.Exe, i.Old()); err != nil {
		return err
	}
	if err := os.Rename(i.staged(), i.Exe); err != nil {
		return errors.Join(err, i.Rollback())
	}
	return nil
}

// Rollback は、新しい実行ファイルを消して、.old を元の名前に戻します。
func (i *Installer) Rollback() error {
	if _, err := os.Stat(i.Old()); err != nil {
		return err // 戻すものが無いのに、今の実行ファイルを消さない
	}
	i.unrestored = true
	if err := os.Remove(i.Exe); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(i.Old(), i.Exe); err != nil {
		return err
	}
	i.unrestored = false
	return nil
}

// Restart は、常駐の起動し直しを頼みます。
func (i *Installer) Restart() error { return i.Ask() }

// UnlessStopping は、起動し直しを頼んだ結果としてこの常駐が止められ始めたら、頼みの誤りを成功とみなします
// （systemd は、頼みに使った子のプロセスも一緒に止めるので、頼めているのに誤りに見えることがある）。
func UnlessStopping(ctx context.Context, wait time.Duration, ask func() error) func() error {
	return func() error {
		err := ask()
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
			return err
		}
	}
}

// Runner は、外のコマンドを動かします（試験では差し替える）。
type Runner func(name string, args ...string) error

// Spawner は、外のコマンドを動かして、終わりを待ちません（試験では差し替える）。
type Spawner func(name string, args ...string) error

// SystemdRestart は、systemd のユーザーサービスの起動し直しを頼みます。登録が無ければ誤りです。
// 登録があれば、頼んだ後に ctx が終わったこと（この常駐が止められ始めたこと）を、頼めたとみなします。
func SystemdRestart(ctx context.Context, unit string, run Runner) func() error {
	return func() error {
		if err := run("systemctl", "--user", "is-enabled", unit); err != nil {
			return fmt.Errorf("自動起動の登録がありません：%w", err)
		}
		// 自分が止められる前に戻れるよう、終わりを待たない。
		return UnlessStopping(ctx, 2*time.Second, func() error { return run("systemctl", "--user", "restart", "--no-block", unit) })()
	}
}

// TaskRestart は、Windows のログイン時のタスクの起動し直しを頼みます。登録が無ければ誤りです。
// 動いている間は同じタスクを始められないので、この常駐が終わるのを待ってから始めさせます。
// 0.5 秒ごとに 10 秒まで見て、一度でも始まったのが見えれば、それで終わります（始まった後に利用者が終了しても、起こし直さない。REQ-0010-05）。
// 始まらなければ（電池で動いているときに始めない設定など）、実行ファイルを直接動かします。
func TaskRestart(task, exe string, pid int, run Runner, spawn Spawner) func() error {
	return func() error {
		if err := run("schtasks", "/Query", "/TN", task); err != nil {
			return fmt.Errorf("自動起動の登録がありません：%w", err)
		}
		script := fmt.Sprintf("Wait-Process -Id %d -Timeout 60 -ErrorAction SilentlyContinue; Start-Sleep -Seconds 1; schtasks /Run /TN '%s'; $seen = $false; "+
			"foreach ($i in 1..20) { if (Get-Process | Where-Object { $_.Path -eq '%s' }) { $seen = $true; break }; Start-Sleep -Milliseconds 500 }; "+
			"if (-not $seen) { Start-Process -FilePath '%s' -ArgumentList 'daemon' -WindowStyle Hidden }", pid, task, psQuote(exe), psQuote(exe))
		return spawn("powershell", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	}
}

// psQuote は、PowerShell の一重引用符の中に置けるようにします。
func psQuote(s string) string { return strings.ReplaceAll(s, "'", "''") }

// runLimit は、外のコマンドの答えを待つ長さです。常駐が終わるときの待ち（30 秒）より短くし、固まっても元に戻す時間を残します。
const runLimit = 10 * time.Second

// ExecRun は、本物のコマンドを動かします。
func ExecRun(name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), runLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return fmt.Errorf("%s が %s たっても答えません", name, runLimit)
	}
	if err != nil {
		return fmt.Errorf("%s %s：%v：%s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ExecSpawn は、本物のコマンドを動かして、終わりを待ちません。
func ExecSpawn(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// PlatformRestart は、この PC の OS に合わせた起動し直しです。
func PlatformRestart(ctx context.Context, unit, task, exe string) func() error {
	if runtime.GOOS == "windows" {
		return TaskRestart(task, exe, os.Getpid(), ExecRun, ExecSpawn)
	}
	return SystemdRestart(ctx, unit, ExecRun)
}
