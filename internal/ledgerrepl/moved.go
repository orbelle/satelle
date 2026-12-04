package ledgerrepl

import (
	"encoding/json"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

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
		case item.KindUpdated:
			var p struct {
				MovedState string `json:"moved_state"`
			}
			if json.Unmarshal(e.Payload, &p) == nil && p.MovedState != "" {
				m.State, m.At, m.Placed, m.PlacedTo = p.MovedState, i, -1, ""
			}
		case item.KindTransitioned:
			m.LastMove = i
			if m.At >= 0 && m.Placed < 0 && e.Actor == Actor {
				var mv item.Move
				if json.Unmarshal(e.Payload, &mv) == nil {
					m.Placed, m.PlacedTo = i, mv.To
				}
			}
		}
	}
	return m
}

func (m Moved) Pending() bool { return m.At >= 0 && m.Placed < 0 }

func (m Moved) Unmoved() bool { return m.Placed >= 0 && m.LastMove == m.Placed }
