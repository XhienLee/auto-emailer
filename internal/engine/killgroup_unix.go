//go:build !windows

package engine

import (
	"os/exec"
	"syscall"
)

// killGroup makes a timeout stop LibreOffice's helper processes too, not just its launcher.
func killGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
