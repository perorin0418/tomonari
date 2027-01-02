package infrastructure_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	uapp "github.com/perorin0418/tomonari/internal/update/application"
	uinfra "github.com/perorin0418/tomonari/internal/update/infrastructure"
	"github.com/perorin0418/tomonari/internal/update/presentation"
)

// AC-0XFB3YT0-18-QUIT-REPLACING
func TestAC_0XFB3YT0_18_QuitReplacing(t *testing.T) {
	for _, at := range []string{"取ってくる", "同期を止める", "置き換える"} {
		for _, fail := range []bool{false, true} {
			if fail && at != "置き換える" {
				continue
			}
			w, p := synced(t, "v1.0.0")
			inside, resume := make(chan struct{}), make(chan struct{})
			block := func() { close(inside); <-resume }
			switch at {
			case "取ってくる":
				p.gh.OnDownload = func() { p.gh.OnDownload = nil; block() }
			case "同期を止める":
				p.onHold = block
			case "置き換える":
				p.inst.OnSwap = func() { p.inst.OnSwap = nil; block() }
				if fail {
					p.inst.RenameErr = errDenied // 置き換えの途中で頼まれた後、名前の付け替えが失敗する
				}
			}
			w.publish("v1.1.0")
			w.w.Clock.Advance(uapp.CheckInterval)
			quit := make(chan struct{})
			ended := make(chan error, 1)
			go func() {
				ended <- p.u.Run(context.Background(), func(context.Context) error { <-quit; return nil })
			}()
			<-inside
			accepted := p.u.Quit()
			close(quit)
			early := false
			select {
			case err := <-ended:
				early = true
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(700 * time.Millisecond):
			}
			close(resume)
			var ranErr error
			if !early {
				ranErr = <-ended
			}
			time.Sleep(200 * time.Millisecond)
			t.Logf("実際: 段階=%s、失敗=%v、受けた=%v、済む前に終わった=%v、実行ファイル=%q、起動し直した回数=%d、残った別名=%q、状態=%s", at, fail, accepted, early, p.inst.exe, p.inst.Restarts, p.inst.staged, p.u.State())
			want := "v1.0.0"
			if at == "置き換える" && !fail {
				want = "v1.1.0"
			}
			got, progress := versionOf(p.inst.exe), p.status().Progress
			t.Logf("実際: 中身の版=%s、終わりの誤り=%v、進み具合=%q", got, ranErr, progress)
			if !accepted || p.inst.Restarts != 0 || got != want || len(p.inst.staged) != 0 {
				t.Fatal("起動し直さずに終わっていないか、実行ファイルが違います")
			}
			// 取ってくる途中は、まだ何も置き換えていないので、待たずに終わってよい。
			if at != "取ってくる" && (early || ranErr != nil) {
				t.Fatal("置き換えが済むのを待たずに終わったか、誤りで終わりました")
			}
			if progress == "起動し直している" {
				t.Fatal("起動し直さないのに、起動し直していると見せます")
			}
		}
	}
}

// AC-0XFB3YT0-18-QUIT-REPLACING（起動し直しを頼み終えるところなら、引き継ぐ）
func TestAC_0XFB3YT0_18_QuitWhileRestarting(t *testing.T) {
	w, p := synced(t, "v1.0.0")
	var accepted bool
	p.inst.OnRestart = func() error { accepted = p.u.Quit(); return nil }
	w.publish("v1.1.0")
	w.w.Clock.Advance(uapp.CheckInterval)
	p.u.Step()
	t.Logf("実際: 起動し直しの途中で受けた=%v、起動し直した回数=%d", accepted, p.inst.Restarts)
	if accepted || p.inst.Restarts != 1 {
		t.Fatal("起動し直しを頼むところで頼みを受けました")
	}
}

// AC-0XFB3YT0-24-UPDATE
func TestAC_0XFB3YT0_24_Update(t *testing.T) {
	w, p := synced(t, "v1.0.0")
	p.inst.TrialErr = errors.New("動きません")
	w.publish("v1.1.0")
	w.setMark("v1.1.0")
	w.run(time.Minute)
	for _, alive := range []bool{true, false} {
		isAlive := func() bool { return alive }
		got, err := uapp.ReadStatus(p.mem, isAlive, "v9.9.9")
		var out bytes.Buffer
		if e := (&presentation.CLI{Store: p.mem, Alive: isAlive, Version: "v9.9.9", Out: &out}).Status(); e != nil {
			t.Fatal(e)
		}
		t.Logf("実際: 動いている=%v、様子=%+v、端末の表示=%q", alive, got, out.String())
		if err != nil || got.Failed != "v1.1.0" || got.Reason == "" {
			t.Fatal("失敗の理由がありません")
		}
		for _, s := range []string{got.Version, got.Mark, got.Progress, got.Reason, got.Failed, got.Note} {
			if !strings.Contains(out.String(), s) {
				t.Fatalf("端末の表示と違います：%q", s)
			}
		}
	}
	got, _ := uapp.ReadStatus(&memStore{}, func() bool { return false }, "v9.9.9")
	t.Logf("実際: 覚えが無いときの様子=%+v", got)
	if got.Version != "v9.9.9" || got.Progress != "常駐がまだ動いていない" {
		t.Fatal("覚えが無いときの様子が違います")
	}
}

// AC-0XFB3YT0-19-OLD-EXE
func TestAC_0XFB3YT0_19_OldExe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tomonari")
	write := func(p, body string) {
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(path, "v1")
	exe := uinfra.NewExecutable(path, path)
	first := exe.Same()
	write(path+".new", "v2")
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
	replaced := exe.Same()
	write(path, "v1")
	back := exe.Same()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	gone := exe.Same()
	t.Logf("実際: 起動した直後=%v、置き換えた後=%v、同じ中身に戻した=%v、無いとき=%v、初めから読めない=%v", first, replaced, back, gone, uinfra.NewExecutable(path, path).Same())
	if !first || replaced || !back || gone || uinfra.NewExecutable(path, path).Same() {
		t.Fatal("同じ実行ファイルかの答えが違います")
	}
}

// AC-0XFB3YT0-19-OLD-EXE（起動に使ったシンボリックリンクの差し先を付け替えても気づく）
func TestAC_0XFB3YT0_19_Symlink(t *testing.T) {
	dir := t.TempDir()
	// Windows は拡張子の無いファイルを実行ファイルと見なさないので、.exe を付ける。
	v1, v2, link := filepath.Join(dir, "v1.exe"), filepath.Join(dir, "v2.exe"), filepath.Join(dir, "tomonari.exe")
	for p, body := range map[string]string{v1: "v1", v2: "v2"} {
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(v1, link); err != nil {
		t.Skip("シンボリックリンクを作れません：", err)
	}
	launched := uinfra.LaunchPath(link, v1, "fallback")
	exe := uinfra.NewExecutable(v1, launched)
	first := exe.Same()
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(v2, link); err != nil {
		t.Fatal(err)
	}
	other := uinfra.LaunchPath(v2, v1, "fallback")
	t.Logf("実際: 起動に使った場所=%q、直後=%v、差し替えた後=%v、別のファイルを指す arg0=%q", launched, first, exe.Same(), other)
	if launched != link || !first || exe.Same() || other != "fallback" {
		t.Fatal("差し替えに気づきません")
	}
}
