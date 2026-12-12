package item

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/bobmcallan/satelle/internal/ledger"
)

type Reapply struct {
	OK  bool
	Why string
}

func Reappliable(storeTail []ledger.Event, local ledger.Event) (Reapply, error) {
	switch local.Kind {
	case KindAttachmentAdd:
		return reapplyAttachment(storeTail, local)
	case KindUpdated:
		return reapplyUpdate(storeTail, local)
	}
	return Reapply{Why: fmt.Sprintf("%q is not re-applied; only attachments and item.updated fields are", local.Kind)}, nil
}

func reapplyAttachment(storeTail []ledger.Event, local ledger.Event) (Reapply, error) {
	var a Attachment
	if err := local.Decode(&a); err != nil {
		return Reapply{}, err
	}
	if a.Operator {
		return Reapply{Why: "an operator's record; the operator records it again"}, nil
	}
	for _, e := range storeTail {
		if e.Kind != KindAttachmentAdd {
			continue
		}
		var s Attachment
		if err := e.Decode(&s); err != nil {
			return Reapply{}, err
		}
		if s.Name == a.Name {
			return Reapply{Why: fmt.Sprintf("the store attached %q after the fork", a.Name)}, nil
		}
	}
	return Reapply{OK: true}, nil
}

func reapplyUpdate(storeTail []ledger.Event, local ledger.Event) (Reapply, error) {
	if movedState(local) != "" || IsQueueFileEvent(local) {
		return Reapply{Why: "a satelle-written update, not an edit"}, nil
	}
	keys, err := UpdatedFields(local)
	if err != nil {
		return Reapply{}, err
	}
	if len(keys) == 0 {
		return Reapply{Why: "sets no field"}, nil
	}
	fields, err := ledger.WithOrigin(local.Payload, nil)
	if err != nil {
		return Reapply{}, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(fields, &raw); err != nil {
		return Reapply{}, err
	}
	for _, k := range slices.Sorted(maps.Keys(raw)) {
		if !descriptiveFields[k] {
			return Reapply{Why: fmt.Sprintf("sets %s, which adopt does not re-apply", k)}, nil
		}
	}
	store, err := storeSetFields(storeTail)
	if err != nil {
		return Reapply{}, err
	}
	var both []string
	for _, k := range keys {
		k = normalField(k)
		if store[k] && !slices.Contains(both, k) {
			both = append(both, k)
		}
	}
	if len(both) > 0 {
		slices.Sort(both)
		return Reapply{Why: fmt.Sprintf("the store set %s after the fork", strings.Join(both, ", "))}, nil
	}
	return Reapply{OK: true}, nil
}

func storeSetFields(storeTail []ledger.Event) (map[string]bool, error) {
	set := map[string]bool{}
	for _, e := range storeTail {
		if e.Kind != KindUpdated && e.Kind != KindCreated {
			continue
		}
		keys, err := fieldKeys(e)
		if err != nil {
			return nil, err
		}
		for _, k := range keys {
			set[normalField(k)] = true
		}
	}
	return set, nil
}

func normalField(k string) string {
	if k == "assignee" {
		return "assignees"
	}
	return k
}
