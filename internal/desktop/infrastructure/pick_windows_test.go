package infrastructure

import (
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 本物の Windows で、フォルダーを選ぶ窓を用意でき、フォルダーだけを選ぶ設定になる（窓は出さない）。
func TestFolderDialog(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err == nil {
		defer windows.CoUninitialize()
	}
	d, err := newFolderDialog()
	if err != nil {
		t.Fatal(err)
	}
	defer d.release()
	var opt uint32
	hr := d.call(dialogGetOptions, uintptr(unsafe.Pointer(&opt)))
	t.Logf("実際: 結果=0x%x、設定=0x%x", uint32(hr), opt)
	if int32(hr) < 0 || opt&0x20 == 0 || opt&0x10000000 == 0 {
		t.Fatal("フォルダーを選ぶ設定になっていません")
	}
}
