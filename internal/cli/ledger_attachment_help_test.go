package cli

import (
	"strings"
	"testing"
)

func TestHelpNamesTheStoreAttachmentRebase(t *testing.T) {
	isolate(t)
	must(t, "init")
	for _, args := range [][]string{
		{"help", "ledger-store"},
		{"ledger", "--help"},
		{"ledger", "pull", "--help"},
	} {
		out := strings.ReplaceAll(strings.Join(strings.Fields(must(t, args...)), " "), "`", "")
		name := strings.Join(args, " ")
		for _, want := range []string{
			"attachment.added by another session",
			"neither on the shared chain up to the fork nor attached by a local event past it",
			"a status transition included",
			"already on the chain",
			"already on the chain up to the fork",
			"no local gate ran past the fork",
			"gate.start",
			"gate.run",
			"a local event past the fork also attaches",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("satelle %s does not say %q:\n%s", name, want, out)
			}
		}
		if i := strings.Index(out, "already on the chain"); i < 0 || !strings.Contains(out[i:], "conflict") {
			t.Errorf("satelle %s does not call a store attachment of a name already on the chain a conflict:\n%s", name, out)
		}
		if i := strings.Index(out, "a local event past the fork also attaches"); i < 0 || !strings.Contains(out[i:], "conflict") {
			t.Errorf("satelle %s does not call a store attachment of a name a local event also attaches a conflict:\n%s", name, out)
		}
	}
}
