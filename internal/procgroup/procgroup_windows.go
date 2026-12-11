//go:build windows

package procgroup

import (
	"os/exec"

	"golang.org/x/sys/windows"
)

func Set(_ *exec.Cmd) {}

func Kill(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	kids := descendants(cmd.Process.Pid, parents(), func(child, parent int) bool {
		_, ps := ProbeIdentity(parent)
		_, cs := ProbeIdentity(child)
		return ps != "" && !newer(ps, cs)
	})
	err := cmd.Process.Kill()
	for _, k := range kids {
		h, herr := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(k))
		if herr != nil {
			continue
		}
		_ = windows.TerminateProcess(h, 1)
		_ = windows.CloseHandle(h)
	}
	return err
}
