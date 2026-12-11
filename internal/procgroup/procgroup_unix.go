//go:build !windows

package procgroup

import (
	"os/exec"
	"syscall"
)

func Set(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func Kill(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	pid := cmd.Process.Pid
	kids := descendants(pid, parents(), nil)
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if err != nil {
		err = cmd.Process.Kill()
	}
	for _, k := range kids {
		_ = syscall.Kill(k, syscall.SIGKILL)
	}
	return err
}
