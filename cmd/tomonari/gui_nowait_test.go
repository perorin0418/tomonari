//go:build !windows

package main

import (
	"context"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	rdomain "github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	ssapp "github.com/perorin0418/tomonari/internal/syncset/application"
)

// snapshot は、dir にあるすべてのファイルの中身です。
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(p)
		out[strings.TrimPrefix(p, dir)] = string(b)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// AC-0XFB3YT0-12-NO-WAIT（状態のロックを持たれていて、参加をやめた書き残しがあっても、状態と項目の一覧はすぐ返り、
// PC の中のファイル・保管庫・通知は変わらない）
func TestAC_0XFB3YT0_12_Locked(t *testing.T) {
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
	a.engine.Autostart, a.engine.Events = d.Autostart, d.Events
	port := freePort(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.serveGUI(ctx, port, &syncBuffer{}) }()
	defer func() { cancel(); <-done }()
	waitListening(t, port, done)
	for _, args := range []string{"setup", "join"} {
		got := guiPost(t, port, args, map[string]any{"bucket": "tomonari-test", "region": "ap-northeast-1", "passphrase": "correct horse", "again": "correct horse", "name": "new"})
		if !strings.Contains(got, `"ok":true`) {
			t.Fatal(args, got)
		}
	}
	// 一覧の受け持ちの断り（版の確かめ中）を通さず、記載だけを置く。
	add := &ssapp.Service{Entries: a.list.Entries, Excludes: a.list.Excludes, Locations: a.list.Locations, Memory: a.list.Memory, Notifier: a.list.Notifier, Platform: a.list.Platform}
	if _, err := add.Add("memo"); err != nil {
		t.Fatal(err)
	}
	// 参加をやめた書き残しを作る。
	st, err := a.engine.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	st.Membership.State, st.PendingLeave = rdomain.Left, true
	if err := a.engine.Store.Save(st); err != nil {
		t.Fatal(err)
	}
	// 決まった書き方でない記載を置く（端末の一覧は書き直すが、画面の読み直しは書かない）。
	entries, _ := filepath.Glob(filepath.Join(home, "tomonari", "entries", "memo"))
	if len(entries) != 1 {
		t.Fatal("記載がありません：", snapshot(t, home))
	}
	b, err := os.ReadFile(entries[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entries[0], []byte(strings.ReplaceAll(string(b), "\n", "\r\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	writes := 0
	d.Trouble.PutErr = func(string) error { writes++; return nil }
	d.Trouble.DeleteErr = func(string) error { writes++; return nil }
	unlock, err := rinfra.FileLock(a.paths.Lock())()
	if err != nil {
		t.Fatal(err)
	}

	before, notices := snapshot(t, home), d.PendingNotices()
	start := time.Now()
	status := guiPost(t, port, "status", nil)
	list := guiPost(t, port, "item list", map[string]any{"all": true})
	took := time.Since(start)
	after := snapshot(t, home)
	t.Logf("実際: 時間=%s、ファイルが変わった=%v、保管庫への書き込み=%d、通知=%d→%d、状態=%s", took, !maps.Equal(before, after), writes, notices, d.PendingNotices(), status)
	if took > 2*time.Second || !maps.Equal(before, after) || writes != 0 || notices != d.PendingNotices() || !strings.Contains(status, `"ok":true`) || !strings.Contains(list, "memo") {
		t.Fatal("読み取りが待ったか、書きました", list)
	}
	// 同じ記載を、端末の一覧は書き直す（上の「変わっていない」が、確かめになっていることを示す）。
	unlock()
	if _, _, err := a.list.List(); err != nil {
		t.Fatal(err)
	}
	rewritten := snapshot(t, home)["/tomonari/entries/memo"] != before["/tomonari/entries/memo"]
	t.Logf("実際: 端末の一覧は記載を書き直した=%v", rewritten)
	if !rewritten {
		t.Fatal("準備：書き直される記載ではありません")
	}
}
