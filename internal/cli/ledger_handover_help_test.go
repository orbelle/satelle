package cli

import (
	"strings"
	"testing"
)

func TestHelpNamesTheHandoverRebase(t *testing.T) {
	isolate(t)
	must(t, "init")
	full := []string{
		"local attachment.added of a name not on the store chain",
		"operator attachment",
		"item.transitioned",
		"no moved_state",
		"seat release of this session",
		"seat.released or seat.bound of the same session",
	}
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"help", "ledger-store"}, full},
		{[]string{"ledger", "pull", "--help"}, full},
		{[]string{"ledger", "--help"}, []string{"seat releases of this session", "item.transitioned", "moved_state"}},
	} {
		out := strings.ReplaceAll(strings.Join(strings.Fields(must(t, tc.args...)), " "), "`", "")
		name := strings.Join(tc.args, " ")
		for _, want := range tc.want {
			if !strings.Contains(out, want) {
				t.Errorf("satelle %s does not say %q:\n%s", name, want, out)
			}
		}
		if strings.Contains(out, "except beside a bind of the same session") {
			t.Errorf("satelle %s still says a seat release passes all but a bind:\n%s", name, out)
		}
	}
}
