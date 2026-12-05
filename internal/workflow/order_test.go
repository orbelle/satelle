package workflow

import (
	"slices"
	"strings"
	"testing"
)

const ordered = `
[states.backlog]
start = true
[states.plan]
[states.build]
[states.blocked]
park = true
resumes = true
[states.cancelled]
terminal = true
[states.done]
terminal = true
[states.aside]

[[transition]]
from = ["*"]
to = "blocked"
[[transition]]
from = ["blocked"]
to = "@prior"
[[transition]]
from = ["backlog"]
to = "plan"
[[transition]]
from = ["plan"]
to = "build"
[[transition]]
from = ["plan"]
to = "aside"
[[transition]]
from = ["build"]
to = "done"
[[transition]]
from = ["*"]
to = "cancelled"
`

func TestStateNamesKeepsTheRouteSort(t *testing.T) {
	w, err := parse(t, ordered)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"backlog", "aside", "blocked", "build", "plan", "cancelled", "done"}
	if got := w.StateNames(); !slices.Equal(got, want) {
		t.Errorf("StateNames = %v, want %v", got, want)
	}
}

func TestDeclaredStatesFollowTheFile(t *testing.T) {
	w, err := parse(t, ordered)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"backlog", "plan", "build", "blocked", "cancelled", "done", "aside"}
	if got := w.DeclaredStates(); !slices.Equal(got, want) {
		t.Errorf("DeclaredStates = %v, want the file order %v", got, want)
	}
	lit := &Workflow{States: map[string]State{"zed": {}, "alp": {Start: true}, "mid": {}}}
	if got := lit.DeclaredStates(); !slices.Equal(got, []string{"alp", "mid", "zed"}) {
		t.Errorf("DeclaredStates of an unparsed workflow = %v, want name order", got)
	}
}

const orderA = `
[states.backlog]
start = true
[states.plan]
[states.in_progress]
[states.in_review]
[states.blocked]
park = true
resumes = true
[states.done]
terminal = true
[states.cancelled]
terminal = true
`

const orderB = `
[states.backlog]
start = true
[states.queued]
[states.plan]
[states.pr_raising]
[states.pr_open]
[states.integration]
[states.approved]
[states.done]
terminal = true
[states.cancelled]
terminal = true
`

func TestBoardOrderStartFirstDeclaredThenTerminal(t *testing.T) {
	var flows []*Workflow
	for _, body := range []string{orderA, orderB} {
		w, err := parse(t, body)
		if err != nil {
			t.Fatal(err)
		}
		flows = append(flows, w)
	}
	want := []string{"backlog", "plan", "in_progress", "in_review", "blocked", "queued", "pr_raising", "pr_open", "integration", "approved", "done", "cancelled"}
	if got := BoardOrder(flows); !slices.Equal(got, want) {
		t.Errorf("BoardOrder = %v, want %v", got, want)
	}
	mixed := &Workflow{Declared: []string{"plain", "shared", "first", "fin"}, States: map[string]State{"plain": {}, "shared": {}, "first": {Start: true}, "fin": {Terminal: true}}}
	other := &Workflow{Declared: []string{"shared", "fin"}, States: map[string]State{"shared": {Start: true}, "fin": {}}}
	if got, want := BoardOrder([]*Workflow{mixed, other}), []string{"shared", "first", "plain", "fin"}; !slices.Equal(got, want) {
		t.Errorf("BoardOrder = %v, want %v: a state that is start in any workflow among the start states, terminal in any last", got, want)
	}
}

func TestBlankPhaseIsRefused(t *testing.T) {
	w, err := parse(t, strings.Replace(valid, "[states.s1]\n", "[states.s1]\nphase = \"  \"\n", 1))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range w.Validate(skillOf, agentOf) {
		found = found || strings.Contains(e.Error(), `state "s1" phase is blank`)
	}
	if !found {
		t.Error("Validate accepted a blank phase")
	}
	w, err = parse(t, strings.Replace(valid, "[states.s1]\n", "[states.s1]\nphase = \"build\"\n", 1))
	if err != nil {
		t.Fatal(err)
	}
	if errs := w.Validate(skillOf, agentOf); len(errs) > 0 {
		t.Errorf("Validate refused a phase: %v", errs)
	}
	if w.States["s1"].Phase != "build" {
		t.Errorf("phase = %q", w.States["s1"].Phase)
	}
}
