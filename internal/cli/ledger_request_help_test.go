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
		for _, want := range []string{"request event", "answered", "actioned", "a request event of the same request"} {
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

func TestLedgerHelpNamesRequestActioned(t *testing.T) {
	isolate(t)
	must(t, "init")
	for _, args := range [][]string{{"ledger", "--help"}, {"ledger", "pull", "--help"}, {"ledger", "append", "--help"}, {"help", "ledger-store"}} {
		out := strings.Join(strings.Fields(must(t, args...)), " ")
		if !strings.Contains(out, "actioned") {
			t.Errorf("satelle %s does not name request.actioned:\n%s", strings.Join(args, " "), out)
		}
	}
	if out := must(t, "ledger", "append", "--help"); !strings.Contains(out, "request.actioned") {
		t.Errorf("satelle ledger append --help does not name request.actioned among the refused kinds:\n%s", out)
	}
}
