package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const trWorkflow = `name = "tr"
[states.one]
start = true
[states.two]
terminal = true
[[transition]]
from = ["one"]
to = "two"
request = { class = "%s", role = "ops" }
`

func trSetup(t *testing.T, class string) string {
	t.Helper()
	dir := isolate(t)
	must(t, "init")
	signInAs(t, "ada@example.com", "Ada")
	declareClass(t, "approval", "title = \"Approval\"\n[roles]\nops = [\"ada@example.com\"]\n")
	p := filepath.Join(dir, ".satelle", "workflows", "tr.toml")
	if err := os.WriteFile(p, []byte(strings.Replace(trWorkflow, "%s", class, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func presentTR(t *testing.T, id string) (string, error) {
	t.Helper()
	return run(t, "", "story", "set", id, "--status", "two", "--session", "s-1")
}

func TestSetStatusOpensTransitionRequest(t *testing.T) {
	trSetup(t, "approval")
	id := createID(t, "story", "create", "--title", "ship", "--workflow", "tr")
	_, err := presentTR(t, id)
	if err == nil || ExitCodeOf(err) != ExitBlocked {
		t.Fatalf("presenting a transition with a request: %v", err)
	}
	rows := listRequests(t)
	if len(rows) != 1 || rows[0].Transition == nil || !rows[0].Blocks {
		t.Fatalf("request rows %+v", rows)
	}
	req := rows[0].ID
	hasAll(t, "story set", err.Error(), req, "role:ops", "--for request:"+req)
	if got := storyStatus(t, id); got != "one" {
		t.Errorf("the item moved to %s", got)
	}
}

func TestSetStatusAfterRejectAndApprove(t *testing.T) {
	trSetup(t, "approval")
	id := createID(t, "story", "create", "--title", "ship", "--workflow", "tr")
	presentTR(t, id)
	first := listRequests(t)[0].ID
	must(t, "request", "answer", first, "--option", "reject")
	_, err := presentTR(t, id)
	if err == nil || ExitCodeOf(err) != ExitBlocked {
		t.Fatalf("after reject all: %v", err)
	}
	hasAll(t, "story set after reject", err.Error(), first, "answered reject by ada@example.com")
	if got := storyStatus(t, id); got != "one" {
		t.Errorf("a rejected move left the item at %s", got)
	}
	if _, err := presentTR(t, id); err == nil || ExitCodeOf(err) != ExitBlocked {
		t.Fatalf("the next presentation: %v", err)
	}
	rows := listRequests(t)
	second := rows[len(rows)-1].ID
	if second == first {
		t.Fatalf("no new request after reject all: %+v", rows)
	}
	must(t, "request", "answer", second, "--option", "approve")
	if _, err := presentTR(t, id); err != nil {
		t.Fatalf("after approve: %v", err)
	}
	if got := storyStatus(t, id); got != "two" {
		t.Errorf("an approved move left the item at %s", got)
	}
}

func TestValidateRefusesUndeclaredTransitionClass(t *testing.T) {
	trSetup(t, "nope")
	_, err := run(t, "", "validate")
	if err == nil || !strings.Contains(err.Error(), `workflow tr: transition one -> two: request names class "nope", which is not declared`) {
		t.Fatalf("validate: %v", err)
	}
}
