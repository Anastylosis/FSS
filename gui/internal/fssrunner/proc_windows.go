//go:build windows

package fssrunner

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

// Without these a console window flashes up for every fss call.
func setProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

func killTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}
