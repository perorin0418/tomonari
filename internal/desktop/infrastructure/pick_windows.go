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
	procCoCreateInstance     = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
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

// フォルダーを選ぶ窓（IFileOpenDialog）と、選んだもの（IShellItem）の関数の番号です。ShObjIdl_core.idl の並びのとおりです。
const (
	dialogShow       = 3
	dialogSetOptions = 9
	dialogGetOptions = 10
	dialogSetTitle   = 17
	dialogGetResult  = 20
	itemDisplayName  = 5
)

var (
	classFileOpenDialog = windows.GUID{Data1: 0xDC1C5A9C, Data2: 0xE88A, Data3: 0x4DDE, Data4: [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	idFileOpenDialog    = windows.GUID{Data1: 0xD57C7288, Data2: 0xD4AD, Data3: 0x4768, Data4: [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
)

// newFolderDialog は、フォルダーを選ぶ窓を、出さずに用意します。使い終えたら release します。
func newFolderDialog() (*com, error) {
	const (
		inProcess   = 0x1
		noChangeDir = 0x8
		pickFolders = 0x20
		fileSystem  = 0x40
		pathExists  = 0x800
		noRecent    = 0x02000000
		showHidden  = 0x10000000 // .claude などの隠しフォルダーも選べるように
	)
	var d *com
	hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&classFileOpenDialog)), 0, inProcess,
		uintptr(unsafe.Pointer(&idFileOpenDialog)), uintptr(unsafe.Pointer(&d)))
	if err := comError("フォルダーを選ぶ窓の用意", hr); err != nil {
		return nil, err
	}
	var opt uint32
	if err := comError("フォルダーを選ぶ窓の設定の読み出し", d.call(dialogGetOptions, uintptr(unsafe.Pointer(&opt)))); err != nil {
		d.release()
		return nil, err
	}
	opt |= noChangeDir | pickFolders | fileSystem | pathExists | noRecent | showHidden
	if err := comError("フォルダーを選ぶ窓の設定", d.call(dialogSetOptions, uintptr(opt))); err != nil {
		d.release()
		return nil, err
	}
	d.call(dialogSetTitle, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("同期するフォルダーを選ぶ")))) // 題が付かなくても選べる
	return d, nil
}

// PickFolder は、フォルダーを選ぶ窓を画面の前に出し、選んだフォルダーのパスを返します。やめたら空です。
// まだ無いフォルダーは、窓の中の「新しいフォルダー」で作って選べます。
func PickFolder() (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err == nil {
		defer windows.CoUninitialize()
	}
	const (
		cancelled = 0x800704C7
		filePath  = 0x80058000 // SIGDN_FILESYSPATH
	)
	fail := func(err error) (string, error) {
		return "", fmt.Errorf("%w。パスを欄に書いてください", err)
	}
	d, err := newFolderDialog()
	if err != nil {
		return fail(err)
	}
	defer d.release()
	owner, _, _ := procGetForegroundWindow.Call()
	hr := d.call(dialogShow, owner)
	if uint32(hr) == cancelled {
		return "", nil
	}
	if err := comError("フォルダーを選ぶ窓", hr); err != nil {
		return fail(err)
	}
	var item *com
	if err := comError("選んだフォルダーの読み出し", d.call(dialogGetResult, uintptr(unsafe.Pointer(&item)))); err != nil {
		return fail(err)
	}
	defer item.release()
	var p *uint16
	if err := comError("選んだフォルダーのパスの読み出し", item.call(itemDisplayName, filePath, uintptr(unsafe.Pointer(&p)))); err != nil {
		return fail(err)
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(p))
	return windows.UTF16PtrToString(p), nil
}
