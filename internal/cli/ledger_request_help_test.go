package cli

import (
	"strings"
	"testing"
)

func TestHelpNamesTheRequestEventRebase(t *testing.T) {
	isolate(t)
	must(t, "init")
	for _, args := range [][]string{
		{"help", "ledger-store"},
		{"ledger", "--help"},
		{"ledger", "pull", "--help"},
	} {
		out := strings.Join(strings.Fields(must(t, args...)), " ")
		name := strings.Join(args, " ")
		for _, want := range []string{"request event", "answered", "a request event of the same request"} {
			if !strings.Contains(out, want) {
				t.Errorf("satelle %s does not say %q:\n%s", name, want, out)
			}
		}
		rest := out[strings.Index(out, "a request event of the same request"):]
		if !strings.Contains(rest, "conflict") {
			t.Errorf("satelle %s does not call a store request event of the same request a conflict:\n%s", name, out)
		}
	}
}
