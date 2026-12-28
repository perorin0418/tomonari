package infrastructure

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// AC-0015-15：本物のボリュームでは、いつ取っても、別のプロセスで取っても、同じ識別になる。
func TestAC_0015_15_SameVolume(t *testing.T) {
	home := os.Getenv("TOMONARI_TEST_DRIVE")
	if home != "" { // 別のプロセスとして呼ばれた
		id, ok := OSFS{Home: home}.Drive(filepath.Join(home, "skills"))
		if !ok {
			t.Fatal("識別を取れません")
		}
		if err := os.WriteFile(filepath.Join(home, "id"), []byte(id), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	home = t.TempDir()
	first, ok := OSFS{Home: home}.Drive(filepath.Join(home, "skills")) // まだ無いフォルダーは、上のフォルダーで見る
	cmd := exec.Command(os.Args[0], "-test.run=^TestAC_0015_15_SameVolume$")
	cmd.Env = append(os.Environ(), "TOMONARI_TEST_DRIVE="+home)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("別のプロセスで取れません：%v %s", err, out)
	}
	second, _ := os.ReadFile(filepath.Join(home, "id"))
	t.Logf("実際: 1 回目=%q（%v）、別のプロセス=%q", first, ok, second)
	if !ok || first != string(second) {
		t.Fatal("識別が変わりました")
	}
}

// AC-0015-16：シリアル番号が同じなら同じ、違えば違う。ネットワークのドライブと、番号を取れないドライブは見分けられない。
func TestAC_0015_16_VolumeSerial(t *testing.T) {
	was := volumeOf
	t.Cleanup(func() { volumeOf = was })
	root := filepath.Join(t.TempDir(), "skills")
	of := func(kind, serial uint32, err error) (string, bool) {
		volumeOf = func(string) (uint32, uint32, error) { return kind, serial, err }
		return OSFS{}.Drive(root)
	}
	a, ok := of(windows.DRIVE_REMOVABLE, 0x1234ABCD, nil)
	same, ok2 := of(windows.DRIVE_FIXED, 0x1234ABCD, nil)
	other, ok3 := of(windows.DRIVE_REMOVABLE, 0x1234ABCE, nil)
	_, net := of(windows.DRIVE_REMOTE, 0x1234ABCD, nil)
	_, zero := of(windows.DRIVE_FIXED, 0, nil)
	_, bad := of(0, 0, errors.New("取れない"))
	_, unc := OSFS{}.Drive(`\\server\share\skills`)
	t.Logf("実際: 初め=%q、同じ番号=%q、違う番号=%q、ネットワーク=%v、番号なし=%v、誤り=%v、UNC=%v", a, same, other, net, zero, bad, unc)
	if !ok || !ok2 || !ok3 || a != same || a == other || net || zero || bad || unc {
		t.Fatal("見分け方が違います")
	}
}
