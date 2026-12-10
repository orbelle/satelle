package mirror_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/mirror"
)

func linkedEvents(t *testing.T, itemID string, n int) []ledger.Event {
	t.Helper()
	prev := ""
	var out []ledger.Event
	for i := range n {
		e, err := ledger.Relink(ledger.Event{
			ID: fmt.Sprintf("%s-%d", itemID, i), Item: itemID, Kind: "item.updated",
			At: time.Date(2026, 12, 1, 9, 0, i, 0, time.UTC), Actor: "ada", Payload: []byte(`{}`),
		}, prev)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
		prev = e.Hash
	}
	return out
}

func TestAppendChainKeepsOneLinkedChainPerItem(t *testing.T) {
	ctx := context.Background()
	s, _ := openPathStore(t)
	const key = "rk-chain"
	now := time.Now()
	events := linkedEvents(t, "sto_a", 3)
	if _, err := s.AppendChain(ctx, key, "sto_a", "", events[:1], now); !errors.Is(err, mirror.ErrPartitionUnknown) {
		t.Fatalf("append to an unseeded partition: %v", err)
	}
	if _, err := s.TouchPush(ctx, key, "p", now, true); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplySnapshot(ctx, key, []mirror.KindRows{{Kind: "story"}}, nil, now, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendChain(ctx, key, "sto_a", "", nil, now); !errors.Is(err, mirror.ErrNoEvents) {
		t.Fatalf("an empty append: %v", err)
	}
	if got, err := s.AppendChain(ctx, key, "sto_a", "", events[:2], now); err != nil || got.Stale != nil || got.Head != events[1].Hash || got.First != 1 {
		t.Fatalf("first append = %+v, %v", got, err)
	}
	stale, err := s.AppendChain(ctx, key, "sto_a", events[0].Hash, events[2:], now)
	if err != nil || stale.Stale == nil || stale.Stale.Head != events[1].Hash || len(stale.Stale.Missing) != 1 || stale.Stale.Missing[0].Hash != events[1].Hash {
		t.Fatalf("append on a stale head = %+v, %v", stale, err)
	}
	forged := append([]ledger.Event(nil), events[2:]...)
	forged[0].Actor = "mallory"
	if _, err := s.AppendChain(ctx, key, "sto_a", events[1].Hash, forged, now); !errors.Is(err, mirror.ErrChainLinks) {
		t.Fatalf("append of a forged event: %v", err)
	}
	if got, err := s.AppendChain(ctx, key, "sto_a", events[1].Hash, events[2:], now); err != nil || got.First != 3 {
		t.Fatalf("append at the head = %+v, %v", got, err)
	}
	chain, err := s.LocalChain(ctx, key, "sto_a")
	if err != nil || len(chain) != 3 || chain[2].Hash != events[2].Hash {
		t.Fatalf("stored chain = %d events, %v", len(chain), err)
	}
	if _, err := s.AppendChain(ctx, key, "sto_b", "", linkedEvents(t, "sto_b", 1), now); err != nil {
		t.Fatal(err)
	}
	heads, err := s.ChainHeads(ctx, key)
	if err != nil || len(heads) != 2 || heads[0] != (mirror.Head{Item: "sto_a", Hash: events[2].Hash, Seq: 3}) || heads[1].Item != "sto_b" {
		t.Fatalf("heads = %+v, %v", heads, err)
	}
}

func TestDeletePartitionDropsItsAttachmentBodies(t *testing.T) {
	ctx := context.Background()
	s, _ := openPathStore(t)
	const key = "rk-bodies"
	now := time.Now()
	if _, err := s.TouchPush(ctx, key, "p", now, true); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplySnapshot(ctx, key, []mirror.KindRows{{Kind: "story"}}, nil, now, true); err != nil {
		t.Fatal(err)
	}
	blob := mirror.Blob{Item: "sto_a", Name: "plan.md", SHA256: "abc", Size: 4, MediaType: "text/markdown", Body: []byte("plan")}
	if created, err := s.PutAttachment(ctx, key, blob, now); err != nil || !created {
		t.Fatalf("put = %v, %v", created, err)
	}
	if created, err := s.PutAttachment(ctx, key, blob, now); err != nil || created {
		t.Fatalf("the same body again = %v, %v, want no second row", created, err)
	}
	if err := s.DeletePartition(ctx, key); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.GetAttachment(ctx, key, "sto_a", "plan.md", "abc"); err != nil || ok {
		t.Fatalf("the body outlived its partition: ok=%v err=%v", ok, err)
	}
}
