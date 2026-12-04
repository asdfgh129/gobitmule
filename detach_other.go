//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// setDetached starts the daemon in a new session on Unix-like hosts.
func setDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
