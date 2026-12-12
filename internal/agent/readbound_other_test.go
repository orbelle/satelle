//go:build !linux

package agent

import (
	"runtime"
	"testing"

	"github.com/bobmcallan/satelle/internal/integration/claude"
)

func TestReadBoundNotAppliedOffLinux(t *testing.T) {
	launch, note := readBound(claude.Dispatch{}, Request{ReadBound: []string{t.TempDir()}}, "claude")
	if launch != nil || note != "not applied: no mount namespace on "+runtime.GOOS {
		t.Fatalf("launch %q note %q", launch, note)
	}
}
