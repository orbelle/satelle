package kernel

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/workflow"
)

const boardFlowA = `
[states.backlog]
start = true
phase = "design"
[states.plan]
phase = "design"
[states.build]
phase = "build"
[states.review]
phase = "elsewhere"
[states.blocked]
park = true
[states.done]
terminal = true

[[transition]]
from = ["backlog"]
to = "plan"
[[transition]]
from = ["*"]
to = "blocked"
[[transition]]
from = ["plan"]
to = "build"
[[transition]]
from = ["build"]
to = "review"
[[transition]]
from = ["review"]
to = "done"
`

const boardFlowB = `
[states.todo]
start = true
phase = "design"
[states.making]
phase = "build"
[states.shipped]
terminal = true

[[transition]]
from = ["todo"]
to = "making"
[[transition]]
from = ["making"]
to = "shipped"
`

func boardResolver(t *testing.T) Resolver {
	t.Helper()
	flows := map[string]*workflow.Workflow{}
	for name, body := range map[string]string{"alpha": boardFlowA, "beta": boardFlowB} {
		w, err := workflow.ParseData(name+".toml", []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		flows[name] = w
	}
	return Resolver{Workflows: flows}
}

func boardItem(id, flow, status string, age int) item.Item {
	return item.Item{ID: id, Kind: "story", Workflow: flow, Status: status, UpdatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(-time.Duration(age) * time.Hour)}
}

func boardView(cols []BoardColumn) (names []string, at map[string]string) {
	at = map[string]string{}
	for _, c := range cols {
		names = append(names, c.Name)
		for _, it := range c.Items {
			at[it.ID] = c.Name
		}
	}
	return names, at
}

func TestBoardColumnsFollowPhases(t *testing.T) {
	items := []item.Item{
		boardItem("a1", "alpha", "plan", 2),
		boardItem("a2", "alpha", "backlog", 1),
		boardItem("a3", "alpha", "build", 0),
		boardItem("b1", "beta", "todo", 3),
		boardItem("b2", "beta", "making", 4),
	}
	cols := Board(items, []string{"design", "build", "ship"}, boardResolver(t))
	names, at := boardView(cols)
	if !slices.Equal(names, []string{"design", "build", "ship"}) {
		t.Fatalf("columns = %v, want [design build ship]", names)
	}
	for id, want := range map[string]string{"a1": "design", "a2": "design", "b1": "design", "a3": "build", "b2": "build"} {
		if at[id] != want {
			t.Errorf("%s in column %q, want %q", id, at[id], want)
		}
	}
	var order []string
	for _, it := range cols[0].Items {
		order = append(order, it.ID)
	}
	if !slices.Equal(order, []string{"a2", "a1", "b1"}) {
		t.Errorf("design column order = %v, want newest first [a2 a1 b1]", order)
	}
	if len(cols[2].Items) != 0 {
		t.Errorf("ship column holds %d items, want an empty column kept", len(cols[2].Items))
	}
	names, _ = boardView(Board(items, []string{"build", "design"}, boardResolver(t)))
	if !slices.Equal(names, []string{"build", "design"}) {
		t.Errorf("columns = %v, want the phase order [build design] over the declared order", names)
	}
}

func TestBoardOtherColumnIsLast(t *testing.T) {
	items := []item.Item{
		boardItem("a1", "alpha", "plan", 0),
		boardItem("a2", "alpha", "blocked", 0),
		boardItem("a3", "alpha", "review", 0),
		boardItem("a4", "alpha", "nosuchstate", 0),
		boardItem("x1", "missing", "plan", 0),
	}
	names, at := boardView(Board(items, []string{"design", "build"}, boardResolver(t)))
	if !slices.Equal(names, []string{"design", "build", BoardOther, BoardUnresolved}) {
		t.Fatalf("columns = %v, want [design build other unresolved]", names)
	}
	for _, id := range []string{"a2", "a3", "a4"} {
		if at[id] != BoardOther {
			t.Errorf("%s in column %q, want %q", id, at[id], BoardOther)
		}
	}
	if at["x1"] != BoardUnresolved {
		t.Errorf("x1 in column %q, want %q", at["x1"], BoardUnresolved)
	}
	names, _ = boardView(Board(items[:1], []string{"design", "build"}, boardResolver(t)))
	if slices.Contains(names, BoardOther) || slices.Contains(names, BoardUnresolved) {
		t.Errorf("columns = %v, want no other or unresolved column when nothing overflows", names)
	}
}

func TestBoardWithoutPhasesHasOneColumnPerState(t *testing.T) {
	r := boardResolver(t)
	items := []item.Item{boardItem("a1", "alpha", "build", 0), boardItem("a2", "alpha", "blocked", 0)}
	names, at := boardView(Board(items, nil, r))
	want := []string{"backlog", "plan", "build", "review", "blocked", "done"}
	if !slices.Equal(names, want) {
		t.Fatalf("columns = %v, want the declared order %v", names, want)
	}
	if at["a1"] != "build" || at["a2"] != "blocked" {
		t.Errorf("items at %v, want each in its status column", at)
	}
	items = append(items, boardItem("b1", "beta", "making", 0), boardItem("x1", "missing", "plan", 0))
	cols := Board(items, []string{}, r)
	names, at = boardView(cols)
	wantAll := []string{"backlog", "todo", "plan", "build", "review", "blocked", "making", "done", "shipped"}
	if !slices.Equal(names, append(slices.Clone(wantAll), BoardUnresolved)) {
		t.Errorf("columns = %v, want %v then unresolved", names, wantAll)
	}
	if at["b1"] != "making" || at["x1"] != BoardUnresolved {
		t.Errorf("items at %v, want x1 of a missing workflow in the unresolved column", at)
	}
	for _, c := range cols {
		if c.Name == "plan" && len(c.Items) != 0 {
			t.Errorf("plan column holds %d items, want 0", len(c.Items))
		}
	}
	items = append(items, boardItem("x3", "missing", "cancelled", 0), boardItem("b2", "beta", "nosuchstate", 0))
	names, at = boardView(Board(items, []string{}, r))
	if !slices.Equal(names, append(slices.Clone(wantAll), BoardOther, BoardUnresolved)) {
		t.Errorf("columns = %v, want %v then other then unresolved", names, wantAll)
	}
	if at["x1"] != BoardUnresolved || at["x3"] != BoardUnresolved || at["b2"] != BoardOther {
		t.Errorf("items at %v, want x1 and x3 in unresolved and b2 in other", at)
	}
}

func TestBoardUnresolvedWorkflowSitsInTheUnresolvedColumn(t *testing.T) {
	items := []item.Item{
		boardItem("a1", "alpha", "build", 0),
		boardItem("x2", "missing", "build", 0),
	}
	cols := Board(items, []string{"design", "build"}, boardResolver(t))
	names, at := boardView(cols)
	if !slices.Equal(names, []string{"design", "build", BoardUnresolved}) {
		t.Fatalf("columns = %v, want [design build unresolved]", names)
	}
	if at["x2"] != BoardUnresolved {
		t.Errorf("x2 in column %q, want %q", at["x2"], BoardUnresolved)
	}
	if len(cols[1].Items) != 1 {
		t.Errorf("build column holds %d items, want 1", len(cols[1].Items))
	}
}

func TestBoardSettingsRefuseBadPhases(t *testing.T) {
	for body, want := range map[string]string{
		"[board]\nphases = [\"design\", \" \"]\n":      "entry 2 is blank",
		"[board]\nphases = [\"design\", \"design\"]\n": `"design" is listed twice`,
		"[board]\nphases = [\"other\"]\n":              `"other"`,
		"[board]\nphases = [\"unresolved\"]\n":         `"unresolved"`,
	} {
		root := t.TempDir()
		write(t, filepath.Join(root, SettingsFile), body)
		_, err := LoadSettings(root)
		if err == nil || !strings.Contains(err.Error(), "[board] phases") || !strings.Contains(err.Error(), want) {
			t.Errorf("LoadSettings(%q) = %v, want a [board] phases error naming %s", body, err, want)
		}
	}
	root := t.TempDir()
	write(t, filepath.Join(root, SettingsFile), "[board]\nphases = [\"design\", \"build\"]\n")
	st, err := LoadSettings(root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.Board.Phases, []string{"design", "build"}) {
		t.Errorf("Board.Phases = %v", st.Board.Phases)
	}
}
