//go:build linux

package procgroup

func parents() map[int]int {
	tab, err := Table()
	if err != nil {
		return nil
	}
	out := make(map[int]int, len(tab))
	for _, e := range tab {
		out[e.PID] = e.PPID
	}
	return out
}
