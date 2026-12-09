//go:build windows

package engine

import "os/exec"

func killGroup(cmd *exec.Cmd) {}
