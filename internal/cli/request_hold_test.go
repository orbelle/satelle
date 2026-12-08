package cli

import (
	"strings"
	"testing"
)

const holdClass = "title = \"Hold\"\nblocks = true\n"

func TestBlockingRequestHoldsSetAndPerform(t *testing.T) {
	id := answerSetup(t, map[string]string{"hold": holdClass})
	req := openWithBody(t, id, "hold", optionsBody, "--to", "ada@example.com")
	if r := requestRow(t, req); !r.Blocks {
		t.Errorf("request list --json row lacks blocks: %+v", r)
	}
	for _, args := range [][]string{
		{"story", "set", id, "--status", "done"},
		{"story", "perform", id},
	} {
		_, err := run(t, "", args...)
		if err == nil || ExitCodeOf(err) != ExitError {
			t.Fatalf("%v on a held item: %v", args, err)
		}
		hasAll(t, strings.Join(args, " "), err.Error(), req, "ada@example.com", "--for request:"+req)
	}
	if got := storyStatus(t, id); got != "backlog" {
		t.Errorf("a held item moved to %s", got)
	}
	must(t, "request", "withdraw", req)
	must(t, "story", "set", id, "--status", "done")
	if got := storyStatus(t, id); got != "done" {
		t.Errorf("after the withdrawal the item is %s, want done", got)
	}
}

func TestShippedSessionTemplateNamesBlockingRequests(t *testing.T) {
	isolate(t)
	out := must(t, "init", "--print", ".satelle/session.md")
	if !strings.Contains(out, "an open request of a blocking class") {
		t.Errorf("init --print .satelle/session.md lacks the blocking-request case:\n%s", out)
	}
}
