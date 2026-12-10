package remotenode

import (
	"fmt"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/ledger"
)

type SeatInRecord struct{ Item, Reason string }

func (e *SeatInRecord) Error() string {
	return fmt.Sprintf("the node's record of %s breaks the owner rule: %s", e.Item, e.Reason)
}

func ownerAdded(id string, events []ledger.Event, p int, seat func(it item.Item) error) error {
	for i := p; i < len(events); i++ {
		switch events[i].Kind {
		case item.KindOwnerChanged:
			return &SeatInRecord{Item: id, Reason: "a node run made a handover, a person's verb"}
		case item.KindCreated:
			it, err := item.Fold(events[:i+1])
			if err != nil {
				return err
			}
			if it.Owner != "" {
				return &SeatInRecord{Item: id, Reason: fmt.Sprintf("a node run created an item owned by %s; a node has no login, so it creates only unowned items", it.Owner)}
			}
		case item.KindSeatBound:
			it, err := item.Fold(events[:i+1])
			if err != nil {
				return err
			}
			if err := seat(it); err != nil {
				return &SeatInRecord{Item: id, Reason: err.Error()}
			}
		}
	}
	return nil
}

func ownerInRecord(k *kernel.Kernel, chains [][]ledger.Event) error {
	for _, events := range chains {
		id := events[0].Item
		held, err := k.Ledger.Read(id)
		if err != nil {
			return err
		}
		p, err := ledger.SharedPrefix(held, len(events), func(i int) (string, error) { return events[i].Hash, nil })
		if err != nil {
			return err
		}
		seat := func(it item.Item) error {
			if len(held) > 0 {
				here, err := k.Get(id)
				if err != nil {
					return err
				}
				it = here
			}
			return k.SeatOwner(it)
		}
		if err := ownerAdded(id, events, p, seat); err != nil {
			return err
		}
	}
	return nil
}

func pulledHashes(st *ledger.Store) (map[string][]string, error) {
	ids, err := st.Items()
	if err != nil {
		return nil, err
	}
	out := make(map[string][]string, len(ids))
	for _, id := range ids {
		events, err := st.Read(id)
		if err != nil {
			return nil, err
		}
		hashes := make([]string, len(events))
		for i, e := range events {
			hashes[i] = e.Hash
		}
		out[id] = hashes
	}
	return out, nil
}

func nodeOwnerCheck(st *ledger.Store, pulled map[string][]string, judged map[string]bool) error {
	ids, err := st.Items()
	if err != nil {
		return err
	}
	for _, id := range ids {
		events, err := st.Read(id)
		if err != nil {
			return err
		}
		before := pulled[id]
		for i, h := range before {
			if i >= len(events) || events[i].Hash != h {
				return &SeatInRecord{Item: id, Reason: "the node's ledger no longer holds what it pulled"}
			}
		}
		if err := ledger.VerifyChain(id, events); err != nil {
			return &SeatInRecord{Item: id, Reason: "the node's chain does not verify: " + err.Error()}
		}
		p := len(before)
		seat := func(it item.Item) error {
			if it.Owner != "" && !judged[it.ID] {
				return fmt.Errorf("a node run seated story %s, owned by %s, which the fire did not name", it.ID, it.Owner)
			}
			return nil
		}
		if err := ownerAdded(id, events, p, seat); err != nil {
			return err
		}
	}
	return nil
}
