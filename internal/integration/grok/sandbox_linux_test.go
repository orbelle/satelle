package grok

import (
	"os"
	"testing"
)

func TestForeignSandboxIgnoresEnvMarker(t *testing.T) {
	names := []string{"__GROK_INSIDE_BWRAP", "GROK_SANDBOX"}
	for _, n := range names {
		t.Setenv(n, "")
		os.Unsetenv(n)
	}
	unset := ForeignSandbox()
	for _, n := range names {
		t.Setenv(n, "1")
	}
	if set := ForeignSandbox(); set != unset {
		t.Fatalf("env marker moved the detector: unset %v set %v", unset, set)
	}
	b, err := os.ReadFile("/proc/self/uid_map")
	if err != nil {
		if unset {
			t.Fatalf("unreadable uid_map counted as foreign: %v", err)
		}
		return
	}
	if want := !identityUIDMap(string(b)); unset != want {
		t.Fatalf("ForeignSandbox() = %v, uid_map %q wants %v", unset, b, want)
	}
}
