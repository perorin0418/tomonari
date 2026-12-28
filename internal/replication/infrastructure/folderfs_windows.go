package infrastructure

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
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

// volumeOf は、ボリュームの種類とシリアル番号を取ります（試験で差し替える）。
var volumeOf = func(p string) (kind uint32, serial uint32, err error) {
	from, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return 0, 0, err
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	if err := windows.GetVolumePathName(from, &buf[0], uint32(len(buf))); err != nil {
		return 0, 0, err
	}
	kind = windows.GetDriveType(&buf[0])
	err = windows.GetVolumeInformation(&buf[0], nil, 0, &serial, nil, nil, nil, 0)
	return kind, serial, err
}

// Drive は、置き場所のあるボリュームの識別です。ネットワークのドライブは見分けられません（POL-0151-DRIVE-LOST）。
func (f OSFS) Drive(root string) (string, bool) {
	real, err := f.rootOf(root)
	if err != nil || strings.HasPrefix(filepath.VolumeName(real), `\\`) && !strings.HasPrefix(real, `\\?\`) {
		return "", false
	}
	kind, serial, err := volumeOf(realNearest(real))
	if err != nil || kind == windows.DRIVE_REMOTE || serial == 0 {
		return "", false
	}
	return fmt.Sprintf("volume:%08x", serial), true
}
