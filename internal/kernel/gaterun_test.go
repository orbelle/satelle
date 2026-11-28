package kernel

import (
	"testing"

	"github.com/bobmcallan/satelle/internal/workflow"
)

func TestGateRef(t *testing.T) {
	k := &Kernel{}
	k.Workflows = map[string]*workflow.Workflow{"delivery": {}, "x/delivery": {}, "a": {}}
	for _, c := range []struct {
		ref, wf, gate string
		ok            bool
	}{
		{"x/delivery/format-vet", "x/delivery", "format-vet", true},
		{"delivery/format-vet", "delivery", "format-vet", true},
		{"a/b/c", "a", "b/c", true},
		{"ghost/g", "ghost", "g", true},
		{"nogate", "", "", false},
		{"/g", "", "", false},
		{"wf/", "", "", false},
	} {
		wf, gate, ok := k.GateRef(c.ref)
		if wf != c.wf || gate != c.gate || ok != c.ok {
			t.Errorf("%q: %q %q %v, want %q %q %v", c.ref, wf, gate, ok, c.wf, c.gate, c.ok)
		}
	}
}
