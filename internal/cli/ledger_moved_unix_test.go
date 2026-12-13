//go:build !windows

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/ledgerrepl"
	"github.com/bobmcallan/satelle/internal/reporeg"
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
	mv := item.FindMoved(evs)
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
	writeFile(t, filepath.Join(b.dir, ".satelle", "workflows", "default.toml"), gatelessDefault)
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
		for _, want := range []string{"moved_state", "else to the start state", "already placed after its", "is left as it is", "canonical origin of exactly one", "or an origin URL", "the ledger keeps the value as written"} {
			if !strings.Contains(out, want) {
				t.Errorf("satelle %s lacks %q", strings.Join(args, " "), want)
			}
		}
	}
}

func TestWorkflowsHelpDescribesOwnerNameParts(t *testing.T) {
	newMachine(t)
	out := strings.Join(strings.Fields(must(t, "help", "workflows")), " ")
	for _, want := range []string{"canonical origin of", "or an origin URL", "the ledger keeps the value as written"} {
		if !strings.Contains(out, want) {
			t.Errorf("satelle help workflows lacks %q", want)
		}
	}
}

const movedPartWorkflow = `[states.intake]
start = true
[states.build]
performer = { agent = "agent-x9", skill = "work" }
[states.shipped]
terminal = true
[gates.format-vet]
skill = "part-ok"
[[transition]]
from = ["intake"]
to = "build"
[[transition]]
from = ["build"]
to = "shipped"
groups = [{ mode = "sequential", gates = ["format-vet"] }]
`

func migrateOwnerName(t *testing.T, state string, names []string, origins map[string]string) (id string, checkouts map[string]string) {
	t.Helper()
	ids, checkouts := migrateOwnerNames(t, []string{state}, names, origins)
	return ids[0], checkouts
}

func migrateOwnerNames(t *testing.T, states []string, names []string, origins map[string]string) (ids []string, checkouts map[string]string) {
	t.Helper()
	return migrateOwnerNamesWith(t, states, names, origins, nil)
}

func migrateOwnerNamesWith(t *testing.T, states []string, names []string, origins map[string]string, history func(t *testing.T, id string)) (ids []string, checkouts map[string]string) {
	t.Helper()
	return migrate(t, states, migration{names: names, origins: origins, history: history, part: true, placed: true})
}

type migration struct {
	repo         string
	names        []string
	origins      map[string]string
	history      func(*testing.T, string)
	part, placed bool
}

func migrate(t *testing.T, states []string, m migration) (ids []string, checkouts map[string]string) {
	t.Helper()
	history := m.history
	repo := m.repo
	if repo == "" {
		repo = "o/x"
	}
	root := t.TempDir()
	a := newMachine(t)
	storeOn(t, a, root)
	for _, state := range states {
		id := createID(t, "story", "create", "--title", "migrated", "--criteria", "c", "--category", "c")
		if history != nil {
			history(t, id)
		}
		if _, err := runtimeLedger(t).Append(id, item.KindUpdated, "satelle-server", map[string]any{"moved_state": state, "moved_from": "src", "repo": repo}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	must(t, "ledger", "push")
	checkouts = partMachineWith(t, root, m.names, m.origins, m.part)
	pull := must(t, "ledger", "pull")
	if m.placed {
		if want := fmt.Sprintf("Placed %d item(s)", len(states)); !strings.Contains(pull, want) {
			t.Fatalf("pull, want %q:\n%s", want, pull)
		}
		return ids, checkouts
	}
	for _, want := range append([]string{"were not placed"}, ids...) {
		if !strings.Contains(pull, want) {
			t.Fatalf("pull, want %q:\n%s", want, pull)
		}
	}
	return ids, checkouts
}

func chainKeepsOwnerName(t *testing.T, id string) {
	t.Helper()
	chainKeepsRepo(t, id, "o/x")
}

func chainKeepsRepo(t *testing.T, id, repo string) {
	t.Helper()
	evs, err := runtimeLedger(t).Read(id)
	if err != nil {
		t.Fatal(err)
	}
	mv := item.FindMoved(evs)
	var moved map[string]any
	if err := json.Unmarshal(evs[mv.At].Payload, &moved); err != nil || moved["repo"] != repo {
		t.Errorf("moved event = %s, want repo %s", evs[mv.At].Payload, repo)
	}
	for _, e := range evs[mv.At+1:] {
		var f map[string]any
		if json.Unmarshal(e.Payload, &f) == nil && f["repo"] != nil {
			t.Errorf("%s after the moved event writes repo: %s", e.Kind, e.Payload)
		}
	}
	it, err := item.Fold(evs)
	if err != nil || it.Repo != repo {
		t.Errorf("raw fold repo %q (%v), want %s", it.Repo, err, repo)
	}
}

func TestPullPlacesOwnerNameMigrationOnThePartWorkflow(t *testing.T) {
	id, checkouts := migrateOwnerName(t, "build", []string{"x"}, nil)
	checkPartServes(t, id, checkouts, "o/x")
}

const azureX = "https://dev.azure.com/org/proj/_git/x"

func TestPullPlacesOriginURLMigrationOnThePartWorkflow(t *testing.T) {
	ids, checkouts := migrate(t, []string{"build"}, migration{repo: azureX, names: []string{"x"}, origins: map[string]string{"x": azureX}, part: true, placed: true})
	checkPartServes(t, ids[0], checkouts, azureX)
}

func checkPartServes(t *testing.T, id string, checkouts map[string]string, repo string) {
	t.Helper()
	got := itemJSON(t, "story", id)
	if got["workflow"] != "x/infra" || got["status"] != "build" || got["repo"] != "x" {
		t.Fatalf("story get workflow %v status %v repo %v, want x/infra build x", got["workflow"], got["status"], got["repo"])
	}
	checkPlacement(t, pulledAfterMove(t, id), "build")
	chainKeepsRepo(t, id, repo)

	gittest.Git(t, checkouts["x"], "commit", "-q", "--allow-empty", "-m", "x")
	must(t, "story", "seat", id, "--session", "s-1", "--base", "HEAD")
	out := must(t, "gate", "run", "x/infra/format-vet", "--item", id)
	if !strings.Contains(out, "gate format-vet  accept") || !strings.Contains(out, "part-gate-ran") {
		t.Fatalf("part gate:\n%s", out)
	}

	r, err := findRepo("")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := kernel.LoadConfig(r.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	items, err := readItemsAt(r.Runtime, cfg.Resolver())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ri := range items {
		if ri.it.ID == id {
			found = true
			if ri.it.Target() != "x" || ri.it.Repo != repo {
				t.Errorf("readItemsAt: target %q repo %q, want x and %s", ri.it.Target(), ri.it.Repo, repo)
			}
		}
	}
	if !found {
		t.Fatalf("readItemsAt lacks %s", id)
	}
	if out, err := run(t, "", "repo", "remove", "x"); err == nil || !strings.Contains(out+err.Error(), "x is the target of open items "+id) {
		t.Fatalf("repo remove x was not refused for %s: %v\n%s", id, err, out)
	}
}

func TestPullPlacesOwnerNameMigrationAtPartStartWhenStateMissing(t *testing.T) {
	id, _ := migrateOwnerName(t, "nowhere", []string{"x"}, nil)
	got := itemJSON(t, "story", id)
	if got["workflow"] != "x/infra" || got["status"] != "intake" {
		t.Fatalf("story get workflow %v status %v, want x/infra intake", got["workflow"], got["status"])
	}
	checkPlacement(t, pulledAfterMove(t, id), "intake")
	chainKeepsOwnerName(t, id)
}

func TestPullFlagsAmbiguousOwnerNameAsNeedingARepo(t *testing.T) {
	ids, _ := migrate(t, []string{"build"}, migration{names: []string{"x", "x2"}, origins: map[string]string{"x2": "https://github.com/o/x"}, part: true})
	checkFlaggedAsWritten(t, ids[0], "o/x")
	if text := must(t, "story", "get", ids[0]); !strings.Contains(text, "registered: self, x, x2") {
		t.Errorf("story get does not name the registered repositories:\n%s", text)
	}
}

func TestPullFlagsAmbiguousOriginURLAsNeedingARepo(t *testing.T) {
	ids, _ := migrate(t, []string{"build"}, migration{repo: azureX, names: []string{"x", "x2"}, origins: map[string]string{"x": azureX, "x2": azureX + ".git"}, part: true})
	checkFlaggedAsWritten(t, ids[0], azureX)
}

func TestPullFlagsUnmatchedOriginURLAsNeedingARepo(t *testing.T) {
	ids, _ := migrate(t, []string{"build"}, migration{repo: azureX, names: []string{"x"}, origins: map[string]string{"x": "https://dev.azure.com/org/proj/_git/y"}, part: true})
	checkFlaggedAsWritten(t, ids[0], azureX)
}

func checkFlaggedAsWritten(t *testing.T, id, repo string) {
	t.Helper()
	got := itemJSON(t, "story", id)
	if w, _ := got["workflow"].(string); got["repo"] != repo || strings.HasPrefix(w, "x/") || got["needs_repo"] != true {
		t.Fatalf("story get repo %v workflow %v needs_repo %v, want %s, unplaced and true", got["repo"], got["workflow"], got["needs_repo"], repo)
	}
	if text := must(t, "story", "get", id); !strings.Contains(text, "needs a registered repo") {
		t.Errorf("story get does not show the story needs a registered repo:\n%s", text)
	}
	evs, err := runtimeLedger(t).Read(id)
	if err != nil {
		t.Fatal(err)
	}
	if mv := item.FindMoved(evs); mv.Placed >= 0 {
		t.Errorf("pull placed %s: %+v", repo, mv)
	}
	chainKeepsRepo(t, id, repo)
}

func migrateUnderX(t *testing.T, states []string, history func(*testing.T, string)) []string {
	t.Helper()
	ids, _ := migrate(t, states, migration{names: []string{"x"}, history: history, placed: true})
	return ids
}

func addPartX(t *testing.T) {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	writePartX(t, filepath.Join(dir, ".satelle"))
	must(t, "validate")
}

func TestReselectMovesAMigratedStoryOntoItsPartWorkflow(t *testing.T) {
	id := migrateUnderX(t, []string{"build"}, nil)[0]
	it, w := storyFlow(t, id)
	if strings.HasPrefix(it.Workflow, "x/") || it.Status != w.StartState() {
		t.Fatalf("pull placed the story at %s/%s, want the shared workflow's start state", it.Workflow, it.Status)
	}
	evs, err := runtimeLedger(t).Read(id)
	if err != nil {
		t.Fatal(err)
	}
	if mv := item.FindMoved(evs); mv.Placed < 0 {
		t.Fatalf("pull left no placement: %+v", mv)
	}
	addPartX(t)

	out := must(t, "story", "set", id, "--reselect", "x/infra")
	if want := "moved to workflow x/infra (" + w.StartState() + " -> build)"; !strings.Contains(out, want) {
		t.Fatalf("story set --reselect printed %q, want %q", out, want)
	}
	got := itemJSON(t, "story", id)
	if got["workflow"] != "x/infra" || got["status"] != "build" {
		t.Fatalf("story get workflow %v status %v, want x/infra build", got["workflow"], got["status"])
	}
	if is := movedIssues(t); len(is) != 0 {
		t.Errorf("doctor reports %+v after the reselect", is)
	}
}

func TestReselectRefusesAMigratedStoryAUserMoved(t *testing.T) {
	id := migrateUnderX(t, []string{"build"}, nil)[0]
	_, w := storyFlow(t, id)
	next := otherState(t, w)
	must(t, "story", "set", id, "--status", next)
	if got := itemJSON(t, "story", id); got["status"] != next {
		t.Fatalf("the user move left the story at %v, want %s", got["status"], next)
	}
	addPartX(t)

	out, err := run(t, "", "story", "set", id, "--reselect", "x/infra")
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != ExitBlocked || !strings.Contains(out+err.Error(), "was moved by workflow") {
		t.Fatalf("reselect after a user move: %v\n%s", err, out)
	}
}

func sourceHistory(t *testing.T, id string) {
	t.Helper()
	_, w := storyFlow(t, id)
	l := runtimeLedger(t)
	if _, err := l.Append(id, item.KindTransitioned, "src-session", item.Move{From: w.StartState(), To: otherState(t, w)}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Append(id, gate.KindRun, "src-session", gate.Result{Gate: "g1", Result: gate.Accept}); err != nil {
		t.Fatal(err)
	}
}

func TestReselectIgnoresMovesAndGateRunsBeforeMigration(t *testing.T) {
	ids := migrateUnderX(t, []string{"build", "nowhere"}, sourceHistory)
	_, w := storyFlow(t, ids[0])
	addPartX(t)

	out := must(t, "story", "set", ids[0], "--reselect", "x/infra")
	if want := "moved to workflow x/infra (" + w.StartState() + " -> build)"; !strings.Contains(out, want) {
		t.Fatalf("story set --reselect printed %q, want %q", out, want)
	}
	if got := itemJSON(t, "story", ids[0]); got["workflow"] != "x/infra" || got["status"] != "build" {
		t.Fatalf("story get workflow %v status %v, want x/infra build", got["workflow"], got["status"])
	}

	rep := doctorResolveReport(t)
	if acts := reselectActions(rep); rep.Reselected != 1 || acts[ids[1]].Result != resultReselected {
		t.Fatalf("doctor --resolve reselected %d: %+v, want %s", rep.Reselected, rep.Actions, ids[1])
	}
	if got := itemJSON(t, "story", ids[1]); got["workflow"] != "x/infra" || got["status"] != "intake" {
		t.Errorf("story get %s workflow %v status %v, want x/infra intake", ids[1], got["workflow"], got["status"])
	}
	if is := movedIssues(t); len(is) != 0 {
		t.Errorf("doctor reports %+v after the reselects", is)
	}
}

func TestReselectRefusesSourceHistoryStoriesMovedOrJudgedSinceMigration(t *testing.T) {
	ids := migrateUnderX(t, []string{"build", "build"}, sourceHistory)
	moved, judged := ids[0], ids[1]
	_, w := storyFlow(t, moved)
	must(t, "story", "set", moved, "--status", otherState(t, w))
	if _, err := runtimeLedger(t).Append(judged, gate.KindRun, "satelle", gate.Result{Gate: "g1", Result: gate.Accept}); err != nil {
		t.Fatal(err)
	}
	addPartX(t)
	kept := map[string][]byte{moved: chainBytes(t, moved), judged: chainBytes(t, judged)}

	if rep := doctorResolveReport(t); rep.Reselected != 0 {
		t.Fatalf("doctor --resolve reselected %d: %+v, want none", rep.Reselected, rep.Actions)
	}
	for id, chain := range kept {
		if !bytes.Equal(chain, chainBytes(t, id)) {
			t.Errorf("doctor --resolve wrote %s", id)
		}
	}
	for id, want := range map[string]string{moved: "was moved by workflow", judged: "has a gate run"} {
		out, err := run(t, "", "story", "set", id, "--reselect", "x/infra")
		var ee *exitError
		if !errors.As(err, &ee) || ee.code != ExitBlocked || !strings.Contains(out+err.Error(), want) {
			t.Errorf("reselect of %s: %v, want exit %d with %q\n%s", id, err, ExitBlocked, want, out)
		}
	}
}

func TestReselectHelpDescribesMigratePlacement(t *testing.T) {
	newMachine(t)
	for _, args := range [][]string{{"help", "workflows"}, {"story", "set", "--help"}} {
		out := strings.Join(strings.Fields(must(t, args...)), " ")
		wants := []string{"migrate placement alone is not a move", "moved_state", "else", "start state", "only the moves and gate runs since its latest migration count for a migrated item"}
		if args[0] == "help" {
			wants = append(wants, "releases the item's seats")
		}
		for _, want := range wants {
			if !strings.Contains(strings.ToLower(out), strings.ToLower(want)) {
				t.Errorf("satelle %s lacks %q", strings.Join(args, " "), want)
			}
		}
	}
}

func doctorResolveReport(t *testing.T) resolveReport {
	t.Helper()
	out, _ := run(t, "", "doctor", "--resolve", "--json")
	var rep resolveReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("doctor --resolve --json: %v\n%s", err, out)
	}
	return rep
}

func reselectActions(rep resolveReport) map[string]resolveAction {
	out := map[string]resolveAction{}
	for _, a := range rep.Actions {
		if a.Resolve == resolveReselect {
			for _, f := range strings.Fields(a.Problem) {
				if strings.HasPrefix(f, "sto_") {
					out[f] = a
					break
				}
			}
		}
	}
	return out
}

func TestResolveReselectsMigratedStoriesOntoTheirPartWorkflow(t *testing.T) {
	ids := migrateUnderX(t, []string{"build", "nowhere"}, nil)
	shared := map[string]string{}
	for _, id := range ids {
		it, w := storyFlow(t, id)
		if strings.HasPrefix(it.Workflow, "x/") || it.Status != w.StartState() {
			t.Fatalf("pull placed %s at %s/%s, want the shared workflow's start state", id, it.Workflow, it.Status)
		}
		shared[id] = it.Workflow
	}
	addPartX(t)

	is := movedIssues(t)
	if len(is) != 2 {
		t.Fatalf("doctor's moved issues = %+v, want one reselect per migrated story", is)
	}
	for _, id := range ids {
		found := false
		for _, i := range is {
			if i.Resolve == resolveReselect && i.Fix == "satelle story set "+id+" --reselect x/infra" && strings.Contains(i.Problem, id) {
				found = true
			}
		}
		if !found {
			t.Errorf("doctor lists no reselect onto x/infra for %s: %+v", id, is)
		}
	}
	text, _ := run(t, "", "doctor")
	var n int
	if i := strings.Index(text, "satelle doctor --resolve acts on "); i < 0 {
		t.Fatalf("doctor names nothing --resolve acts on:\n%s", text)
	} else if _, err := fmt.Sscanf(text[i:], "satelle doctor --resolve acts on %d", &n); err != nil || n < 2 {
		t.Fatalf("doctor counts %d (%v) --resolve acts on, want at least the 2 reselects:\n%s", n, err, text)
	}

	out, _ := run(t, "", "doctor", "--resolve")
	if !strings.Contains(out, "reselected 2 migrated item(s) onto the workflow their repository's rules select") {
		t.Fatalf("doctor --resolve reports no count of 2:\n%s", out)
	}
	for _, id := range ids {
		if !strings.Contains(out, "reselected: moved: "+id) || !strings.Contains(out, "workflow "+shared[id]+" -> x/infra") {
			t.Errorf("doctor --resolve lists no reselect of %s:\n%s", id, out)
		}
	}
	for id, want := range map[string]string{ids[0]: "build", ids[1]: "intake"} {
		got := itemJSON(t, "story", id)
		if got["workflow"] != "x/infra" || got["status"] != want {
			t.Errorf("story get %s workflow %v status %v, want x/infra %s", id, got["workflow"], got["status"], want)
		}
	}

	if is := movedIssues(t); len(is) != 0 {
		t.Errorf("doctor still reports %+v after --resolve", is)
	}
	before := map[string][]byte{}
	for _, id := range ids {
		before[id] = chainBytes(t, id)
	}
	rep := doctorResolveReport(t)
	if rep.Reselected != 0 || len(reselectActions(rep)) != 0 {
		t.Errorf("a second --resolve reselected %d: %+v", rep.Reselected, rep.Actions)
	}
	for _, id := range ids {
		if !bytes.Equal(before[id], chainBytes(t, id)) {
			t.Errorf("a second --resolve wrote %s", id)
		}
	}
}

func TestResolveLeavesJudgedAndMovedMigratedStories(t *testing.T) {
	ids := migrateUnderX(t, []string{"build", "build", "build"}, nil)
	a, moved, judged := ids[0], ids[1], ids[2]
	it, w := storyFlow(t, moved)
	must(t, "story", "set", moved, "--status", otherState(t, w))
	if _, err := runtimeLedger(t).Append(judged, gate.KindRun, "satelle", gate.Result{Gate: "g1", Result: gate.Accept}); err != nil {
		t.Fatal(err)
	}
	addPartX(t)
	kept := map[string][]byte{moved: chainBytes(t, moved), judged: chainBytes(t, judged)}

	rep := doctorResolveReport(t)
	acts := reselectActions(rep)
	if rep.Reselected != 1 || len(acts) != 1 || acts[a].Result != resultReselected {
		t.Fatalf("doctor --resolve reselected %d: %+v, want only %s", rep.Reselected, rep.Actions, a)
	}
	if got := itemJSON(t, "story", a); got["workflow"] != "x/infra" || got["status"] != "build" {
		t.Errorf("story get %s workflow %v status %v, want x/infra build", a, got["workflow"], got["status"])
	}
	for id, chain := range kept {
		if !bytes.Equal(chain, chainBytes(t, id)) {
			t.Errorf("doctor --resolve wrote %s", id)
		}
		if got := itemJSON(t, "story", id); got["workflow"] != it.Workflow {
			t.Errorf("story get %s workflow %v, want it kept on %s", id, got["workflow"], it.Workflow)
		}
	}
}

func TestDoctorHelpDescribesMovedReselect(t *testing.T) {
	newMachine(t)
	out := strings.Join(strings.Fields(must(t, "doctor", "--help")), " ")
	for _, want := range []string{"--reselect", "rules now select", "moved_state", "else its start state", "reports how many it moved", "gate has judged", "left to the owner", "only the moves and gate runs since its latest migration count for a migrated item", "moved since its latest migration"} {
		if !strings.Contains(strings.ToLower(out), strings.ToLower(want)) {
			t.Errorf("satelle doctor --help lacks %q", want)
		}
	}
	if strings.Contains(out, "--resolve leaves it: only the owner knows the right state") {
		t.Error("satelle doctor --help still says --resolve leaves every migrated item")
	}
}

func TestMigratedStorySeatedAtSourceTakesRepoAndReselects(t *testing.T) {
	root := t.TempDir()
	a := newMachine(t)
	storeOn(t, a, root)
	id := createID(t, "story", "create", "--title", "migrated", "--criteria", "c", "--category", "c")
	must(t, "story", "seat", id, "--session", "s-1")
	must(t, "story", "release", id, "--session", "s-1")
	_, w := storyFlow(t, id)
	must(t, "story", "set", id, "--status", otherState(t, w))
	if _, err := runtimeLedger(t).Append(id, item.KindUpdated, "satelle-server", map[string]any{"moved_state": "build", "moved_from": "src"}); err != nil {
		t.Fatal(err)
	}
	must(t, "ledger", "push")
	partMachine(t, root, []string{"x"}, nil)
	if pull := must(t, "ledger", "pull"); !strings.Contains(pull, "Placed 1 item(s)") {
		t.Fatalf("pull:\n%s", pull)
	}
	it, _ := storyFlow(t, id)
	if it.Target() != "self" || strings.HasPrefix(it.Workflow, "x/") {
		t.Fatalf("pull placed the story with repo %s on %s, want self off the part workflow", it.Target(), it.Workflow)
	}

	must(t, "story", "set", id, "--repo", "x")
	if got := itemJSON(t, "story", id); got["repo"] != "x" {
		t.Fatalf("story get repo %v, want x", got["repo"])
	}
	out := must(t, "story", "set", id, "--reselect", "x/infra")
	if want := "moved to workflow x/infra (" + it.Status + " -> build)"; !strings.Contains(out, want) {
		t.Fatalf("story set --reselect printed %q, want %q", out, want)
	}
	if got := itemJSON(t, "story", id); got["workflow"] != "x/infra" || got["status"] != "build" {
		t.Fatalf("story get workflow %v status %v, want x/infra build", got["workflow"], got["status"])
	}
}

func partMachine(t *testing.T, root string, names []string, origins map[string]string) (checkouts map[string]string) {
	t.Helper()
	return partMachineWith(t, root, names, origins, true)
}

func writePartX(t *testing.T, sat string) {
	t.Helper()
	part := filepath.Join(sat, "repos", "x")
	writeFile(t, filepath.Join(part, "satelle.toml"), "[[workflows.rule]]\nworkflow = \"infra\"\ncategory = \"c\"\n")
	writeFile(t, filepath.Join(part, "workflows", "infra.toml"), movedPartWorkflow)
	writeFile(t, filepath.Join(part, "skills", "part-ok.md"), "---\ntype: check\n---\n```sh\necho part-gate-ran\n```\n")
}

const gatelessDefault = `name = "default"

[states.backlog]
start = true

[states.done]
terminal = true

[[transition]]
from = ["backlog"]
to = "done"
`

func partMachineWith(t *testing.T, root string, names []string, origins map[string]string, withPart bool) (checkouts map[string]string) {
	t.Helper()
	b := newMachine(t)
	writeGatedWorkflow(t, b.dir)
	writeFile(t, filepath.Join(b.dir, ".satelle", "workflows", "default.toml"), gatelessDefault)
	var reg, local strings.Builder
	checkouts = map[string]string{}
	for _, n := range names {
		origin := "https://github.com/o/" + n
		if o, ok := origins[n]; ok {
			origin = o
		}
		reg.WriteString("[repos." + n + "]\norigin = \"" + origin + "\"\n")
		checkouts[n] = checkoutWith(t, origin)
		local.WriteString("[repos." + n + "]\npath = \"" + checkouts[n] + "\"\n")
	}
	sat := filepath.Join(b.dir, ".satelle")
	writeFile(t, filepath.Join(sat, reporeg.TrackedFile), reg.String())
	writeFile(t, filepath.Join(sat, reporeg.LocalFile), local.String())
	if withPart {
		writePartX(t, sat)
	}
	must(t, "validate")
	storeOn(t, b, root)
	return checkouts
}
