package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rdomain "github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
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
