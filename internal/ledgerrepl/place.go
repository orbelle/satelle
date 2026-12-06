package ledgerrepl

import (
	"context"
	"errors"
	"fmt"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

const placeAttempts = 3

func (r *Replicator) place(ctx context.Context, res *Result, id string) error {
	for range placeAttempts {
		local, err := r.Ledger.Read(id)
		if err != nil || len(local) == 0 {
			return err
		}
		it, err := item.Fold(local)
		if err != nil {
			return nil
		}
		mv := item.FindMoved(local)
		if it.Workflow != "" && !mv.Pending() {
			return nil
		}
		lst, err := r.listOne(ctx, id)
		if err != nil {
			return err
		}
		c := lst.Chains[id]
		if c.Len != len(local) || c.Hole >= 0 {
			res.Unplaced = append(res.Unplaced, id)
			return nil
		}
		h := c.Head
		if h == "" {
			if h, err = r.Store.HashAt(ctx, id, c.Len-1); err != nil {
				return err
			}
		}
		head := local[len(local)-1].Hash
		if h != head {
			res.Unplaced = append(res.Unplaced, id)
			return nil
		}
		draft := it
		if mv.Pending() {
			draft.Workflow = ""
		}
		name, start, err := r.Choose.WorkflowFor(draft)
		if err != nil {
			var nr interface{ NeedsRepo() bool }
			if errors.As(err, &nr) && nr.NeedsRepo() {
				res.NeedsRepo = append(res.NeedsRepo, id)
				return nil
			}
			var u interface{ Unplaceable() bool }
			if errors.As(err, &u) && u.Unplaceable() {
				res.Unplaced = append(res.Unplaced, id)
				return nil
			}
			return fmt.Errorf("place %s: %w", id, err)
		}
		land, terminal := r.placeAt(draft, name, start, mv)
		f, m := item.Placement(name, it.Status, land, terminal)
		e1, err := r.Ledger.NewEvent(id, item.KindUpdated, Actor, f, head)
		if err != nil {
			return err
		}
		e2, err := r.Ledger.NewEvent(id, item.KindTransitioned, Actor, m, e1.Hash)
		if err != nil {
			return err
		}
		placed := []ledger.Event{e1, e2}
		n, _, err := r.Store.Offer(ctx, id, len(local), placed)
		if n > 0 {
			if _, ierr := r.Ledger.Import(append(append([]ledger.Event(nil), local...), placed[:n]...)); ierr != nil {
				return fmt.Errorf("place %s: %w", id, ierr)
			}
		}
		if err != nil {
			return err
		}
		if n == len(placed) {
			res.Placed = append(res.Placed, id)
			return nil
		}
		lst, err = r.listOne(ctx, id)
		if err != nil {
			return err
		}
		c, ok := lst.Chains[id]
		if !ok {
			break
		}
		if pulled, err := r.pullOne(ctx, res, id, c); err != nil || !pulled {
			return err
		}
	}
	res.Unplaced = append(res.Unplaced, id)
	return nil
}

func (r *Replicator) placeAt(it item.Item, name, start string, mv item.Moved) (string, bool) {
	it.Workflow = name
	w, err := r.Choose.ItemWorkflow(it)
	if err != nil {
		return start, false
	}
	land := start
	if _, ok := w.States[mv.State]; ok && mv.Pending() {
		land = mv.State
	}
	return land, w.States[land].Terminal
}

func (r *Replicator) listOne(ctx context.Context, id string) (Listing, error) {
	lst, err := r.Store.Chains(ctx, []string{id})
	if line, ok := lst.Refused[id]; ok && err == nil {
		return lst, &refusal{line}
	}
	return lst, err
}
