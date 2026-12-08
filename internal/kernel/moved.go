package kernel

import (
	"fmt"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

type ItemMoved struct {
	Item string
	To   ledger.MovedTo
}

func (e *ItemMoved) Error() string {
	return fmt.Sprintf("item %s moved to %s; it is read-only on this machine: change it in project %s", e.Item, e.To.Text(), e.To.Project)
}

func (k *Kernel) MovedTo(it item.Item) (ledger.MovedTo, bool) {
	events, err := k.Ledger.Read(it.ID)
	if err != nil {
		return ledger.MovedTo{}, false
	}
	to, ok, err := item.MovedAway(k.Ledger, it.ID, events)
	return to, ok && err == nil
}

func (k *Kernel) refuseMoved(id string, events []ledger.Event) error {
	to, ok, err := item.MovedAway(k.Ledger, id, events)
	if err != nil {
		return err
	}
	if ok {
		return &ItemMoved{Item: id, To: to}
	}
	return nil
}
