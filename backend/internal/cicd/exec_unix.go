//go:build !windows

package cicd

import (
	"os/exec"
	"syscall"
)

// killGroup makes cancellation stop the whole process tree (docker CLI
// plugins such as buildx and compose run as children).
func killGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
