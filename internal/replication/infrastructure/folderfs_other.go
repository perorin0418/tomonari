//go:build !windows

package infrastructure

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

func deviceOf(fi fs.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Dev)
	}
	return 0
}

func isReparse(fs.FileInfo) bool { return false }

// unreachable は、「無い」ではなく、届かないだけの誤りかです（Windows のネットワークのフォルダー）。
func unreachable(error) bool { return false }

func isBusy(err error) bool { return errors.Is(err, syscall.EBUSY) || errors.Is(err, syscall.ETXTBSY) }

func validOSPath(p string) bool {
	for _, s := range strings.Split(p, "/") {
		if len(s) > 255 {
			return false
		}
	}
	return true
}

var traits sync.Map // 装置の番号 → [2]bool{大文字と小文字を区別しない, 実行権を付け外しできる}

// traitsOf は、ファイルシステムの性質を、一時ファイルで試して調べます（装置ごとに 1 回）。
func traitsOf(dir string) (fold, exec bool) {
	fi, err := os.Stat(dir)
	if err != nil {
		return false, true
	}
	dev := deviceOf(fi)
	if v, ok := traits.Load(dev); ok {
		t := v.([2]bool)
		return t[0], t[1]
	}
	name := filepath.Join(dir, "~traits-"+strconv.Itoa(os.Getpid())+tempMark)
	if err := os.WriteFile(name, nil, 0o600); err != nil {
		return false, true // 書けない置き場所：次に見るときに、もう一度試す
	}
	defer os.Remove(name)
	_, err = os.Lstat(filepath.Join(dir, strings.ToUpper(filepath.Base(name))))
	fold = err == nil
	mode := func(m os.FileMode) os.FileMode {
		_ = os.Chmod(name, m)
		st, err := os.Lstat(name)
		if err != nil {
			return 0
		}
		return st.Mode().Perm() & 0o100
	}
	exec = mode(0o700) != 0 && mode(0o600) == 0
	traits.Store(dev, [2]bool{fold, exec})
	return fold, exec
}

// DriveID は、置き場所のあるファイルシステムの識別です（POL-0151-DRIVE-LOST）。
type DriveID struct {
	Home      string                            // tomonari の状態のフォルダー
	MountInfo func() ([]byte, error)            // マウントの一覧
	UUIDs     func() (map[string]string, error) // 装置のファイル → UUID
	Device    func(p string) (uint64, bool)     // 装置の番号
	Resolve   func(p string) string             // 装置の別名（/dev/mapper など）を、元の名前に直す。nil なら直さない
}

// Of は、識別を返します。取れなければ known=false です。
func (d DriveID) Of(p string) (string, bool) {
	dev, ok := d.Device(p)
	if !ok {
		return "", false
	}
	home, ok := d.Device(d.Home)
	same := ok && home == dev
	b, err := d.MountInfo()
	if err != nil {
		if same {
			return "home", true
		}
		return "", false
	}
	source, kind, part := mountOf(b, p)
	if same { // 同じファイルシステムの別の部分をマウントした場所（bind マウント）は、外れると状態のフォルダーと同じ場所になる
		if _, _, h := mountOf(b, d.Home); h != part {
			return "home:" + part, true
		}
		return "home", true
	}
	if !strings.HasPrefix(source, "/dev/") {
		return "", false
	}
	uuids, err := d.UUIDs()
	if err != nil {
		return "", false
	}
	id := uuids[source]
	if id == "" && d.Resolve != nil {
		id = uuids[d.Resolve(source)] // LUKS・LVM の装置は別名で出る
	}
	if id == "" {
		return "", false
	}
	if part != "/" { // btrfs のサブボリュームなど：同じ UUID の別の部分と区別する
		id += ":" + part
	}
	return kind + ":" + id, true
}

// mountOf は、p のあるマウントの元の装置・種類・ファイルシステムの中の部分です。同じ場所に重ねてあれば、後のものを使います。
func mountOf(info []byte, p string) (source, kind, part string) {
	best := -1
	for _, line := range strings.Split(string(info), "\n") {
		left, right, ok := strings.Cut(line, " - ")
		l, r := strings.Fields(left), strings.Fields(right)
		if !ok || len(l) < 5 || len(r) < 2 {
			continue
		}
		at := unescapeMount(l[4])
		if p != at && !strings.HasPrefix(p, strings.TrimSuffix(at, "/")+"/") || len(at) < best {
			continue
		}
		best, kind, source, part = len(at), r[0], unescapeMount(r[1]), unescapeMount(l[3])
	}
	return source, kind, part
}

func unescapeMount(s string) string {
	return strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(s)
}

func uuidsByDevice() (map[string]string, error) {
	const dir = "/dev/disk/by-uuid"
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, d := range ents {
		if dev, err := filepath.EvalSymlinks(filepath.Join(dir, d.Name())); err == nil {
			out[dev] = d.Name()
		}
	}
	return out, nil
}

// Drive は、置き場所のあるファイルシステムの識別です。
func (f OSFS) Drive(root string) (string, bool) {
	d := DriveID{Home: realNearest(f.Home), UUIDs: uuidsByDevice,
		Resolve: func(p string) string {
			if real, err := filepath.EvalSymlinks(p); err == nil {
				return real
			}
			return p
		},
		MountInfo: func() ([]byte, error) { return os.ReadFile("/proc/self/mountinfo") },
		Device: func(p string) (uint64, bool) {
			fi, err := os.Stat(p)
			if err != nil {
				return 0, false
			}
			return deviceOf(fi), true
		}}
	return d.Of(realNearest(f.native(root)))
}
