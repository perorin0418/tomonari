package infrastructure_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/update/application"
	"github.com/perorin0418/tomonari/internal/update/domain"
	uinfra "github.com/perorin0418/tomonari/internal/update/infrastructure"
)

// AC-0007-01-NEWER・AC-0007-06-DIGEST-MISSING・AC-0007-44-RATE-LIMIT（GitHub の応答の読み方）
func TestGitHubList(t *testing.T) {
	mode := ""
	var paths []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.String())
		switch mode {
		case "limit":
			rw.Header().Set("X-RateLimit-Remaining", "0")
			rw.WriteHeader(http.StatusForbidden)
		case "429":
			rw.WriteHeader(http.StatusTooManyRequests)
		case "500":
			rw.WriteHeader(http.StatusInternalServerError)
		case "cut":
			rw.Header().Set("Content-Length", "100")
			fmt.Fprint(rw, "short")
		default:
			if r.URL.Query().Get("page") == "1" {
				rw.Header().Set("Link", `<x>; rel="next"`)
				fmt.Fprint(rw, `[{"tag_name":"v1.2.0-rc.1","prerelease":true,"assets":[]},{"tag_name":"v1.3.0","draft":true,"assets":[]}]`)
				return
			}
			fmt.Fprint(rw, `[{"tag_name":"v1.1.0","assets":[{"name":"tomonari_linux_amd64","browser_download_url":"u","digest":"sha256:ab"},{"name":"old","browser_download_url":"u","digest":null}]}]`)
		}
	}))
	defer srv.Close()
	g := uinfra.GitHub{Client: srv.Client(), Base: srv.URL}
	rs, err := g.List()
	t.Logf("実際: 問い合わせ=%v、一覧=%+v、誤り=%v", paths, rs, err)
	if err != nil || len(rs) != 3 || rs[0].Usable() || rs[1].Usable() || !rs[2].Usable() {
		t.Fatal("一覧の読み方が違います")
	}
	if !strings.HasPrefix(paths[0], "/repos/perorin0418/tomonari/releases?") {
		t.Fatal("見に行くリポジトリが違います")
	}
	if a, _ := rs[2].AssetFor("old"); a.Digest != "" {
		t.Fatal("値の無い実行ファイルに値が付きました")
	}
	for m, want := range map[string]error{"limit": domain.ErrRateLimit, "429": domain.ErrRateLimit, "500": domain.ErrNoGitHub} {
		mode = m
		if _, err := g.List(); !errors.Is(err, want) {
			t.Errorf("%s：%v", m, err)
		}
	}
	mode = "cut"
	if _, err := g.Download(domain.Asset{URL: srv.URL}); err == nil {
		t.Error("途中で切れた取得を成功にしました")
	}
	srv.Close()
	if _, err := g.List(); !errors.Is(err, domain.ErrNoGitHub) {
		t.Errorf("つながらないとき：%v", err)
	}
}

func script(t *testing.T, body string) *uinfra.Installer {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("シェルの台本を実行ファイルとして使うので、Linux だけで動かす")
	}
	exe := filepath.Join(t.TempDir(), "tomonari")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	i := &uinfra.Installer{Exe: exe, Timeout: 300 * time.Millisecond}
	if err := i.Stage([]byte("#!/bin/sh\n" + body + "\n")); err != nil {
		t.Fatal(err)
	}
	return i
}

// AC-0007-07-TRIAL-FAIL（本物のプロセス。待つ時間だけを縮める）
func TestInstallerTrialTimeout(t *testing.T) {
	if uinfra.TrialTimeout != 10*time.Second {
		t.Fatalf("待つ時間が 10 秒ではありません：%s", uinfra.TrialTimeout)
	}
	start := time.Now()
	_, err := script(t, "sleep 30").Trial()
	t.Logf("実際: 版を答えない実行ファイル → %v（%s で打ち切り）", err, time.Since(start).Round(100*time.Millisecond))
	if err == nil || time.Since(start) > 10*time.Second {
		t.Fatal("打ち切っていません")
	}
	i := script(t, `[ "$1" = version ] && echo v1.1.0`)
	i.Timeout = 5 * time.Second
	if v, err := i.Trial(); err != nil || v != "v1.1.0" {
		t.Fatalf("版=%q、誤り=%v", v, err)
	}
}

func read(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return "無し"
	}
	return string(b)
}

// AC-0007-04-DIGEST-OK・AC-0007-08-RESTART-FAIL・AC-0007-47-RENAME-FAIL（本物のファイルの名前の付け替え）
func TestInstallerSwap(t *testing.T) {
	for _, name := range []string{"tomonari", "tomonari.exe"} {
		dir := t.TempDir()
		i := &uinfra.Installer{Exe: filepath.Join(dir, name)}
		_ = os.WriteFile(i.Exe, []byte("one"), 0o755)
		_ = os.WriteFile(i.Old(), []byte("zero"), 0o755) // 前の入れ替えの残り
		if err := i.Stage([]byte("two")); err != nil {
			t.Fatal(err)
		}
		if err := i.Swap(); err != nil {
			t.Fatal(err)
		}
		t.Logf("実際: 置き換えた後 %s=%s、.old=%s", name, read(i.Exe), read(i.Old()))
		if read(i.Exe) != "two" || read(i.Old()) != "one" {
			t.Fatal("置き換えが違います")
		}
		if err := i.Rollback(); err != nil {
			t.Fatal(err)
		}
		t.Logf("実際: 戻した後 %s=%s、.old=%s", name, read(i.Exe), read(i.Old()))
		if read(i.Exe) != "one" || read(i.Old()) != "無し" {
			t.Fatal("戻し方が違います")
		}
		// 別名の実行ファイルが無ければ、2 つ目の付け替えに失敗する：元のままに戻る。
		if err := i.Swap(); err == nil || read(i.Exe) != "one" {
			t.Fatalf("失敗したのに元に戻っていません：%v、%s", err, read(i.Exe))
		}
	}
}

// AC-0007-47-RENAME-FAIL（付け替えにも戻しにも失敗した後のやり直しで、動いていた実行ファイルを消さない）
func TestInstallerKeepsLastGood(t *testing.T) {
	i := &uinfra.Installer{Exe: filepath.Join(t.TempDir(), "tomonari")}
	// 前の付け替えと戻しの両方に失敗して、.old だけが残っている。
	_ = os.WriteFile(i.Old(), []byte("one"), 0o755)
	err := i.Swap() // 別名の実行ファイルも無い
	t.Logf("実際: 誤り=%v、今=%s、.old=%s", err, read(i.Exe), read(i.Old()))
	if err == nil || read(i.Exe) != "one" {
		t.Fatal("最後の実行ファイルを失いました")
	}
	if err := errors.Join(i.Stage([]byte("two")), i.Swap()); err != nil || read(i.Exe) != "two" || read(i.Old()) != "one" {
		t.Fatal("戻した後に入れ替えられません：", err)
	}
	// 戻すものが無いのに戻そうとしても、今の実行ファイルを消さない。
	_ = os.Remove(i.Old())
	if err := i.Rollback(); err == nil || read(i.Exe) != "two" {
		t.Fatal("今の実行ファイルを消しました")
	}
}

// AC-0007-08-RESTART-FAIL（自動起動の登録が無い）
func TestRestartAsk(t *testing.T) {
	var ran []string
	enabled := false
	run := func(n string, args ...string) error {
		c := n + " " + strings.Join(args, " ")
		ran = append(ran, c)
		if !enabled && (strings.Contains(c, "is-enabled") || strings.Contains(c, "/Query")) {
			return errors.New("not found")
		}
		return nil
	}
	linux := uinfra.SystemdRestart(context.Background(), "tomonari.service", run)
	windows := uinfra.TaskRestart("tomonari", `C:\it's\tomonari.exe`, 42, run, run)
	e1, e2 := linux(), windows()
	n := len(ran)
	enabled = true
	ok1, ok2 := linux(), windows()
	t.Logf("実際: 登録なし=%v / %v、登録あり=%v / %v、頼んだ命令=%q", e1, e2, ok1, ok2, ran[n:])
	if e1 == nil || e2 == nil || n != 2 || ok1 != nil || ok2 != nil || !strings.Contains(ran[n+1], "restart --no-block tomonari.service") {
		t.Fatal("起動し直しの頼み方が違います")
	}
	// 前の常駐を待つ → タスクを始める → 始まったかを繰り返し見る → 見えなかったときだけ直接動かす、の順。
	script, at := ran[len(ran)-1], -1
	for _, want := range []string{"Wait-Process -Id 42", "schtasks /Run /TN 'tomonari'", "foreach", `$_.Path -eq 'C:\it''s\tomonari.exe'`, "$seen = $true; break", "if (-not $seen)", `Start-Process -FilePath 'C:\it''s\tomonari.exe' -ArgumentList 'daemon'`} {
		i := strings.Index(script, want)
		if i <= at {
			t.Fatalf("Windows の起動し直しの手順に %q が順に出ません：%s", want, script)
		}
		at = i
	}
	// 登録が無いときは、利用者が終了したところでも、頼めたことにしない（元に戻すため）。
	quitting, quit := context.WithCancel(context.Background())
	quit()
	enabled = false
	if uinfra.SystemdRestart(quitting, "tomonari.service", run)() == nil || windows() == nil {
		t.Fatal("起動し直しを頼めていないのに、成功にしました")
	}
	// 頼んだ結果として自分が止められ始めたら、成功とみなす。
	ctx, cancel := context.WithCancel(context.Background())
	bad := func() error { return errors.New("signal: terminated") }
	if uinfra.UnlessStopping(ctx, time.Millisecond, bad)() == nil {
		t.Fatal("止められていないのに成功にしました")
	}
	cancel()
	if err := uinfra.UnlessStopping(ctx, time.Second, bad)(); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryFile(t *testing.T) {
	dir := t.TempDir()
	f := uinfra.MemoryFile{Path: filepath.Join(dir, "sub", "update.json")}
	if m, err := f.Load(); err != nil || m.Failed != nil {
		t.Fatal(m, err)
	}
	want := application.Memory{Failed: &application.Failure{Version: "v1.2.0", Reason: "x", Withdrawn: true}, Notified: []string{"v1.2.0"}}
	if err := f.Save(want); err != nil {
		t.Fatal(err)
	}
	if m, err := f.Load(); err != nil || *m.Failed != *want.Failed || m.Notified[0] != "v1.2.0" {
		t.Fatal(m, err)
	}
	_ = os.WriteFile(f.Path, []byte("{"), 0o600)
	if m, err := f.Load(); err != nil || m.Failed != nil {
		t.Fatal("壊れた覚えで止まりました", err)
	}
}
