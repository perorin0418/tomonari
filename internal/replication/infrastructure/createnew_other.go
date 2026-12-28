//go:build !windows

package infrastructure

import (
	"errors"
	"os"
	"syscall"
)

// nameIfAbsent は、別名のファイルにハードリンクで本当の名前を付けます。ハードリンクが使えない（EXDEV・EPERM・ENOTSUP）
// ときは excl を返し、無いときだけ作る形で開いて書かせます。
func nameIfAbsent(tmp, n string) (excl bool, err error) {
	err = os.Link(tmp, n)
	if errors.Is(err, syscall.EXDEV) || errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EOPNOTSUPP) {
		return true, nil
	}
	return false, err
}
