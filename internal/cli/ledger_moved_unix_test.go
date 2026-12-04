//go:build !windows

package cli

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/ledgerrepl"
	"github.com/bobmcallan/satelle/internal/workflow"
)

func storyFlow(t *testing.T, id string) (item.Item, *workflow.Workflow) {
	t.Helper()
	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := kernel.LoadConfig(r.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := runtimeLedger(t).Read(id)
	if err != nil {
		t.Fatal(err)
	}
	it, err := item.Fold(evs)
	if err != nil {
		t.Fatal(err)
	}
	w, err := cfg.Resolver().ItemWorkflow(it)
	if err != nil {
		t.Fatal(err)
	}
	return it, w
}

func otherState(t *testing.T, w *workflow.Workflow) string {
	t.Helper()
	var names []string
	for n := range w.States {
		if n != w.StartState() {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		t.Fatalf("workflow %s has only its start state", w.Name)
	}
	slices.SortFunc(names, func(a, b string) int {
		if w.IsTerminal(a) != w.IsTerminal(b) {
			if w.IsTerminal(a) {
				return 1
			}
			return -1
		}
		return strings.Compare(a, b)
	})
	return names[0]
}

func appendMoved(t *testing.T, id, state string) {
	t.Helper()
	if _, err := runtimeLedger(t).Append(id, item.KindUpdated, "satelle-server", map[string]any{"moved_state": state, "moved_from": "src", "repo": "self"}); err != nil {
		t.Fatal(err)
	}
}

func appendMovedAndPlaced(t *testing.T, id, state string) (start string) {
	t.Helper()
	it, w := storyFlow(t, id)
	appendMoved(t, id, state)
	l := runtimeLedger(t)
	if _, err := l.Append(id, item.KindUpdated, ledgerrepl.Actor, map[string]any{"workflow": it.Workflow}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Append(id, item.KindTransitioned, ledgerrepl.Actor, item.Move{From: it.Status, To: w.StartState()}); err != nil {
		t.Fatal(err)
	}
	return w.StartState()
}

func pulledAfterMove(t *testing.T, id string) []ledger.Event {
	t.Helper()
	evs, err := runtimeLedger(t).Read(id)
	if err != nil {
		t.Fatal(err)
	}
	mv := ledgerrepl.FindMoved(evs)
	if mv.At < 0 {
		t.Fatalf("%s carries no moved_state event", id)
	}
	return evs[mv.At+1:]
}

func checkPlacement(t *testing.T, after []ledger.Event, to string) {
	t.Helper()
	if len(after) != 2 || after[0].Kind != item.KindUpdated || after[1].Kind != item.KindTransitioned {
		t.Fatalf("%d event(s) after the moved event, want the placing item.updated and item.transitioned", len(after))
	}
	var f map[string]any
	if err := json.Unmarshal(after[0].Payload, &f); err != nil || f["workflow"] == nil || f["status"] != nil || f["moved_state"] != nil {
		t.Errorf("placing item.updated = %s", after[0].Payload)
	}
	var m item.Move
	if err := json.Unmarshal(after[1].Payload, &m); err != nil || m.To != to {
		t.Errorf("placing item.transitioned = %s, want to %s", after[1].Payload, to)
	}
	for _, e := range after {
		if e.Actor != ledgerrepl.Actor {
			t.Errorf("%s by %s, want %s", e.Kind, e.Actor, ledgerrepl.Actor)
		}
	}
}

func movedIssues(t *testing.T) []doctorIssue {
	t.Helper()
	out, _ := run(t, "", "doctor", "--json")
	var rep doctorReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("doctor --json: %v\n%s", err, out)
	}
	var moved []doctorIssue
	for _, is := range rep.Issues {
		if is.Check == "moved" {
			moved = append(moved, is)
		}
	}
	return moved
}

func migrateThroughStore(t *testing.T, state func(w *workflow.Workflow) string) (id, want string) {
	t.Helper()
	root := t.TempDir()
	a := newMachine(t)
	storeOn(t, a, root)
	id = createID(t, "story", "create", "--title", "migrated", "--criteria", "c")
	_, w := storyFlow(t, id)
	want = state(w)
	appendMoved(t, id, want)
	must(t, "ledger", "push")
	b := newMachine(t)
	storeOn(t, b, root)
	if out := must(t, "ledger", "pull"); !strings.Contains(out, "Placed 1 item(s)") {
		t.Fatalf("pull:\n%s", out)
	}
	return id, want
}

func TestPullPlacesMigratedStoryAtMovedState(t *testing.T) {
	var start string
	id, state := migrateThroughStore(t, func(w *workflow.Workflow) string {
		start = w.StartState()
		return otherState(t, w)
	})
	if state == start {
		t.Fatalf("the fixture's moved_state %s is the start state", state)
	}
	if got := itemJSON(t, "story", id)["status"]; got != state {
		t.Fatalf("story get status %v, want %s", got, state)
	}
	checkPlacement(t, pulledAfterMove(t, id), state)
	before := chainBytes(t, id)
	out := must(t, "ledger", "pull")
	if strings.Contains(out, "Placed") || !bytes.Equal(before, chainBytes(t, id)) {
		t.Fatalf("a second pull placed again:\n%s", out)
	}
	if is := movedIssues(t); len(is) != 0 {
		t.Errorf("doctor reports %+v", is)
	}
}

func TestPullPlacesUnknownMovedStateAtStart(t *testing.T) {
	var start string
	id, _ := migrateThroughStore(t, func(w *workflow.Workflow) string {
		start = w.StartState()
		return "nowhere"
	})
	if got := itemJSON(t, "story", id)["status"]; got != start {
		t.Fatalf("story get status %v, want the start state %s", got, start)
	}
	checkPlacement(t, pulledAfterMove(t, id), start)
	is := movedIssues(t)
	if len(is) != 1 || !strings.Contains(is[0].Problem, id) || !strings.Contains(is[0].Problem, `"nowhere"`) ||
		!strings.Contains(is[0].Problem, "start state "+start) || is[0].Fix != "satelle story set "+id+" --status <state>" {
		t.Fatalf("doctor's moved issues = %+v", is)
	}
	must(t, "story", "set", id, "--status", "done")
	if is := movedIssues(t); len(is) != 0 {
		t.Fatalf("doctor still reports %+v after the item moved", is)
	}
}

func TestPullHelpDescribesMovedState(t *testing.T) {
	newMachine(t)
	for _, args := range [][]string{{"help", "ledger-store"}, {"ledger", "pull", "--help"}} {
		out := strings.Join(strings.Fields(must(t, args...)), " ")
		for _, want := range []string{"moved_state", "else to the start state", "already placed after its", "is left as it is"} {
			if !strings.Contains(out, want) {
				t.Errorf("satelle %s lacks %q", strings.Join(args, " "), want)
			}
		}
	}
}
