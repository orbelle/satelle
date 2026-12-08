package item

import (
	"encoding/json"

	"github.com/bobmcallan/satelle/internal/ledger"
)

const PlacementActor = "satelle"

type Moved struct {
	State    string
	At       int
	Placed   int
	LastMove int
	PlacedTo string
}

func FindMoved(events []ledger.Event) Moved {
	m := Moved{At: -1, Placed: -1, LastMove: -1}
	for i, e := range events {
		switch e.Kind {
		case KindUpdated:
			if s := movedState(e); s != "" {
				m.State, m.At, m.Placed, m.PlacedTo = s, i, -1, ""
			}
		case KindTransitioned:
			m.LastMove = i
			if m.At >= 0 && m.Placed < 0 && e.Actor == PlacementActor {
				var mv Move
				if json.Unmarshal(e.Payload, &mv) == nil {
					m.Placed, m.PlacedTo = i, mv.To
				}
			}
		}
	}
	return m
}

func movedState(e ledger.Event) string {
	if e.Kind != KindUpdated {
		return ""
	}
	var p struct {
		MovedState string `json:"moved_state"`
	}
	if json.Unmarshal(e.Payload, &p) != nil {
		return ""
	}
	return p.MovedState
}

func FindMovedTo(events []ledger.Event) (ledger.MovedTo, bool) {
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		if e.Kind != KindUpdated {
			continue
		}
		var p struct {
			Project string `json:"moved_to_project"`
			Item    string `json:"moved_to_item"`
		}
		if json.Unmarshal(e.Payload, &p) == nil && p.Project != "" && p.Item != "" {
			return ledger.MovedTo{Project: p.Project, Item: p.Item}, true
		}
	}
	return ledger.MovedTo{}, false
}

func MovedAway(s *ledger.Store, id string, events []ledger.Event) (ledger.MovedTo, bool, error) {
	if to, ok := FindMovedTo(events); ok {
		return to, true, nil
	}
	return s.MovedRecord(id)
}

func (m Moved) Pending() bool { return m.At >= 0 && m.Placed < 0 }

func (m Moved) Unmoved() bool { return m.Placed >= 0 && m.LastMove == m.Placed }
