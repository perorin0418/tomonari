package infrastructure

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// hideWindow は、画面を持たない常駐から動かす命令が、黒い端末の窓を開かないようにします。
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}
