package cli

import (
	"strings"
	"testing"
)

func TestHelpNamesTheDescriptiveUpdateRebase(t *testing.T) {
	isolate(t)
	must(t, "init")
	const fields = "title, body, criteria, tags, category, parent, assignees or assignee"
	for _, args := range [][]string{
		{"help", "ledger-store"},
		{"ledger", "--help"},
		{"ledger", "pull", "--help"},
	} {
		out := strings.ReplaceAll(strings.Join(strings.Fields(must(t, args...)), " "), "`", "")
		name := strings.Join(args, " ")
		i := strings.Index(out, fields)
		if i < 0 {
			t.Errorf("satelle %s does not name the descriptive fields %q:\n%s", name, fields, out)
			continue
		}
		rest := out[i:]
		for _, want := range []string{"status transition", "conflict", "both set"} {
			if !strings.Contains(rest, want) {
				t.Errorf("satelle %s does not say %q after the descriptive fields:\n%s", name, want, out)
			}
		}
	}
	for _, args := range [][]string{{"ledger", "status", "--help"}, {"help", "ledger-store"}} {
		out := strings.ReplaceAll(strings.Join(strings.Fields(must(t, args...)), " "), "`", "")
		if !strings.Contains(out, "diverged at <seq> (followed by : both set <fields>") && !strings.Contains(out, `diverged at <seq> (followed by ": both set <fields>"`) {
			t.Errorf("satelle %s does not show the annotated diverged state:\n%s", strings.Join(args, " "), out)
		}
		set, seated := strings.Index(out, "both set <fields>"), strings.Index(out, "both seated: this runtime's session")
		if seated < 0 || seated < set {
			t.Errorf("satelle %s does not describe the both seated suffix beside both set:\n%s", strings.Join(args, " "), out)
		}
	}
}
