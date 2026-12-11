//go:build darwin

package procgroup

import "golang.org/x/sys/unix"

func parents() map[int]int {
	kps, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil
	}
	out := make(map[int]int, len(kps))
	for _, kp := range kps {
		if kp.Proc.P_pid == 0 || kp.Proc.P_stat == zombie {
			continue
		}
		out[int(kp.Proc.P_pid)] = int(kp.Eproc.Ppid)
	}
	return out
}
