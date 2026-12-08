package kernel

import (
	"fmt"
	"strings"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

const (
	HoldTransition = "transition"
	HoldPerform    = "perform"
)

type RequestHoldError struct {
	Item, Kind, Verb string
	Requests         []item.Request
}

func (e *RequestHoldError) Error() string {
	parts := make([]string, 0, len(e.Requests))
	for _, r := range e.Requests {
		parts = append(parts, fmt.Sprintf("open request %s (class %s) waits on %s", r.ID, r.Class, r.Addressee.String()))
	}
	verb := e.Verb
	if verb == "" {
		verb = HoldTransition
	}
	return fmt.Sprintf("%s: %s; no %s until it is answered or withdrawn (satelle %s wait %s --for request:%s)",
		e.Item, strings.Join(parts, "; "), verb, e.Kind, e.Item, e.Requests[0].ID)
}

func (k *Kernel) HoldingRequests(itemID string) ([]item.Request, error) {
	events, err := k.Ledger.Read(itemID)
	if err != nil {
		return nil, err
	}
	return holdingIn(events), nil
}

func holdingIn(chain []ledger.Event) []item.Request {
	var out []item.Request
	for _, r := range item.FoldAnswers(item.FoldRequests(chain, chain, chain), chain) {
		if r.Holds() {
			out = append(out, r)
		}
	}
	return out
}

func holdError(it item.Item, verb string, chain []ledger.Event) error {
	held := holdingIn(chain)
	if len(held) == 0 {
		return nil
	}
	return &RequestHoldError{Item: it.ID, Kind: it.Kind, Verb: verb, Requests: held}
}

func (k *Kernel) held(id string) bool {
	rows, err := k.HoldingRequests(id)
	return err == nil && len(rows) > 0
}
