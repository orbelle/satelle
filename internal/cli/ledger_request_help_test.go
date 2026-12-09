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

func TestHelpNamesTheStoreAnswerCommute(t *testing.T) {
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
			"store request.answered or request.noted",
			"a request.withdrawn timestamped after the store's answer",
			"the same option and terminal proof",
			"relayed, independent or unverified",
			"a different option",
			"timestamped before the store's answer",
			"opened, amended, actioned or assessed of that request",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("satelle %s does not say %q:\n%s", name, want, out)
			}
		}
		if i := strings.Index(out, "relayed, independent or unverified"); i < 0 || !strings.Contains(out[i:], "conflict") {
			t.Errorf("satelle %s does not call a relayed, independent or unverified answer a conflict:\n%s", name, out)
		}
	}
}

func TestHelpNamesTheRepeatedAnswerRule(t *testing.T) {
	isolate(t)
	must(t, "init")
	flat := func(args ...string) string {
		return strings.ReplaceAll(strings.Join(strings.Fields(must(t, args...)), " "), "`", "")
	}
	for _, args := range [][]string{
		{"help", "ledger-store"},
		{"ledger", "--help"},
		{"ledger", "pull", "--help"},
	} {
		out := flat(args...)
		for _, want := range []string{
			"a local request.actioned of that request passes a store request.answered that repeats the folded answer of its request",
			"same option, body, comment, answerer and proof, and no act",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("satelle %s does not say %q:\n%s", strings.Join(args, " "), want, out)
			}
		}
	}
	out := flat("help", "requests")
	for _, want := range []string{
		"ignores a request.answered that repeats the standing answer of its request",
		"same option, body, comment, answerer and proof, and no act",
		"does not supersede",
		"a request.actioned naming the standing answer still counts",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("satelle help requests does not say %q:\n%s", want, out)
		}
	}
}
