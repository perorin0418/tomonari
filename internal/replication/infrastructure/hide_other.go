//go:build !windows

package infrastructure

import "os/exec"

// hideWindow は、Windows だけで要ります。
func hideWindow(*exec.Cmd) {}
