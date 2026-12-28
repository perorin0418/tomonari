//go:build windows

package infrastructure

import (
	"errors"
	"io/fs"

	"golang.org/x/sys/windows"
)

// nameIfAbsent は、別名のファイルを、上書きしない名前の付け替え（MOVEFILE_REPLACE_EXISTING なしの MoveFileEx）で
// 本当の名前にします。同じ名前のファイルがあれば fs.ErrExist を返します。
func nameIfAbsent(tmp, n string) (excl bool, err error) {
	from, err := windows.UTF16PtrFromString(tmp)
	if err != nil {
		return false, err
	}
	to, err := windows.UTF16PtrFromString(n)
	if err != nil {
		return false, err
	}
	err = windows.MoveFileEx(from, to, 0)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_FILE_EXISTS) {
		return false, fs.ErrExist
	}
	return false, err
}
