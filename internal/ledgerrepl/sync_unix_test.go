//go:build !windows

package ledgerrepl

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/ledger"
)

func syncOnce(t *testing.T, s *ledger.Store, st Store) SyncResult {
	t.Helper()
	var out bytes.Buffer
	res, err := replOn(s, st, &out).Sync(ctx)
	if err != nil {
		t.Fatalf("sync: %v\n%s", err, out.String())
	}
	return res
}

func sameAsStore(t *testing.T, name string, s *ledger.Store, o Objects) {
	t.Helper()
	st := &ObjectStore{Objects: o, Name: "test"}
	lst, err := st.Chains(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := s.Items()
	if err != nil {
		t.Fatal(err)
	}
	var stored []string
	for id := range lst.Chains {
		stored = append(stored, id)
	}
	slices.Sort(stored)
	slices.Sort(ids)
	if !slices.Equal(ids, stored) {
		t.Fatalf("%s holds %v, the store %v", name, ids, stored)
	}
	for _, id := range ids {
		local := chain(t, s, id)
		if h := storeHash(t, o, id, len(local)-1); h != local[len(local)-1].Hash || lst.Chains[id].Len != len(local) {
			t.Errorf("%s's head of %s is not the store's", name, id)
		}
	}
}

func TestSyncDisjointNewItemsConverge(t *testing.T) {
	o := fsObjects(t)
	st := func() Store { return &ObjectStore{Objects: o, Name: "test"} }
	a, b := newStore(t), newStore(t)
	add(t, a, "s1", "a", 2)
	add(t, b, "s2", "b", 3)

	if res := syncOnce(t, a, st()); res.Failed() || res.Push.Events != 2 || res.Pull.Events != 0 {
		t.Fatalf("A's first pass %+v", res)
	}
	if res := syncOnce(t, b, st()); res.Failed() || res.Push.Events != 3 || res.Pull.Events != 2 {
		t.Fatalf("B's pass %+v", res)
	}
	if ids, _ := b.Items(); !slices.Contains(ids, "s1") || !slices.Contains(ids, "s2") {
		t.Fatalf("B holds %v", ids)
	}
	if res := syncOnce(t, a, st()); res.Failed() || res.Push.Events != 0 || res.Pull.Events != 3 {
		t.Fatalf("A's second pass %+v", res)
	}
	sameAsStore(t, "A", a, o)
	sameAsStore(t, "B", b, o)
	for name, s := range map[string]*ledger.Store{"A": a, "B": b} {
		if res := syncOnce(t, s, st()); res.Push.Events != 0 || res.Pull.Events != 0 || res.Failed() {
			t.Errorf("%s's idle pass wrote %+v", name, res)
		}
	}
}

type countingStore struct {
	Store
	offers, events int
}

func (c *countingStore) Offer(ctx context.Context, item string, seq int, events []ledger.Event) (int, string, error) {
	c.offers++
	return c.Store.Offer(ctx, item, seq, events)
}

func (c *countingStore) Events(ctx context.Context, item string, from, to int) ([]ledger.Event, error) {
	c.events++
	return c.Store.Events(ctx, item, from, to)
}

func TestSyncLeavesInSyncAndDivergedAlone(t *testing.T) {
	o := newMem()
	a, b := shared(t, o, 2)
	add(t, a, "same", "s", 2)
	push(t, a, o)
	copyChain(t, a, b, "same")
	add(t, a, "it", "a", 1)
	push(t, a, o)
	add(t, b, "it", "b", 1)

	before := chainFile(t, b, "it")
	storeBefore := seqsOf(t, o, "it")
	cs := &countingStore{Store: &ObjectStore{Objects: o, Name: "test"}}
	var out bytes.Buffer
	res, err := (&Replicator{Ledger: b, Store: cs, Refs: kernel.BlobRefs, Out: &out}).Sync(ctx)
	if err != nil {
		t.Fatalf("sync: %v\n%s", err, out.String())
	}
	if cs.offers != 0 {
		t.Errorf("an in-sync and a diverged item cost %d offers", cs.offers)
	}
	if len(res.Unsynced) != 1 || res.Unsynced[0].Item != "it" || res.Unsynced[0].State != "diverged at 2" {
		t.Fatalf("unsynced %+v", res.Unsynced)
	}
	if !res.Failed() {
		t.Error("a diverged item did not fail the pass")
	}
	if !bytes.Equal(before, chainFile(t, b, "it")) {
		t.Error("B's chain changed")
	}
	if got := seqsOf(t, o, "it"); !slices.Equal(got, storeBefore) {
		t.Errorf("the store's chain changed: %v", got)
	}
	if strings.Contains(out.String(), "same") {
		t.Errorf("the in-sync item was replicated:\n%s", out.String())
	}
}

func TestSyncOneDivergedItemStillSyncsTheRest(t *testing.T) {
	forEach(t, func(t *testing.T, open func() Store) {
		a, b := newStore(t), newStore(t)
		add(t, a, "it", "a", 2)
		add(t, a, "theirs", "t", 2)
		pushOn(t, a, open())
		add(t, b, "it", "b", 2)
		add(t, b, "mine", "m", 3)
		before := chainFile(t, b, "it")
		storeBefore := held(t, open(), "it")

		res := syncOnce(t, b, open())
		if len(res.Unsynced) != 1 || res.Unsynced[0].Item != "it" || !strings.HasPrefix(res.Unsynced[0].State, divergedAt) {
			t.Fatalf("unsynced %+v", res.Unsynced)
		}
		if !slices.Contains(res.Push.Written, "mine") || !slices.Contains(res.Pull.Written, "theirs") {
			t.Fatalf("push wrote %v, pull wrote %v", res.Push.Written, res.Pull.Written)
		}
		if got, want := held(t, open(), "mine"), hashesOf(chain(t, b, "mine")); !slices.Equal(got, want) {
			t.Errorf("the store holds mine as %v, want B's %v", got, want)
		}
		if got, want := hashesOf(chain(t, b, "theirs")), hashesOf(chain(t, a, "theirs")); !slices.Equal(got, want) {
			t.Errorf("B holds theirs as %v, want A's %v", got, want)
		}
		if !bytes.Equal(before, chainFile(t, b, "it")) {
			t.Error("B's diverged chain changed")
		}
		if got := held(t, open(), "it"); !slices.Equal(got, storeBefore) {
			t.Errorf("the store's diverged chain changed: %v", got)
		}
	})
}

func readsOf(w *world, mark int, item string) int {
	n := 0
	for _, c := range w.srv.Calls()[mark:] {
		if c.Item == item {
			n++
		}
	}
	return n
}

func divergeOnDev(t *testing.T, w *world, items ...string) (a, b *ledger.Store) {
	t.Helper()
	a, b = newStore(t), newStore(t)
	for _, it := range items {
		add(t, a, it, "s", 2)
		copyChain(t, a, b, it)
		add(t, a, it, "a", 1)
		add(t, b, it, "b", 1)
	}
	pushOn(t, a, w.dev())
	return a, b
}

func forksOf(res SyncResult) map[string]Fork {
	out := map[string]Fork{}
	for _, u := range res.Unsynced {
		out[u.Item] = Fork{Local: u.LocalHead, Store: u.StoreHead, State: u.State, Seq: u.Fork, Pulled: slices.Contains(res.Pull.DivergedItems(), u.Item)}
	}
	return out
}

func syncWith(t *testing.T, s *ledger.Store, st Store, forks map[string]Fork) SyncResult {
	t.Helper()
	var out bytes.Buffer
	rp := replOn(s, st, &out)
	rp.Forks = forks
	res, err := rp.Sync(ctx)
	if err != nil {
		t.Fatalf("sync: %v\n%s", err, out.String())
	}
	return res
}

func TestSyncSkipsAnUnchangedFork(t *testing.T) {
	w := newWorld(t)
	_, b := divergeOnDev(t, w, "it")

	mark := len(w.srv.Calls())
	first := syncWith(t, b, w.dev(), nil)
	if readsOf(w, mark, "it") == 0 {
		t.Fatal("the first pass did not read it")
	}
	if len(first.Unsynced) != 1 || first.Unsynced[0].Item != "it" || first.Unsynced[0].State != "diverged at 2" {
		t.Fatalf("first pass unsynced %+v", first.Unsynced)
	}
	if got := first.Pull.DivergedItems(); !slices.Equal(got, []string{"it"}) {
		t.Fatalf("first pass pulled %v as diverged", got)
	}
	hs := w.serverHashes("it")
	if h := first.Unsynced[0].StoreHead; h == "" || h != hs[len(hs)-1] {
		t.Fatalf("the listing's store head is %q, the server's %q", h, hs[len(hs)-1])
	}
	forks := forksOf(first)
	before := chainFile(t, b, "it")

	mark = len(w.srv.Calls())
	res := syncWith(t, b, w.dev(), forks)
	if n := readsOf(w, mark, "it"); n != 0 {
		t.Errorf("the second pass made %d call(s) on the unchanged fork: %+v", n, w.srv.Calls()[mark:])
	}
	if len(res.Unsynced) != 1 || res.Unsynced[0].Item != "it" || res.Unsynced[0].State != "diverged at 2" || !res.Unsynced[0].Known {
		t.Fatalf("second pass unsynced %+v", res.Unsynced)
	}
	if got := res.Pull.DivergedItems(); !slices.Equal(got, first.Pull.DivergedItems()) {
		t.Errorf("second pass diverged %v, first %v", got, first.Pull.DivergedItems())
	}
	if res.Pull.Items != first.Pull.Items {
		t.Errorf("second pass pulled %d item(s), first %d", res.Pull.Items, first.Pull.Items)
	}
	if !res.Failed() {
		t.Error("the skipped fork did not fail the pass")
	}
	if !bytes.Equal(before, chainFile(t, b, "it")) {
		t.Error("b's chain changed")
	}
	if got := w.serverHashes("it"); !slices.Equal(got, hs) {
		t.Errorf("the server's chain changed: %v", got)
	}

	t.Run("a held fork keeps its place in the pull result", func(t *testing.T) {
		w := newWorld(t)
		_, b := divergeOnDev(t, w, "ia", "ib")
		first := syncWith(t, b, w.dev(), nil)
		forks := forksOf(first)
		add(t, b, "ib", "b", 1)

		mark := len(w.srv.Calls())
		res := syncWith(t, b, w.dev(), forks)
		if n := readsOf(w, mark, "ia"); n != 0 {
			t.Errorf("ia was read %d time(s)", n)
		}
		if readsOf(w, mark, "ib") == 0 {
			t.Error("ib, whose local head moved, was not read")
		}
		var items []string
		for _, u := range res.Unsynced {
			items = append(items, u.Item)
			if u.Known != (u.Item == "ia") {
				t.Errorf("%s known %v", u.Item, u.Known)
			}
		}
		want := []string{"ia", "ib"}
		if !slices.Equal(items, want) || !slices.Equal(res.Pull.DivergedItems(), want) || !slices.Equal(first.Pull.DivergedItems(), want) {
			t.Errorf("unsynced %v, diverged %v (first pass %v), want %v", items, res.Pull.DivergedItems(), first.Pull.DivergedItems(), want)
		}
	})

	t.Run("a store listing without heads is read every pass", func(t *testing.T) {
		st := &ObjectStore{Objects: newMem(), Name: "test"}
		a, b := newStore(t), newStore(t)
		add(t, a, "it", "s", 2)
		copyChain(t, a, b, "it")
		add(t, a, "it", "a", 1)
		pushOn(t, a, st)
		add(t, b, "it", "b", 1)
		first := syncWith(t, b, st, nil)
		forks := forksOf(first)
		res := syncWith(t, b, st, forks)
		if len(res.Unsynced) != 1 || res.Unsynced[0].Known || res.Unsynced[0].StoreHead != "" {
			t.Fatalf("unsynced %+v", res.Unsynced)
		}
	})
}

func TestSyncPullsAForkWhoseHeadMoved(t *testing.T) {
	for _, tc := range []struct {
		name string
		move func(t *testing.T, w *world, a, b *ledger.Store)
	}{
		{"local head", func(t *testing.T, _ *world, _, b *ledger.Store) { add(t, b, "it", "b", 1) }},
		{"store head", func(t *testing.T, w *world, a, _ *ledger.Store) {
			add(t, a, "it", "a", 1)
			pushOn(t, a, w.dev())
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			a, b := divergeOnDev(t, w, "it")
			forks := forksOf(syncWith(t, b, w.dev(), nil))

			mark := len(w.srv.Calls())
			control := syncWith(t, b, w.dev(), forks)
			if len(control.Unsynced) != 1 || !control.Unsynced[0].Known || readsOf(w, mark, "it") != 0 {
				t.Fatalf("the remembered fork did not match before its head moved: %+v", control.Unsynced)
			}

			tc.move(t, w, a, b)
			hs := w.serverHashes("it")
			if tc.name == "store head" && hs[len(hs)-1] == forks["it"].Store {
				t.Fatal("the server's head did not move")
			}

			mark = len(w.srv.Calls())
			res := syncWith(t, b, w.dev(), forks)
			if readsOf(w, mark, "it") == 0 {
				t.Error("the fork whose head moved was not read again")
			}
			if len(res.Unsynced) != 1 || res.Unsynced[0].Known || !res.Unsynced[0].Forked() {
				t.Fatalf("unsynced %+v", res.Unsynced)
			}
			if tc.name == "store head" && res.Unsynced[0].StoreHead != hs[len(hs)-1] {
				t.Errorf("store head %q, the server's %q", res.Unsynced[0].StoreHead, hs[len(hs)-1])
			}
		})
	}
}
