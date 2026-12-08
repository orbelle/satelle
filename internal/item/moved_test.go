package item

import (
	"encoding/json"
	"testing"

	"github.com/bobmcallan/satelle/internal/ledger"
)

func movedEv(kind, actor string, payload any) ledger.Event {
	raw, _ := json.Marshal(payload)
	return ledger.Event{Kind: kind, Actor: actor, Payload: raw}
}

func TestFindMoved(t *testing.T) {
	created := movedEv(KindCreated, "me", map[string]any{"kind": "story"})
	moved := func(s string) ledger.Event {
		return movedEv(KindUpdated, "satelle-server", map[string]any{"moved_state": s})
	}
	placed := func(to string) ledger.Event { return movedEv(KindTransitioned, PlacementActor, Move{To: to}) }
	stamp := movedEv(KindUpdated, PlacementActor, map[string]any{"workflow": "default"})
	byUser := movedEv(KindTransitioned, "me", Move{From: "backlog", To: "done"})
	cases := []struct {
		name             string
		chain            []ledger.Event
		want             Moved
		pending, unmoved bool
	}{
		{"no moved event", []ledger.Event{created, stamp, placed("backlog")}, Moved{At: -1, Placed: -1, LastMove: 2}, false, false},
		{"moved, not placed", []ledger.Event{created, byUser, moved("doing")}, Moved{State: "doing", At: 2, Placed: -1, LastMove: 1}, true, false},
		{"placed", []ledger.Event{created, moved("doing"), stamp, placed("doing")}, Moved{State: "doing", At: 1, Placed: 3, LastMove: 3, PlacedTo: "doing"}, false, true},
		{"placed then moved by another actor", []ledger.Event{created, moved("x"), stamp, placed("backlog"), byUser}, Moved{State: "x", At: 1, Placed: 3, LastMove: 4, PlacedTo: "backlog"}, false, false},
		{"the latest moved event wins", []ledger.Event{created, moved("a"), stamp, placed("a"), moved("b")}, Moved{State: "b", At: 4, Placed: -1, LastMove: 3}, true, false},
		{"a user move after the moved event is not a placement", []ledger.Event{created, moved("a"), byUser}, Moved{State: "a", At: 1, Placed: -1, LastMove: 2}, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := FindMoved(c.chain)
			if got != c.want || got.Pending() != c.pending || got.Unmoved() != c.unmoved {
				t.Errorf("FindMoved = %+v pending %v unmoved %v, want %+v %v %v", got, got.Pending(), got.Unmoved(), c.want, c.pending, c.unmoved)
			}
		})
	}
}

func TestFindMovedTo(t *testing.T) {
	created := movedEv(KindCreated, "me", map[string]any{"kind": "story"})
	to := func(p, i string) ledger.Event {
		return movedEv(KindUpdated, "satelle-server", map[string]any{"moved_to_project": p, "moved_to_item": i})
	}
	note := movedEv("note", "me", map[string]any{"moved_to_project": "n", "moved_to_item": "sto_n"})
	cases := []struct {
		name  string
		chain []ledger.Event
		want  ledger.MovedTo
		ok    bool
	}{
		{"no move", []ledger.Event{created}, ledger.MovedTo{}, false},
		{"moved", []ledger.Event{created, to("dest", "sto_b")}, ledger.MovedTo{Project: "dest", Item: "sto_b"}, true},
		{"the latest wins", []ledger.Event{created, to("a", "sto_a"), to("b", "sto_b")}, ledger.MovedTo{Project: "b", Item: "sto_b"}, true},
		{"both keys are needed", []ledger.Event{created, to("dest", ""), to("", "sto_b")}, ledger.MovedTo{}, false},
		{"only item.updated counts", []ledger.Event{created, note}, ledger.MovedTo{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := FindMovedTo(c.chain)
			if got != c.want || ok != c.ok {
				t.Errorf("FindMovedTo = %+v, %v; want %+v, %v", got, ok, c.want, c.ok)
			}
		})
	}
}

func TestMovedAwayPrefersTheChain(t *testing.T) {
	s, err := ledger.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := MovedAway(s, "sto_a", nil); ok || err != nil {
		t.Fatalf("MovedAway with no record = %v, %v", ok, err)
	}
	rec := ledger.MovedTo{Project: "dest", ProjectID: "prj_1", Item: "sto_r"}
	if err := s.MarkMoved("sto_a", rec); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := MovedAway(s, "sto_a", nil); !ok || err != nil || got != rec {
		t.Fatalf("MovedAway from the record = %+v, %v, %v", got, ok, err)
	}
	chain := []ledger.Event{movedEv(KindUpdated, "satelle-server", map[string]any{"moved_to_project": "other", "moved_to_item": "sto_c"})}
	if got, ok, _ := MovedAway(s, "sto_a", chain); !ok || got.Item != "sto_c" {
		t.Fatalf("MovedAway from the chain = %+v, %v", got, ok)
	}
}
