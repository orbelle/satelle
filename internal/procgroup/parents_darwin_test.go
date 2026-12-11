//go:build darwin

package procgroup

import (
	"os"
	"testing"
)

func TestParentsMapsThisProcess(t *testing.T) {
	if got := parents()[os.Getpid()]; got != os.Getppid() {
		t.Errorf("parents()[%d] = %d, want %d", os.Getpid(), got, os.Getppid())
	}
}
