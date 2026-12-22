package infrastructure

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procGetConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
	procFreeConsole           = kernel32.NewProc("FreeConsole")
)

// OwnConsole は、自分だけの端末の窓で開かれたか（エクスプローラーやログイン時のタスクから開いた）です。
// 端末から打ったときは、端末のシェルも同じ窓を使っているので、2 つ以上になります。
func OwnConsole() bool {
	var ids [2]uint32
	n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids)))
	return n == 1
}

// FreeConsole は、自分の端末の窓を手放します（窓が消える）。
func FreeConsole() { procFreeConsole.Call() }

// OpenFile は、既定のアプリでファイルを開きます。
func OpenFile(path string) error {
	file, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, windows.StringToUTF16Ptr("open"), file, nil, nil, windows.SW_SHOWNORMAL)
}
