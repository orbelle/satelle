//go:build windows

package procgroup

func parents() map[int]int {
	pp := parentPIDs()
	if pp == nil {
		return nil
	}
	out := make(map[int]int, len(pp))
	for pid, ppid := range pp {
		out[int(pid)] = int(ppid)
	}
	return out
}
