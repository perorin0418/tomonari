package infrastructure

import (
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	comdlg32                 = windows.NewLazySystemDLL("comdlg32.dll")
	procGetOpenFileName      = comdlg32.NewProc("GetOpenFileNameW")
	procCommDlgExtendedError = comdlg32.NewProc("CommDlgExtendedError")
	procGetForegroundWindow  = user32.NewProc("GetForegroundWindow")
)

// openFileName は、OPENFILENAMEW です。
type openFileName struct {
	Size            uint32
	Owner, Instance uintptr
	Filter, Custom  *uint16
	MaxCustom       uint32
	FilterIndex     uint32
	File            *uint16
	MaxFile         uint32
	FileTitle       *uint16
	MaxFileTitle    uint32
	InitialDir      *uint16
	Title           *uint16
	Flags           uint32
	Offset, Ext     uint16
	DefExt          *uint16
	CustData, Hook  uintptr
	Template        *uint16
	Reserved        uintptr
	Reserved2       uint32
	FlagsEx         uint32
}

// PickFile は、ファイルを選ぶ窓を画面の前に出し、選んだファイルのパスを返します。やめたら空です。
// まだ無いファイルも、名前を打てば選べます（新しい PC では、設定ファイルがまだ無いことがあるため）。
func PickFile() (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err == nil {
		defer windows.CoUninitialize()
	}
	const (
		hideReadOnly = 0x4
		noChangeDir  = 0x8
		pathExists   = 0x800
		explorer     = 0x80000
		noRecent     = 0x02000000
		showHidden   = 0x10000000 // .claude などの隠しフォルダーも選べるように
	)
	path := make([]uint16, 32768)
	owner, _, _ := procGetForegroundWindow.Call()
	o := openFileName{Owner: owner, File: &path[0], MaxFile: uint32(len(path)),
		Title: windows.StringToUTF16Ptr("同期する設定ファイルを選ぶ"), Flags: hideReadOnly | noChangeDir | pathExists | explorer | noRecent | showHidden}
	o.Size = uint32(unsafe.Sizeof(o))
	if r, _, _ := procGetOpenFileName.Call(uintptr(unsafe.Pointer(&o))); r == 0 {
		if code, _, _ := procCommDlgExtendedError.Call(); code != 0 {
			return "", fmt.Errorf("ファイルを選ぶ窓を開けません（0x%x）。パスを欄に書いてください", code)
		}
		return "", nil
	}
	runtime.KeepAlive(path)
	return windows.UTF16ToString(path), nil
}
