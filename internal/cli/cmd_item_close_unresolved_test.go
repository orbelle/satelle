package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/item"
)

func goneWorkflowFixture(t *testing.T, seats ...string) (string, string) {
	t.Helper()
	dir, _ := repoRemoveRegistered(t)
	writePart(t, dir)
	must(t, "validate")
	commitTree(t, dir, "onboard r")
	id := createID(t, "story", "create", "--title", "t", "--workflow", "r/delivery", "--repo", "r")
	for _, s := range seats {
		must(t, "story", "seat", id, "--session", s)
	}
	if err := os.RemoveAll(filepath.Join(dir, ".satelle", "repos", "r")); err != nil {
		t.Fatal(err)
	}
	commitTree(t, dir, "remove the part of r")
	return dir, id
}

func chainLen(t *testing.T, id string) int {
	t.Helper()
	_, evs := readChain(t, id)
	return len(evs)
}

func TestCloseUnresolvedMovesToALastCommittedTerminalState(t *testing.T) {
	dir, id := goneWorkflowFixture(t)
	definition := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD^"))
	if _, err := run(t, "", "story", "set", id, "--status", "cancelled"); err == nil || !strings.Contains(err.Error(), "--reason <text>") {
		t.Errorf("--status without --reason on a gone workflow: %v", err)
	}
	out := must(t, "story", "set", id, "--status", "cancelled", "--reason", "part moved")
	if !strings.Contains(out, id+": intake -> cancelled") || !strings.Contains(out, "as last committed at "+definition[:12]) {
		t.Errorf("output:\n%s", out)
	}
	_, evs := readChain(t, id)
	last := evs[len(evs)-1]
	var m item.Move
	if err := last.Decode(&m); err != nil || last.Kind != item.KindTransitioned {
		t.Fatalf("last event %s: %v", last.Kind, err)
	}
	if !m.Terminal || m.Reason != "part moved" || m.Definition != definition || m.From != "intake" || m.To != "cancelled" {
		t.Errorf("move recorded %+v, want terminal, the reason and definition %s", m, definition)
	}
	for _, e := range evs[1:] {
		if e.Kind == item.KindGateStart || e.Kind == item.KindGateRun {
			t.Errorf("a gate ran: %s", e.Kind)
		}
	}
	if it, err := item.Fold(evs); err != nil || !it.TerminalMark || it.Status != "cancelled" {
		t.Errorf("the folded item does not carry the terminal mark of the move: %+v, %v", it, err)
	}
	var rows []listRow
	if err := json.Unmarshal([]byte(must(t, "story", "list", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rows {
		if r.ID == id {
			found = true
			if !r.Terminal || r.Status != "cancelled" {
				t.Errorf("list row %+v, want terminal cancelled", r)
			}
		}
	}
	if !found {
		t.Errorf("%s not listed", id)
	}
}

func TestCloseUnresolvedRefusesANonTerminalStateNamingTheTerminals(t *testing.T) {
	dir, id := goneWorkflowFixture(t)
	definition := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD^"))
	before := chainLen(t, id)
	_, err := run(t, "", "story", "set", id, "--status", "nowhere", "--reason", "x")
	if err == nil {
		t.Fatal("moved to a state that is not terminal")
	}
	for _, want := range []string{"not a terminal state", "its terminal states: cancelled", definition[:12]} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal lacks %q: %v", want, err)
		}
	}
	if got := chainLen(t, id); got != before {
		t.Errorf("a refusal appended %d events", got-before)
	}
}

func TestCloseUnresolvedRefusesASeatedItem(t *testing.T) {
	_, id := goneWorkflowFixture(t, "s-9")
	before := chainLen(t, id)
	_, err := run(t, "", "story", "set", id, "--status", "cancelled", "--reason", "x")
	if err == nil || !strings.Contains(err.Error(), "holds a seat") || !strings.Contains(err.Error(), "release "+id+" --session s-9") {
		t.Errorf("a seated item: %v", err)
	}
	if got := chainLen(t, id); got != before {
		t.Errorf("the seated refusal appended %d events", got-before)
	}
}

func TestCloseUnresolvedRefusesWhenNoDefinitionIsCommitted(t *testing.T) {
	dir, _ := repoRemoveRegistered(t)
	writePart(t, dir)
	id := createID(t, "story", "create", "--title", "t", "--workflow", "r/delivery", "--repo", "r")
	if err := os.RemoveAll(filepath.Join(dir, ".satelle", "repos", "r")); err != nil {
		t.Fatal(err)
	}
	before := chainLen(t, id)
	_, err := run(t, "", "story", "set", id, "--status", "cancelled", "--reason", "x")
	if err == nil || !strings.Contains(err.Error(), "no committed definition") || !strings.Contains(err.Error(), "no terminal state found") {
		t.Errorf("no committed definition: %v", err)
	}
	if got := chainLen(t, id); got != before {
		t.Errorf("a refusal appended %d events", got-before)
	}
}

func TestCloseUnresolvedRefusesAnAgentSession(t *testing.T) {
	_, id := goneWorkflowFixture(t)
	before := chainLen(t, id)
	for _, args := range [][]string{
		{"story", "set", id, "--status", "cancelled", "--reason", "x", "--session", "s-1"},
		{"story", "set", id, "--status", "cancelled", "--session", "s-1"},
	} {
		_, err := run(t, "", args...)
		if err == nil || !strings.Contains(err.Error(), "a person moves an item whose workflow does not resolve") || !strings.Contains(err.Error(), "agent session (s-1)") {
			t.Errorf("%v: %v", args, err)
		}
	}
	if got := chainLen(t, id); got != before {
		t.Errorf("a refused session appended %d events", got-before)
	}
}

func TestStatusOnAResolvingWorkflowRunsItsTransition(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	writePlanWorkflow(t, dir)
	id := createID(t, "story", "create", "--title", "t", "--workflow", "planned")
	if out := must(t, "story", "set", id, "--status", "st-plan"); !strings.Contains(out, "-> st-plan") {
		t.Errorf("the transition did not move:\n%s", out)
	}
	before := chainLen(t, id)
	_, err := run(t, "", "story", "set", id, "--status", "st-build", "--reason", "x")
	if err == nil || !strings.Contains(err.Error(), "--reason applies only to an item whose workflow does not resolve") {
		t.Errorf("--reason on a resolving workflow: %v", err)
	}
	if _, err := run(t, "", "story", "set", id, "--reason", "x"); err == nil || !strings.Contains(err.Error(), "only with --status") {
		t.Errorf("--reason without --status: %v", err)
	}
	if _, err := run(t, "", "story", "set", id, "--status", "st-build", "--reason", "x", "--title", "y"); err == nil || !strings.Contains(err.Error(), "--title") {
		t.Errorf("--reason with a field flag: %v", err)
	}
	if got := chainLen(t, id); got != before {
		t.Errorf("a refusal appended %d events", got-before)
	}
}

func TestSetHelpStatesTheUnresolvedClose(t *testing.T) {
	isolate(t)
	for _, kind := range []string{"task", "story"} {
		out := strings.Join(strings.Fields(must(t, kind, "set", "--help")), " ")
		for _, want := range []string{"whose workflow does not resolve", "terminal state of its last committed workflow definition", "--reason", "outside any agent session", "an agent session is refused"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s set --help lacks %q", kind, want)
			}
		}
	}
}
