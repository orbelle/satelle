//go:build !windows

package procgroup

import (
	"syscall"
	"testing"
)

func ownGroup() { _ = syscall.Setpgid(0, 0) }

func assertSeparateGroup(t *testing.T, parent, child int) {
	t.Helper()
	cg, err := syscall.Getpgid(child)
	if err != nil {
		t.Fatalf("getpgid(%d): %v", child, err)
	}
	pg, err := syscall.Getpgid(parent)
	if err != nil {
		t.Fatalf("getpgid(%d): %v", parent, err)
	}
	if cg != child || cg == pg {
		t.Fatalf("child %d is in group %d, parent %d in group %d: want the child in its own group", child, cg, parent, pg)
	}
}
