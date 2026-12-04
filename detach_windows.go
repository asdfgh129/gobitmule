//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// CREATE_NEW_CONSOLE is 0x10 in winbase.h; Go's syscall package does not
// expose the named constant, so keep the documented value here.
const createNewConsole = 0x00000010

// setDetached gives the daemon its own console so it outlives the helper shell.
func setDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewConsole}
}
