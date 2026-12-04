package ledgerrepl

import (
	"encoding/json"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

func ev(kind, actor string, payload any) ledger.Event {
	raw, _ := json.Marshal(payload)
	return ledger.Event{Kind: kind, Actor: actor, Payload: raw}
}

func TestFindMoved(t *testing.T) {
	created := ev(item.KindCreated, "me", map[string]any{"kind": "story"})
	moved := func(s string) ledger.Event {
		return ev(item.KindUpdated, "satelle-server", map[string]any{"moved_state": s})
	}
	placed := func(to string) ledger.Event { return ev(item.KindTransitioned, Actor, item.Move{To: to}) }
	stamp := ev(item.KindUpdated, Actor, map[string]any{"workflow": "default"})
	byUser := ev(item.KindTransitioned, "me", item.Move{From: "backlog", To: "done"})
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
