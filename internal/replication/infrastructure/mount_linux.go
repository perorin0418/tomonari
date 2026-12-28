//go:build linux

package infrastructure

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// MountOf は、設定ファイルのフォルダー（無ければ、いちばん近くにある上のフォルダー）を含むマウントを、
// /proc/self/mountinfo から求めます（INV-0148）。
func (f OSFS) MountOf(p string) (domain.MountRecord, bool, error) {
	d := filepath.Dir(filepath.Clean(f.native(p)))
	for {
		fi, err := os.Stat(d)
		if err == nil && fi.IsDir() {
			break
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return domain.MountRecord{}, false, err // 読めない（権限・入出力の誤りなど）
		}
		up := filepath.Dir(d)
		if up == d {
			break
		}
		d = up
	}
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return domain.MountRecord{}, false, err
	}
	m, ok := mountContaining(string(b), d)
	if !ok {
		return domain.MountRecord{}, false, errors.New("置き場所を含むマウントが見つかりません")
	}
	return m, true, nil
}
