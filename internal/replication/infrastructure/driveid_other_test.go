//go:build !windows

package infrastructure_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

// REQ-0015-01・REQ-0015-08：同じファイルシステムの別の部分（btrfs のサブボリュームや bind マウント）は別の識別になり、
// 装置の別名（LUKS・LVM の /dev/mapper）でも UUID を読める。
func TestAC_0015_20_PartsAndAliases(t *testing.T) {
	dir := t.TempDir()
	real, alias := filepath.Join(dir, "dm-0"), filepath.Join(dir, "luks-1")
	if err := os.WriteFile(real, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	of := func(info string, dev uint64, uuids map[string]string) string {
		id, ok := rinfra.DriveID{Home: "/home/u", MountInfo: func() ([]byte, error) { return []byte(info), nil },
			UUIDs: func() (map[string]string, error) { return uuids, nil },
			Resolve: func(p string) string {
				if q, err := filepath.EvalSymlinks(strings.Replace(p, "/dev", dir, 1)); err == nil {
					return strings.Replace(q, dir, "/dev", 1)
				}
				return p
			},
			Device: func(p string) (uint64, bool) {
				if p == "/home/u" {
					return 1, true
				}
				return dev, true
			}}.Of("/mnt/data/skills")
		if !ok {
			return "見分けられない"
		}
		return id
	}
	root := "20 1 0:30 /@ / rw - btrfs /dev/sda2 rw\n21 20 0:31 /@home /home rw - btrfs /dev/sda2 rw\n"
	u := map[string]string{"/dev/sda2": "B", "/dev/dm-0": "L"}
	on, off := of(root+"36 20 0:32 /@data /mnt/data rw - btrfs /dev/sda2 rw\n", 32, u), of(root, 30, u)
	plain := "20 1 8:1 / / rw - ext4 /dev/sda2 rw\n"
	bound, unbound := of(plain+"36 20 8:1 /srv/data /mnt/data rw - ext4 /dev/sda2 rw\n", 1, u), of(plain, 1, u)
	luks := of(plain+"36 20 253:0 / /mnt/data rw - ext4 /dev/luks-1 rw\n", 5, u)
	t.Logf("実際: サブボリューム=%q→外れた後=%q、bind=%q→外れた後=%q、LUKS=%q", on, off, bound, unbound, luks)
	if on == off || bound == unbound || unbound != "home" || luks != "ext4:L" {
		t.Fatal("見分け方が違います")
	}
}

// REQ-0015-01：途中の親がリンクでも、置き場所のフォルダーがある・無いで、識別が変わらない。
func TestDriveThroughLinkedParent(t *testing.T) {
	dir, err := os.MkdirTemp("/dev/shm", "tomonari-test-") // 状態のフォルダーとは別のファイルシステム
	if err != nil {
		t.Skip("別のファイルシステムに書けません：", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	home := t.TempDir()
	link := filepath.Join(dir, "link")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(link, "sub", "skills")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	on, ok := rinfra.OSFS{Home: home}.Drive(root)
	if err := os.RemoveAll(filepath.Join(home, "sub")); err != nil {
		t.Fatal(err)
	}
	off, ok2 := rinfra.OSFS{Home: home}.Drive(root)
	near := rinfra.RealNearest(root)
	want, _ := filepath.EvalSymlinks(home)
	t.Logf("実際: フォルダーがある=%q（%v）、無い=%q（%v）、残っている親=%q", on, ok, off, ok2, near)
	if near != want || !ok || !ok2 || on != off {
		t.Fatal("フォルダーの有無で、識別が変わりました")
	}
}
