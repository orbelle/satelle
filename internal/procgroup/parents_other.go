//go:build !linux && !darwin && !windows

package procgroup

func parents() map[int]int { return nil }
