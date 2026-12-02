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

func TestStateOrderFollowsTheMainPath(t *testing.T) {
	w, err := parse(t, ordered)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"backlog", "plan", "build", "done", "aside", "blocked", "cancelled"}
	if got := w.StateOrder(); !slices.Equal(got, want) {
		t.Errorf("StateOrder = %v, want %v", got, want)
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
