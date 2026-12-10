package ledger

import (
	"testing"
	"time"
)

func linkedChain(t *testing.T, item string, n int) []Event {
	t.Helper()
	var out []Event
	prev := ""
	for i := range n {
		e, err := Relink(Event{ID: item + "-e" + string(rune('a'+i)), Item: item, Kind: "item.updated", At: time.Unix(int64(i), 0).UTC(), Actor: "t"}, prev)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
		prev = e.Hash
	}
	return out
}

func TestLinksVerifiesTheChainAfterItsBase(t *testing.T) {
	chain := linkedChain(t, "sto_1", 3)
	if !Links("sto_1", nil, chain) {
		t.Fatal("a whole chain from the empty head does not link")
	}
	if !Links("sto_1", chain[:1], chain[1:]) {
		t.Fatal("the tail after its base does not link")
	}
	if Links("sto_1", nil, chain[1:]) {
		t.Fatal("a tail linked to the empty head")
	}
	if Links("sto_2", nil, chain) {
		t.Fatal("events of another item linked")
	}
	tampered := append([]Event(nil), chain...)
	tampered[1].Actor = "someone else"
	if Links("sto_1", nil, tampered) {
		t.Fatal("an event whose hash does not match its content linked")
	}
	if !Links("sto_1", chain, nil) {
		t.Fatal("no events after a base does not link")
	}
}
