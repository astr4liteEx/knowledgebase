//go:build unix

package cli

import (
	"os/exec"
	"syscall"
)

// setProcessGroup puts a --describe child in its own process group and
// kills the whole group at the timeout, so a script's children die with it.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
