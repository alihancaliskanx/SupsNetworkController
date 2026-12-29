//go:build !windows

package tor

import (
	"os/exec"
	"syscall"
)

func configureTorDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func torProcessAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

func terminateTorProcess(pid int) error {
	return syscall.Kill(pid, syscall.SIGTERM)
}
