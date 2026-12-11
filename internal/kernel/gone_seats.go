package kernel

import (
	"encoding/json"

	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/seatlife"
	"github.com/bobmcallan/satelle/internal/workflow"
)

type seatStanding interface {
	Standing(here string, s item.Seat) (seatlife.Standing, seatlife.Evidence)
}

func (k *Kernel) standing() (seatStanding, bool) {
	if k.Machine == "" || k.Sessions == nil {
		return nil, false
	}
	st, ok := k.Sessions.(seatStanding)
	return st, ok
}

func (k *Kernel) goneCandidates(it item.Item, events []ledger.Event, w *workflow.Workflow, tr *workflow.Transition, session string) []item.Seat {
	if len(tr.Groups) == 0 || w.States[it.Status].EditScope() == workflow.EditsTree {
		return nil
	}
	st, ok := k.standing()
	if !ok {
		return nil
	}
	var out []item.Seat
	for _, s := range item.FoldSeats(events) {
		if s.Session == session {
			continue
		}
		if g, _ := st.Standing(k.Machine, s); g == seatlife.Gone {
			out = append(out, s)
		}
	}
	return out
}

func seatView(id string, events []ledger.Event, cands []item.Seat) []ledger.Event {
	view := make([]ledger.Event, len(events), len(events)+len(cands))
	copy(view, events)
	for _, s := range cands {
		payload, _ := json.Marshal(item.SeatRelease{Session: s.Session})
		view = append(view, ledger.Event{Item: id, Kind: item.KindSeatReleased, Payload: payload})
	}
	return view
}

func (k *Kernel) anchored(it item.Item, view []ledger.Event) bool {
	st, ok := k.standing()
	if !ok {
		return false
	}
	if _, err := k.worktreeOf(it, view); err != nil {
		return false
	}
	rec, err := LiveCheckout(it, view)
	if err != nil || rec == "" {
		return false
	}
	for _, s := range item.FoldSeats(view) {
		if s.Checkout != rec {
			continue
		}
		if g, _ := st.Standing(k.Machine, s); g == seatlife.Here {
			return true
		}
	}
	return false
}

func judgedAccept(results []gate.Result) bool {
	for _, r := range results {
		if r.Result == gate.Accept || r.Result == gate.Carried {
			return true
		}
	}
	return false
}
