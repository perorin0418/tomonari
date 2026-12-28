//go:build !windows

package infrastructure_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// AC-0015-15：状態のフォルダーと同じファイルシステムなら、いつ取っても同じ識別になる。
func TestAC_0015_15_SameFS(t *testing.T) {
	home := os.Getenv("TOMONARI_TEST_DRIVE")
	if home != "" { // 別のプロセスとして呼ばれた
		id, ok := rinfra.OSFS{Home: home}.Drive(filepath.Join(home, "skills"))
		if !ok {
			t.Fatal("識別を取れません")
		}
		if err := os.WriteFile(filepath.Join(home, "id"), []byte(id), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	home = t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	first, ok := rinfra.OSFS{Home: home}.Drive(filepath.Join(home, "skills"))
	cmd := exec.Command(os.Args[0], "-test.run=^TestAC_0015_15_SameFS$")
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

// AC-0015-16：装置の番号や名前が変わっても UUID が同じなら同じ、UUID が違えば違う、UUID が無ければ見分けられない。
func TestAC_0015_16_Volume(t *testing.T) {
	const root = "/mnt/外付け disk/skills"
	of := func(dev uint64, source string, uuids map[string]string) (string, bool) {
		info := "20 1 8:1 / / rw - ext4 /dev/sda1 rw\n36 20 8:17 / /mnt/外付け\\040disk rw,relatime shared:1 - ext4 " + source + " rw\n"
		return rinfra.DriveID{Home: "/home/u", MountInfo: func() ([]byte, error) { return []byte(info), nil },
			UUIDs: func() (map[string]string, error) { return uuids, nil },
			Device: func(p string) (uint64, bool) {
				if p == "/home/u" {
					return 1, true
				}
				return dev, true
			}}.Of(root)
	}
	was, ok := of(17, "/dev/sdb1", map[string]string{"/dev/sda1": "root", "/dev/sdb1": "U1"})
	moved, ok2 := of(33, "/dev/sdc1", map[string]string{"/dev/sda1": "root", "/dev/sdc1": "U1"})
	other, ok3 := of(17, "/dev/sdb1", map[string]string{"/dev/sda1": "root", "/dev/sdb1": "U2"})
	none, ok4 := of(17, "/dev/sdb1", map[string]string{"/dev/sda1": "root"})
	net, ok5 := of(50, "server:/share", map[string]string{"/dev/sda1": "root"})
	t.Logf("実際: 初め=%q、番号と名前が変わった=%q、違う UUID=%q、UUID なし=%q（%v）、ネットワーク=%q（%v）", was, moved, other, none, ok4, net, ok5)
	if !ok || !ok2 || !ok3 || was != moved || was == other || ok4 || ok5 {
		t.Fatal("見分け方が違います")
	}
}
