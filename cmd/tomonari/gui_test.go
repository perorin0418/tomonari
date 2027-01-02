//go:build !windows

package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	dpres "github.com/perorin0418/tomonari/internal/desktop/presentation"
	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rdomain "github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	uapp "github.com/perorin0418/tomonari/internal/update/application"
	uinfra "github.com/perorin0418/tomonari/internal/update/infrastructure"
	upres "github.com/perorin0418/tomonari/internal/update/presentation"
)

type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// guiPC は、一時フォルダーを使う、加わった PC です。利用者の実際の設定には触れません。
func guiPC(t *testing.T) (home string, paths rinfra.Paths) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("TOMONARI_HOME", filepath.Join(home, "tomonari"))
	paths, err := rinfra.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	st := rapp.NewState()
	st.Membership.State = rdomain.Joined
	if err := (&rinfra.StateFile{Path: paths.State()}).Save(st); err != nil {
		t.Fatal(err)
	}
	return home, paths
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func listening(port int) bool {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func waitListening(t *testing.T, port int, done <-chan error) {
	t.Helper()
	for i := 0; i < 500; i++ {
		select {
		case err := <-done:
			t.Fatal("待ち受ける前に終わりました：", err)
		default:
		}
		if listening(port) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("待ち受けていません")
}

// serving は、画面を配り始めて、止める口を返します。
func serving(t *testing.T) (port int, out *syncBuffer, stop func() error) {
	t.Helper()
	port, out = freePort(t), &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveGUI(ctx, port, out) }()
	t.Cleanup(cancel)
	waitListening(t, port, done)
	return port, out, func() error {
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(30 * time.Second):
			t.Fatal("終わりません")
			return nil
		}
	}
}

func guiCall(t *testing.T, port int, op string) string {
	t.Helper()
	base := "http://localhost:" + strconv.Itoa(port)
	req, err := http.NewRequest(http.MethodPost, base+"/op", strings.NewReader(fmt.Sprintf(`{"id":1,"op":%q,"args":{}}`, op)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", base)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAC_0XFB3YT0_01_Start(t *testing.T) {
	home, paths := guiPC(t)
	release, err := rinfra.DaemonLock{Path: paths.DaemonLock()}.Hold(0) // 常駐が動いている
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	auto := filepath.Join(home, ".config", "systemd")
	port, out, stop := serving(t)
	res, err := http.Get("http://localhost:" + strconv.Itoa(port) + "/")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	status := guiCall(t, port, "status")
	err = stop()
	hostname, _ := os.Hostname()
	text := out.String()
	_, autoErr := os.Stat(auto)
	t.Logf("実際: 出力=%q、画面=%d、終わり=%v、待ち受け=%v、常駐=%v、自動起動の場所=%v", text, res.StatusCode, err, listening(port), rinfra.DaemonLock{Path: paths.DaemonLock()}.Alive(), autoErr)
	for _, host := range append([]string{"localhost", hostname}, lanAddresses()...) {
		if !strings.Contains(text, "http://"+net.JoinHostPort(host, strconv.Itoa(port))+"/") {
			t.Fatal("URL がありません：", host)
		}
	}
	if dpres.DefaultPort != 8750 || res.StatusCode != 200 || !strings.Contains(status, `"ok":true`) || !strings.Contains(text, "認証はありません") || !strings.Contains(text, "Ctrl+C") {
		t.Fatal("画面か案内が足りません")
	}
	if err != nil || listening(port) || !os.IsNotExist(autoErr) {
		t.Fatal("終わっていないか、自動起動に触れました")
	}
}

func TestAC_0XFB3YT0_02_Port(t *testing.T) {
	guiPC(t)
	busy, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	used := busy.Addr().(*net.TCPAddr).Port
	for _, port := range []string{strconv.Itoa(used), "0", "65536"} {
		err := run([]string{"gui-serve", "--port", port})
		t.Logf("実際: --port %s → %v", port, err) // main は、誤りを示して終了コード 1 で終わる
		if err == nil {
			t.Fatal("断っていません")
		}
	}
	port, _, stop := serving(t)
	ok := listening(port)
	t.Logf("実際: 空いた番号=%d、待ち受け=%v", port, ok)
	if err := stop(); err != nil || !ok {
		t.Fatal("配れません：", err)
	}
}

// AC-0XFB3YT0-20（止める信号で、終了コード 0 で終わる。実行中の操作を待つことは internal/desktop/application で確かめる）
func TestAC_0XFB3YT0_20_Signals(t *testing.T) {
	guiPC(t)
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT} {
		if sig == syscall.SIGHUP && signalIgnored(sig) {
			continue
		}
		port := freePort(t)
		done := make(chan error, 1)
		go func() { done <- run([]string{"gui-serve", "--port", strconv.Itoa(port)}) }()
		waitListening(t, port, done)
		if err := syscall.Kill(os.Getpid(), sig); err != nil { // この試験のプロセス自身に送る
			t.Fatal(err)
		}
		select {
		case err := <-done:
			t.Logf("実際: %v → 終わり=%v、待ち受け=%v", sig, err, listening(port))
			if err != nil || listening(port) {
				t.Fatal("終了コード 0 で終わっていません")
			}
		case <-time.After(30 * time.Second):
			t.Fatal("終わりません")
		}
	}
}

func TestAC_0XFB3YT0_21_Log(t *testing.T) {
	_, paths := guiPC(t)
	var b strings.Builder
	for i := 1; i <= 1500; i++ {
		fmt.Fprintf(&b, "line-%04d\n", i)
	}
	if err := os.WriteFile(paths.Log(), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	port, _, stop := serving(t)
	got := guiCall(t, port, "log")
	_ = stop()
	n := strings.Count(got, "line-")
	t.Logf("実際: 行数=%d、先頭の行がある=%v、500 行目=%v、501 行目=%v、末尾=%v", n, strings.Contains(got, "line-0001"), strings.Contains(got, "line-0500"), strings.Contains(got, "line-0501"), strings.Contains(got, "line-1500"))
	if n != 1000 || strings.Contains(got, "line-0500") || !strings.Contains(got, "line-0501") || !strings.Contains(got, "line-1500") {
		t.Fatal("末尾の 1000 行ではありません")
	}
}

func TestAC_0XFB3YT0_24_Update(t *testing.T) {
	_, paths := guiPC(t)
	release, err := rinfra.DaemonLock{Path: paths.DaemonLock()}.Hold(0)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	store := uinfra.MemoryFile{Path: paths.Update()}
	if err := store.Save(uapp.Memory{Status: uapp.Status{Version: "v1.0.0", Mark: "v1.1.0", Progress: "入れ替えに失敗した", Failed: "v1.1.0", Reason: "ダウンロードできませんでした", At: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	var cli strings.Builder
	if err := (&upres.CLI{Store: store, Alive: rinfra.DaemonLock{Path: paths.DaemonLock()}.Alive, Version: version, Out: &cli}).Status(); err != nil {
		t.Fatal(err)
	}
	port, _, stop := serving(t)
	got := guiCall(t, port, "status")
	_ = stop()
	t.Logf("実際: 画面=%s、端末=%q", got, cli.String())
	for _, v := range []string{"v1.0.0", "v1.1.0", "ダウンロードできませんでした"} {
		if !strings.Contains(got, v) || !strings.Contains(cli.String(), v) {
			t.Fatal("端末と同じ内容がありません：", v)
		}
	}
}

func signalIgnored(sig syscall.Signal) bool { return signal.Ignored(sig) }
