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
