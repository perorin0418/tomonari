package infrastructure

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// 本物のファイルの層（OSFS）で、無いときだけ置く書き方と、Linux のマウントの読み方を確かめます
// （spec/detail/features.md の「試験の場の作り方」。受入基準そのものは、試験のファイルの層で確かめる）。

// AC-0002-14-PLACED-FIRST（本物のファイルで：同じ名前のファイルがあれば置かず、別名のファイルも残さない）
func TestAC_0002_14_CreateNewOS(t *testing.T) {
	dir := t.TempDir()
	p := filepath.ToSlash(filepath.Join(dir, "sub", "settings.json"))
	mod := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	err := OSFS{}.CreateNew(p, []byte("restored"), mod)
	got, _ := os.ReadFile(filepath.FromSlash(p))
	fi, _ := os.Stat(filepath.FromSlash(p))
	again := OSFS{}.CreateNew(p, []byte("other"), mod)
	after, _ := os.ReadFile(filepath.FromSlash(p))
	left, _ := filepath.Glob(filepath.Join(dir, "sub", "~*"))
	t.Logf("実際: 1 回目の誤り=%v、中身=%q、更新時刻=%s、2 回目の誤り=%v、2 回目の後の中身=%q、残った別名=%v", err, got, fi.ModTime().UTC(), again, after, left)
	if err != nil || string(got) != "restored" || !fi.ModTime().Equal(mod) {
		t.Fatal("フォルダーを作って置けないか、更新時刻が違います")
	}
	if !errors.Is(again, domain.ErrExists) || string(after) != "restored" || len(left) != 0 {
		t.Fatal("同じ名前のファイルがあるのに置いたか、別名のファイルが残りました")
	}
}

// AC-0002-22-UNWRITABLE（本物のファイルで：無いときだけ作る形で開いて書く）
func TestAC_0002_22_CreateExclusiveOS(t *testing.T) {
	dir := t.TempDir()
	n := filepath.Join(dir, "settings.json")
	err := createExclusive(n, []byte("restored"), time.Time{})
	got, _ := os.ReadFile(n)
	again := createExclusive(n, []byte("other"), time.Time{})
	t.Logf("実際: 誤り=%v、中身=%q、2 回目の誤り=%v", err, got, again)
	if err != nil || string(got) != "restored" || !errors.Is(again, domain.ErrExists) {
		t.Fatal("無いときだけ作る形で書けないか、あるのに書きました")
	}
}

// AC-0002-19-MOUNT-GONE（mountinfo の読み方：いちばん長く一致するマウント、重なりは後の行、\040 の書き換え）
func TestAC_0002_19_MountInfo(t *testing.T) {
	info := strings.Join([]string{
		`22 1 0:21 / / rw,relatime shared:1 - ext4 /dev/sda1 rw`,
		`40 22 0:40 / /mnt/pool rw,relatime shared:2 - fuse.mergerfs pool rw`,
		`41 22 0:41 / /mnt/my\040disk rw - xfs /dev/sdb1 rw`,
		`42 40 0:42 / /mnt/pool rw - fuse.mergerfs pool2 rw`,
		`43 22 0:43 / /mnt/poolx rw - ext4 /dev/sdc1 rw`,
	}, "\n")
	cases := map[string]domain.MountRecord{
		"/mnt/pool/u/.claude": {Point: "/mnt/pool", Type: "fuse.mergerfs"},
		"/mnt/poolx/a":        {Point: "/mnt/poolx", Type: "ext4"},
		"/mnt/my disk/x":      {Point: "/mnt/my disk", Type: "xfs"},
		"/home/u":             {Point: "/", Type: "ext4"},
		"/mnt":                {Point: "/", Type: "ext4"},
	}
	for dir, want := range cases {
		got, ok := mountContaining(info, dir)
		t.Logf("実際: %s のマウント=%+v（%v）", dir, got, ok)
		if !ok || got != want {
			t.Errorf("%s のマウントが %+v ではありません", dir, want)
		}
	}
}

// AC-0002-19-MOUNT-GONE（補助：置き場所のフォルダーがシンボリックリンクなら、リンクの先のマウントで見分け、リンクの先のマウントが
// 外れたら、覚えたマウントと違うと分かる）
func TestAC_0002_19_MountThroughSymlink(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("マウントを見分けるのは Linux だけ")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "pool")
	if err := os.MkdirAll(filepath.Join(target, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	root := `22 1 0:21 / / rw,relatime shared:1 - ext4 /dev/sda1 rw`
	mounted := root + "\n" + `40 22 0:40 / ` + filepath.ToSlash(target) + ` rw,relatime shared:2 - fuse.mergerfs pool rw`
	place := filepath.Join(link, ".claude", "settings.json")
	info := mounted
	read := func() ([]byte, error) { return []byte(info), nil }
	memo, known, err := mountOfPath(place, read)
	info = root // リンクの先のマウントが外れた
	gone, _, gerr := mountOfPath(place, read)
	t.Logf("実際: 付いているとき=%+v（%v・%v）、外れたとき=%+v（%v）", memo, known, err, gone, gerr)
	if err != nil || !known || memo.Type != "fuse.mergerfs" || memo.Point != filepath.ToSlash(target) {
		t.Fatal("リンクの先のマウントで見分けていません")
	}
	if gerr != nil || gone == memo {
		t.Fatal("リンクの先のマウントが外れたことが分かりません")
	}
}

// AC-0002-26-MOUNT-LEARN-UPGRADE（Linux の本物の /proc/self/mountinfo から、置き場所を含むマウントを求められる）
func TestAC_0002_26_MountOfLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("マウントを見分けるのは Linux だけ")
	}
	dir := t.TempDir()
	m, known, err := OSFS{}.MountOf(filepath.Join(dir, "not", "yet", "settings.json"))
	t.Logf("実際: マウント=%+v、見分けた=%v、誤り=%v", m, known, err)
	if err != nil || !known || m.Type == "" || !under(dir, m.Point) {
		t.Fatal("まだ無いフォルダーの置き場所のマウントを求められません")
	}
}
