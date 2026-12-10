package item

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/ledger"
)

func ownerEvent(t *testing.T, kind string, payload any) ledger.Event {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return ledger.Event{Item: "sto_1", Kind: kind, Payload: b}
}

func TestFoldOwner(t *testing.T) {
	created := ownerEvent(t, KindCreated, map[string]any{"kind": "story", "title": "t", "owner": "ada@example.com"})
	it, err := Fold([]ledger.Event{created})
	if err != nil || it.Owner != "ada@example.com" {
		t.Fatalf("created with an owner folds to %q: %v", it.Owner, err)
	}

	forged := ownerEvent(t, KindUpdated, map[string]any{"owner": "bob@example.com", "title": "u"})
	it, err = Fold([]ledger.Event{created, forged})
	if err != nil || it.Owner != "ada@example.com" || it.Title != "u" {
		t.Fatalf("an item.updated owner key changed the owner: %+v %v", it, err)
	}

	handover := ownerEvent(t, KindOwnerChanged, OwnerChange{From: "ada@example.com", To: "bob@example.com", By: "ada@example.com"})
	it, err = Fold([]ledger.Event{created, handover})
	if err != nil || it.Owner != "bob@example.com" {
		t.Fatalf("owner.changed folds to %q: %v", it.Owner, err)
	}

	old := ownerEvent(t, KindCreated, map[string]any{"kind": "story", "title": "t"})
	if it, _ := Fold([]ledger.Event{old}); it.Owner != "" {
		t.Fatalf("a chain from before owners folds to %q", it.Owner)
	}
	if b, _ := json.Marshal(Item{ID: "sto_2"}); strings.Contains(string(b), `"owner"`) {
		t.Fatalf("an unowned item shows an owner key: %s", b)
	}
	if !Folded(KindOwnerChanged) {
		t.Fatal("owner.changed is not read by the folds, so satelle ledger append could forge it")
	}
}
