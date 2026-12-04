package cli

import (
	"strings"
	"testing"
)

func TestHelpNamesTheQueueSettingsRewriteRebase(t *testing.T) {
	isolate(t)
	must(t, "init")
	for _, args := range [][]string{
		{"help", "ledger-store"},
		{"help", "queues"},
		{"ledger", "--help"},
		{"ledger", "pull", "--help"},
	} {
		out := strings.Join(strings.Fields(must(t, args...)), " ")
		name := strings.Join(args, " ")
		for _, want := range []string{"only setting rewrites already on the local chain", "re-based"} {
			if !strings.Contains(out, want) {
				t.Errorf("satelle %s does not say %q:\n%s", name, want, out)
			}
		}
		if args[1] == "queues" && strings.Contains(out, "is refused like any other") {
			t.Errorf("satelle help queues still says a fork with a local queue add or fire is refused:\n%s", out)
		}
	}
}
