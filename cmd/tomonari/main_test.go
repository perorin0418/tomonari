package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rdomain "github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	rpres "github.com/perorin0418/tomonari/internal/replication/presentation"
	sspres "github.com/perorin0418/tomonari/internal/syncset/presentation"
)

// tree は、フォルダーの中のファイルの名前と中身です。
func tree(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.Walk(dir, func(p string, i os.FileInfo, err error) error {
		if err != nil || i.IsDir() || strings.HasSuffix(p, "lock") {
			return err
		}
		c, err := os.ReadFile(p)
		b.WriteString(p + "=" + string(c) + "\n")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// AC-0007-14-HOLD-REFUSE（項目のコマンド。端末で打つのと同じ入口から）
func TestAC_0007_14_ItemCommandsRefused(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TOMONARI_HOME", home)
	file := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(file, []byte("a1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"item", "add", "a", file}); err != nil {
		t.Fatal("前提：", err)
	}
	paths, err := rinfra.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	st := rapp.NewState()
	st.Membership.State = rdomain.Joined
	st.Gate.Hold("新しい版への入れ替えを待っている")
	if err := (&rinfra.StateFile{Path: paths.State()}).Save(st); err != nil {
		t.Fatal(err)
	}
	before := tree(t, home)
	for _, args := range [][]string{{"add", "b", file}, {"remove", "a"}, {"set-location", "a", file + "2"}, {"unset-location", "a", file}} {
		err := run(append([]string{"item"}, args...))
		t.Logf("実際: item %s → %q、ファイルが変わった=%v", args[0], err, tree(t, home) != before)
		if err == nil || !strings.HasPrefix(err.Error(), "新しい版への入れ替えを待っている\n") || tree(t, home) != before {
			t.Fatal("理由を示して断っていないか、ファイルを変えました")
		}
	}
	if err := run([]string{"item", "list"}); err != nil {
		t.Fatal("一覧を見られません：", err)
	}
}

// AC-0007-82-ITEM-COMMAND（停止していなければ、項目の足し外しは印を見ずに受け付ける。保管庫の設定が無くても使える口なので、印を読まない）
func TestAC_0007_82_ItemCommandsAccepted(t *testing.T) {
	t.Setenv("TOMONARI_HOME", t.TempDir())
	paths, err := rinfra.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	st := rapp.NewState()
	st.Membership.State = rdomain.Joined
	st.Mark = rdomain.VersionMark{Known: true, Present: true, Version: "前に読んだ版"} // 保管庫の印は、この後に変わっている
	if err := (&rinfra.StateFile{Path: paths.State()}).Save(st); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(file, []byte("a1"), 0o600); err != nil {
		t.Fatal(err)
	}
	entry := func() string { b, _ := os.ReadFile(filepath.Join(paths.Entries(), "a")); return string(b) }
	add := run([]string{"item", "add", "a", file})
	added := entry()
	remove := run([]string{"item", "remove", "a"})
	removed := entry()
	t.Logf("実際: item add=%v（記載=%q）、item remove=%v（記載=%q）", add, added, remove, removed)
	if add != nil || remove != nil || !strings.Contains(added, "removed false") || !strings.Contains(removed, "removed true") {
		t.Fatal("停止していないのに断りました")
	}
}

// 使い方に書いたコマンドと、実際に受け付けるコマンドが同じことを確かめる。
func TestUsageCoversCommands(t *testing.T) {
	for _, c := range rpres.Commands() {
		if !strings.Contains(usage, "tomonari "+c) {
			t.Errorf("使い方に %s がありません", c)
		}
	}
	for _, c := range sspres.Commands() {
		if !strings.Contains(usage, "tomonari item "+c) {
			t.Errorf("使い方に item %s がありません", c)
		}
	}
	for _, old := range []string{"conflicts", "resolve"} {
		if err := run([]string{old}); err == nil || !strings.Contains(err.Error(), "tomonari ") {
			t.Errorf("前のコマンド %s の案内がありません：%v", old, err)
		}
	}
}

// AC-0010-06-TERMINAL-USAGE
func TestAC_0010_06_TerminalUsage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TOMONARI_HOME", home)
	err := start(nil)
	t.Logf("実際: 誤り=%v、作ったファイル=%q", err, tree(t, home))
	if err != nil || tree(t, home) != "" {
		t.Fatal("使い方を示すだけになっていません")
	}
}

// AC-0009-38（入口のつなぎ：置き場所の指定を外したことが、写しの覚えに届く）
func TestUnsetLocationReachesState(t *testing.T) {
	t.Setenv("TOMONARI_HOME", t.TempDir())
	file := filepath.Join(t.TempDir(), "a.txt")
	if err := run([]string{"item", "add", "a", file}); err != nil {
		t.Fatal(err)
	}
	paths, err := rinfra.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	store := &rinfra.StateFile{Path: paths.State()}
	st := rapp.NewState()
	st.Replicas["config-file|a"] = &rdomain.ReplicaFile{Kind: rdomain.ConfigFile, Name: "a", State: rdomain.Syncing, Places: map[string]*rdomain.Place{file: {}}}
	if err := store.Save(st); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"item", "unset-location", "a", file}); err != nil {
		t.Fatal(err)
	}
	got, err := (&rinfra.StateFile{Path: paths.State()}).Load()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("実際: 残った置き場所の覚え=%v", got.Replicas["config-file|a"].Places)
	if len(got.Replicas["config-file|a"].Places) != 0 {
		t.Fatal("外したことが、写しの覚えに届きません")
	}
}
