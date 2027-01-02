//go:build !windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	dapp "github.com/perorin0418/tomonari/internal/desktop/application"
	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rdomain "github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	uapp "github.com/perorin0418/tomonari/internal/update/application"
	uinfra "github.com/perorin0418/tomonari/internal/update/infrastructure"
	upres "github.com/perorin0418/tomonari/internal/update/presentation"
)

// AC-0XFB3YT0-16-QUIT / AC-0XFB3YT0-17-QUIT-STALE（本物の組み立てで、画面の頼みが常駐への終了の頼みになる。常駐が
// 頼みに従うことは internal/replication で確かめる）
func TestAC_0XFB3YT0_16_QuitWiring(t *testing.T) {
	for _, running := range []bool{true, false} {
		home, paths := guiPC(t)
		unit := filepath.Join(home, ".config", "systemd", "user", "tomonari.service")
		if err := os.MkdirAll(filepath.Dir(unit), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(unit, []byte("unit"), 0o600); err != nil {
			t.Fatal(err)
		}
		release := func() {}
		if running {
			r, err := rinfra.DaemonLock{Path: paths.DaemonLock()}.Hold(0)
			if err != nil {
				t.Fatal(err)
			}
			release = r
		}
		port, _, stop := serving(t)
		got := guiCall(t, port, "quit")
		status := guiCall(t, port, "status")
		_ = stop()
		release()
		_, asked := os.Stat(paths.Quit())
		kept, _ := os.ReadFile(unit)
		t.Logf("実際: 常駐=%v、答え=%s、頼みのファイル=%v、自動起動の登録=%q", running, got, asked == nil, kept)
		if string(kept) != "unit" || !strings.Contains(status, `"ok":true`) {
			t.Fatal("自動起動の登録が変わったか、gui-serve が応答しません")
		}
		if running && (!strings.Contains(got, dapp.QuitAsked) || asked != nil) {
			t.Fatal("終了を頼んでいません")
		}
		if !running && (!strings.Contains(got, `"ok":false`) || !strings.Contains(got, "動いていません") || asked == nil) {
			t.Fatal("動いていないのに、頼みを残しました")
		}
	}
}

// AC-0XFB3YT0-24-UPDATE（画面の進み具合・注意・理由は、tomonari status の表示と同じ文。常駐が動いているときと、いないとき）
func TestAC_0XFB3YT0_24_UpdateWording(t *testing.T) {
	for _, running := range []bool{true, false} {
		_, paths := guiPC(t)
		release := func() {}
		if running {
			r, err := rinfra.DaemonLock{Path: paths.DaemonLock()}.Hold(0)
			if err != nil {
				t.Fatal(err)
			}
			release = r
		}
		store := uinfra.MemoryFile{Path: paths.Update()}
		if err := store.Save(uapp.Memory{Status: uapp.Status{Version: "v1.0.0", Mark: "v1.1.0", Progress: "入れ替え待ちで止めている", Failed: "v1.1.0", Reason: "ダウンロードできませんでした", Note: "資格の無い版で動いている", At: time.Now()}}); err != nil {
			t.Fatal(err)
		}
		var cli strings.Builder
		if err := (&upres.CLI{Store: store, Alive: rinfra.DaemonLock{Path: paths.DaemonLock()}.Alive, Version: version, Out: &cli}).Status(); err != nil {
			t.Fatal(err)
		}
		port, _, stop := serving(t)
		var got struct {
			Data struct {
				Update map[string]string `json:"update"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(guiCall(t, port, "status")), &got); err != nil {
			t.Fatal(err)
		}
		_ = stop()
		release()
		u := got.Data.Update
		t.Logf("実際: 常駐=%v、画面=%v、端末=%q", running, u, cli.String())
		for _, k := range []string{"version", "mark", "progress", "failed", "reason", "note"} {
			if u[k] == "" || !strings.Contains(cli.String(), ": "+u[k]+"\n") {
				t.Fatalf("端末の表示と違います：%s=%q", k, u[k])
			}
		}
		if !running && !strings.HasPrefix(u["progress"], "常駐が動いていない") {
			t.Fatal("常駐が動いていないことが示されません")
		}
	}
}

// fileSettings は、設定を本物のファイルに読み書きし、保管庫の部品だけを偽物にします。
type fileSettings struct {
	rinfra.SettingsFile
	fake rapp.Opener
}

func (f fileSettings) Open(s rapp.Settings) (*rapp.KeyService, error) { return f.fake.Open(s) }
func (f fileSettings) KeysOnly(s rapp.Settings) *rapp.KeyService      { return f.fake.KeysOnly(s) }

// AC-0XFB3YT0-10-PASSPHRASE（本物のファイルの部品で設定して参加しても、書いたどのファイルにも、出力にも、答えにも、
// 合言葉が無い）
func TestAC_0XFB3YT0_10_PassphraseFiles(t *testing.T) {
	const secret = "himitsu-no-kotoba"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("TOMONARI_HOME", filepath.Join(home, "tomonari"))
	a, err := build()
	if err != nil {
		t.Fatal(err)
	}
	d := rinfra.NewWorld().NewBlankDevice("new")
	a.vault.Opener = fileSettings{SettingsFile: rinfra.SettingsFile{Paths: a.paths, Ring: rinfra.SystemKeyring{}}, fake: d.Settings}
	a.engine.Autostart, a.engine.Events = d.Autostart, d.Events // 利用者の systemd と通知には触れない
	port, out := freePort(t), &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.serveGUI(ctx, port, out) }()
	waitListening(t, port, done)
	var answers []string
	post := func(op string, args map[string]any) { answers = append(answers, guiPost(t, port, op, args)) }
	post("setup", map[string]any{"bucket": "tomonari-test", "region": "ap-northeast-1", "passphrase": secret, "again": secret})
	post("join", map[string]any{"name": "new"})
	post("setup", map[string]any{"bucket": "tomonari-test", "region": "ap-northeast-1", "passphrase": secret, "again": "x"})
	post("status", nil)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	st, err := a.engine.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	var files, found []string
	if err := filepath.WalkDir(home, func(p string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(p)
		files = append(files, strings.TrimPrefix(p, home))
		if bytes.Contains(b, []byte(secret)) {
			found = append(found, p)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	all := out.String() + strings.Join(answers, "\n")
	t.Logf("実際: 加わった=%v、書いたファイル=%v、合言葉のあるファイル=%v、出力と答えにある=%v", st.Membership.State, files, found, strings.Contains(all, secret))
	if st.Membership.State != rdomain.Joined || len(files) < 2 || len(found) > 0 || strings.Contains(all, secret) {
		t.Fatal("参加できていないか、合言葉が残りました：", answers)
	}
}

// guiPost は、画面と同じに、引数を付けて操作を呼びます。
func guiPost(t *testing.T, port int, op string, args map[string]any) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"id": 1, "op": op, "args": args})
	base := "http://localhost:" + strconv.Itoa(port)
	req, err := http.NewRequest(http.MethodPost, base+"/op", bytes.NewReader(body))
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
