//go:build linux

package infrastructure

import (
	"os"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// MountOf は、設定ファイルのフォルダー（無ければ、いちばん近くにある上のフォルダー）を含むマウントを、
// /proc/self/mountinfo から求めます（INV-0148）。
func (f OSFS) MountOf(p string) (domain.MountRecord, bool, error) {
	return mountOfPath(f.native(p), func() ([]byte, error) { return os.ReadFile("/proc/self/mountinfo") })
}
