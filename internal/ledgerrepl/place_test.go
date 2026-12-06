package ledgerrepl

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/cache"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/workflow"
)

type rules struct{ before func() }

func (r *rules) WorkflowFor(it item.Item) (string, string, error) {
	if r.before != nil {
		f := r.before
		r.before = nil
		f()
	}
	if it.Category == "bug" {
		return "bugflow", "triage", nil
	}
	return "default", "backlog", nil
}

func (r *rules) ItemWorkflow(it item.Item) (*workflow.Workflow, error) {
	states := map[string][]string{"default": {"backlog", "doing", "done"}, "bugflow": {"triage", "fixing"}}[it.Workflow]
	if states == nil {
		return nil, fmt.Errorf("workflow %q does not exist", it.Workflow)
	}
	w := &workflow.Workflow{Name: it.Workflow, States: map[string]workflow.State{}}
	for i, s := range states {
		w.States[s] = workflow.State{Start: i == 0, Terminal: s == "done"}
	}
	return w, nil
}

type home struct {
	w      *world
	Ledger *ledger.Store
	cache  *cache.Cache
	Choose Chooser
}

func (w *world) home(t *testing.T, choose Chooser) *home {
	t.Helper()
	dir := t.TempDir()
	l, err := ledger.Open(filepath.Join(dir, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := cache.Open(filepath.Join(dir, "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &home{w: w, Ledger: l, cache: c, Choose: choose}
}

func (h *home) Pull(ctx context.Context) (Result, error) {
	d := h.w.dev()
	d.Ledger, d.Cache = h.Ledger, h.cache
	r := &Replicator{Ledger: h.Ledger, Store: d, Refs: kernel.BlobRefs, Cache: h.cache}
	if h.Choose != nil {
		r.Choose = h.Choose
	}
	return r.Pull(ctx)
}

func chainOf(t *testing.T, s *home, id string) []ledger.Event {
	t.Helper()
	evs, err := s.Ledger.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func hashes(evs []ledger.Event) string {
	var h []string
	for _, e := range evs {
		h = append(h, e.Hash)
	}
	return strings.Join(h, ",")
}

func TestPullPlacesByRules(t *testing.T) {
	w := newWorld(t)
	bug := w.srv.SeedItem(w.project, map[string]any{"kind": "story", "title": "a bug", "category": "bug"})
	plain := w.srv.SeedItem(w.project, map[string]any{"kind": "story", "title": "plain"})
	a := w.home(t, &rules{})
	res, err := a.Pull(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Placed) != 2 {
		t.Fatalf("placed %v", res.Placed)
	}
	for id, want := range map[string][2]string{bug: {"bugflow", "triage"}, plain: {"default", "backlog"}} {
		evs := chainOf(t, a, id)
		if len(evs) != 3 || evs[1].Kind != item.KindUpdated || evs[2].Kind != item.KindTransitioned {
			t.Fatalf("%s chain = %v", id, evs)
		}
		var upd map[string]any
		if err := json.Unmarshal(evs[1].Payload, &upd); err != nil || upd["workflow"] != want[0] || upd["status"] != nil || len(upd) != 1 {
			t.Errorf("%s item.updated = %s", id, evs[1].Payload)
		}
		var mv item.Move
		if err := json.Unmarshal(evs[2].Payload, &mv); err != nil || mv.From != "" || mv.To != want[1] {
			t.Errorf("%s item.transitioned = %s", id, evs[2].Payload)
		}
		if evs[1].Actor != Actor || evs[2].Actor != Actor {
			t.Errorf("%s placing actors = %s, %s", id, evs[1].Actor, evs[2].Actor)
		}
		it, err := item.Fold(evs)
		if err != nil || it.Workflow != want[0] || it.Status != want[1] {
			t.Errorf("%s folds to %s/%s, %v", id, it.Workflow, it.Status, err)
		}
		var server []string
		for _, e := range w.srv.Events(w.project, id) {
			server = append(server, e.GetHash())
		}
		if strings.Join(server, ",") != hashes(evs) {
			t.Errorf("%s: the server's chain is not the local one", id)
		}
	}
	res, err = a.Pull(context.Background())
	if err != nil || len(res.Placed) != 0 || len(chainOf(t, a, bug)) != 3 {
		t.Fatalf("second pull placed %v (%v)", res.Placed, err)
	}
}

func TestSecondHomeAppliesNothing(t *testing.T) {
	w := newWorld(t)
	id := w.srv.SeedItem(w.project, map[string]any{"kind": "story", "title": "shared", "category": "bug"})
	a, b := w.home(t, &rules{}), w.home(t, &rules{})
	if _, err := a.Pull(context.Background()); err != nil {
		t.Fatal(err)
	}
	res, err := b.Pull(context.Background())
	if err != nil || len(res.Placed) != 0 {
		t.Fatalf("b placed %v (%v)", res.Placed, err)
	}
	if hashes(chainOf(t, b, id)) != hashes(chainOf(t, a, id)) {
		t.Fatal("b's chain differs from a's")
	}
}

func TestRaceLoserImportsWinnersPlacement(t *testing.T) {
	w := newWorld(t)
	id := w.srv.SeedItem(w.project, map[string]any{"kind": "story", "title": "raced", "category": "bug"})
	b := w.home(t, &rules{})
	a := w.home(t, &rules{before: func() {
		if _, err := b.Pull(context.Background()); err != nil {
			t.Errorf("b's pull: %v", err)
		}
	}})
	res, err := a.Pull(context.Background())
	if err != nil {
		t.Fatalf("a's pull: %v", err)
	}
	if len(res.Placed) != 0 {
		t.Errorf("the loser placed %v", res.Placed)
	}
	ae, be := chainOf(t, a, id), chainOf(t, b, id)
	if len(ae) != 3 || hashes(ae) != hashes(be) {
		t.Fatalf("a's chain %d events, equal to b's: %v", len(ae), hashes(ae) == hashes(be))
	}
	if err := ledger.VerifyChain(id, ae); err != nil {
		t.Fatal(err)
	}
	if got := w.serverHashes(id); strings.Join(got, ",") != hashes(be) {
		t.Fatalf("the server holds %v, want b's chain", got)
	}
}

func TestUnpushedLocalEventsAreNotPlacedOver(t *testing.T) {
	w := newWorld(t)
	id := w.srv.SeedItem(w.project, map[string]any{"kind": "story", "title": "edited"})
	a := w.home(t, nil)
	if _, err := a.Pull(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Ledger.Append(id, "note.added", "me", map[string]string{"n": "local"}); err != nil {
		t.Fatal(err)
	}
	a.Choose = &rules{}
	res, err := a.Pull(context.Background())
	if err != nil || len(res.Placed) != 0 || len(res.Unplaced) != 1 || res.Unplaced[0] != id {
		t.Fatalf("placed %v unplaced %v (%v)", res.Placed, res.Unplaced, err)
	}
}

type refusingRules struct{ rules }

func (r *refusingRules) WorkflowFor(it item.Item) (string, string, error) {
	if it.Repo == "infra" {
		return "", "", &kernel.PartUnresolved{Item: it.ID, Repo: it.Repo}
	}
	return r.rules.WorkflowFor(it)
}

func TestPullLeavesAnUnresolvedPartsItemUnplaced(t *testing.T) {
	w := newWorld(t)
	infra := w.srv.SeedItem(w.project, map[string]any{"kind": "story", "title": "infra", "repo": "infra"})
	plain := w.srv.SeedItem(w.project, map[string]any{"kind": "story", "title": "plain"})
	a := w.home(t, &refusingRules{})
	res, err := a.Pull(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Placed) != 1 || res.Placed[0] != plain {
		t.Errorf("placed %v", res.Placed)
	}
	if len(res.Unplaced) != 1 || res.Unplaced[0] != infra {
		t.Errorf("unplaced %v", res.Unplaced)
	}
	if n := len(chainOf(t, a, infra)); n != 1 {
		t.Errorf("the unresolved part's item has %d events", n)
	}
}

type unregisteredRules struct{ rules }

func (r *unregisteredRules) WorkflowFor(it item.Item) (string, string, error) {
	if it.Repo == "ghost" {
		return "", "", &kernel.RepoUnregistered{Item: it.ID, Kind: it.Kind, Repo: it.Repo, Registered: "self"}
	}
	return r.rules.WorkflowFor(it)
}

func TestPullLeavesAnUnregisteredRepoItemNeedingARepo(t *testing.T) {
	w := newWorld(t)
	ghost := w.srv.SeedItem(w.project, map[string]any{"kind": "story", "title": "ghost", "repo": "ghost"})
	plain := w.srv.SeedItem(w.project, map[string]any{"kind": "story", "title": "plain"})
	a := w.home(t, &unregisteredRules{})
	for range 2 {
		res, err := a.Pull(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(res.NeedsRepo) != 1 || res.NeedsRepo[0] != ghost {
			t.Errorf("needs repo %v", res.NeedsRepo)
		}
		if slices.Contains(res.Placed, ghost) || slices.Contains(res.Unplaced, ghost) {
			t.Errorf("placed %v unplaced %v", res.Placed, res.Unplaced)
		}
	}
	if n := len(chainOf(t, a, ghost)); n != 1 {
		t.Errorf("the unregistered repo's item has %d local events", n)
	}
	if n := len(w.srv.Events(w.project, ghost)); n != 1 {
		t.Errorf("the unregistered repo's item has %d store events", n)
	}
	if n := len(chainOf(t, a, plain)); n != 3 {
		t.Errorf("the repo-less item has %d events, want it placed", n)
	}
}

func migrated(t *testing.T, w *world, withWorkflow bool, state string) string {
	t.Helper()
	id := w.srv.SeedItem(w.project, map[string]any{"kind": "story", "title": "migrated"})
	if withWorkflow {
		w.srv.SeedEvent(w.project, id, item.KindUpdated, "source", map[string]any{"workflow": "source-flow"})
		w.srv.SeedEvent(w.project, id, item.KindTransitioned, "source", item.Move{From: "", To: "wip"})
	}
	w.srv.SeedEvent(w.project, id, item.KindUpdated, "satelle-server", map[string]any{"moved_state": state, "repo": "satelle"})
	return id
}

func checkPlacedAt(t *testing.T, evs []ledger.Event, from, to string) {
	t.Helper()
	mv := item.FindMoved(evs)
	if mv.At < 0 || len(evs) != mv.At+3 {
		t.Fatalf("chain of %d events, moved at %d", len(evs), mv.At)
	}
	upd, tr := evs[mv.At+1], evs[mv.At+2]
	var f map[string]any
	if err := json.Unmarshal(upd.Payload, &f); err != nil || upd.Kind != item.KindUpdated || f["workflow"] != "default" || len(f) != 1 {
		t.Errorf("placing item.updated = %s %s", upd.Kind, upd.Payload)
	}
	var m item.Move
	if err := json.Unmarshal(tr.Payload, &m); err != nil || tr.Kind != item.KindTransitioned || m.From != from || m.To != to {
		t.Errorf("placing item.transitioned = %s %s", tr.Kind, tr.Payload)
	}
	if upd.Actor != Actor || tr.Actor != Actor {
		t.Errorf("placing actors = %s, %s", upd.Actor, tr.Actor)
	}
	it, err := item.Fold(evs)
	if err != nil || it.Workflow != "default" || it.Status != to {
		t.Errorf("folds to %s/%s, %v", it.Workflow, it.Status, err)
	}
}

func TestPullPlacesAMigratedChainAtMovedState(t *testing.T) {
	w := newWorld(t)
	bare := migrated(t, w, false, "doing")
	flowed := migrated(t, w, true, "doing")
	a := w.home(t, &rules{})
	res, err := a.Pull(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Placed) != 2 {
		t.Fatalf("placed %v", res.Placed)
	}
	for id, from := range map[string]string{bare: "", flowed: "wip"} {
		evs := chainOf(t, a, id)
		checkPlacedAt(t, evs, from, "doing")
		if strings.Join(w.serverHashes(id), ",") != hashes(evs) {
			t.Errorf("%s: the server's chain is not the local one", id)
		}
	}
}

func TestPullPlacesATerminalMovedStateWithTheMark(t *testing.T) {
	w := newWorld(t)
	done := migrated(t, w, true, "done")
	doing := migrated(t, w, true, "doing")
	a := w.home(t, &rules{})
	if res, err := a.Pull(context.Background()); err != nil || len(res.Placed) != 2 {
		t.Fatalf("placed %v (%v)", res.Placed, err)
	}
	for id, want := range map[string]struct {
		to       string
		terminal bool
	}{done: {"done", true}, doing: {"doing", false}} {
		evs := chainOf(t, a, id)
		checkPlacedAt(t, evs, "wip", want.to)
		var m item.Move
		if err := json.Unmarshal(evs[len(evs)-1].Payload, &m); err != nil || m.Terminal != want.terminal {
			t.Errorf("%s placed with %s, want terminal %v", want.to, evs[len(evs)-1].Payload, want.terminal)
		}
		if it, err := item.Fold(evs); err != nil || it.TerminalMark != want.terminal {
			t.Errorf("%s folds to mark %v (%v), want %v", want.to, it.TerminalMark, err, want.terminal)
		}
	}
}

func TestPullPlacesAnUnknownMovedStateAtStart(t *testing.T) {
	w := newWorld(t)
	id := migrated(t, w, true, "nowhere")
	a := w.home(t, &rules{})
	res, err := a.Pull(context.Background())
	if err != nil || len(res.Placed) != 1 {
		t.Fatalf("placed %v (%v)", res.Placed, err)
	}
	evs := chainOf(t, a, id)
	checkPlacedAt(t, evs, "wip", "backlog")
	mv := item.FindMoved(evs)
	if !mv.Unmoved() || mv.PlacedTo != "backlog" || mv.State != "nowhere" {
		t.Errorf("moved = %+v", mv)
	}
}

func TestPullLeavesPlacedAndUnmigratedChains(t *testing.T) {
	w := newWorld(t)
	moved := migrated(t, w, true, "doing")
	plain := w.srv.SeedItem(w.project, map[string]any{"kind": "story", "title": "flowed"})
	w.srv.SeedEvent(w.project, plain, item.KindUpdated, "source", map[string]any{"workflow": "source-flow"})
	w.srv.SeedEvent(w.project, plain, item.KindTransitioned, "source", item.Move{From: "", To: "wip"})
	a := w.home(t, &rules{})
	res, err := a.Pull(context.Background())
	if err != nil || len(res.Placed) != 1 || res.Placed[0] != moved {
		t.Fatalf("placed %v (%v)", res.Placed, err)
	}
	if got := chainOf(t, a, plain); len(got) != 3 || strings.Join(w.serverHashes(plain), ",") != hashes(got) {
		t.Fatalf("the unmigrated chain changed: %d events", len(got))
	}
	before := hashes(chainOf(t, a, moved))
	res, err = a.Pull(context.Background())
	if err != nil || len(res.Placed) != 0 || len(res.Unplaced) != 0 {
		t.Fatalf("second pull placed %v unplaced %v (%v)", res.Placed, res.Unplaced, err)
	}
	if hashes(chainOf(t, a, moved)) != before {
		t.Fatal("the second pull changed the placed chain")
	}
	b := w.home(t, &rules{})
	res, err = b.Pull(context.Background())
	if err != nil || len(res.Placed) != 0 {
		t.Fatalf("b placed %v (%v)", res.Placed, err)
	}
	if hashes(chainOf(t, b, moved)) != before {
		t.Fatal("b's chain differs from a's")
	}
}
