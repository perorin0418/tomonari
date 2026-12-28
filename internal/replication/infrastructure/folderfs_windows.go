package infrastructure

import (
	"errors"
	"io/fs"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

func deviceOf(fs.FileInfo) uint64       { return 0 } // 別のボリュームは、マウントポイント（再解析ポイント）として見分ける
func changedAt(fs.FileInfo) time.Time   { return time.Time{} }
func traitsOf(string) (fold, exec bool) { return true, false }
func validOSPath(p string) bool         { return validWindowsPath(p) }

func isReparse(fi fs.FileInfo) bool {
	d, ok := fi.Sys().(*syscall.Win32FileAttributeData)
	return ok && d.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 && fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0
}

// unreachable は、「無い」ではなく、届かないだけの誤りかです（ネットワークのフォルダー。Go は「無い」に数える）。
func unreachable(err error) bool { return errors.Is(err, windows.ERROR_BAD_NETPATH) }

func isBusy(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
