package remotenode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

// forgeLedger lets a node run write into its own ledger while it performs,
// as an agent on the node could.
type forgeLedger struct {
	inner agent.Dispatcher
	dir   string
	forge func(st *ledger.Store)
	done  *bool
}

func (f forgeLedger) Dispatch(ctx context.Context, role agent.Role, req agent.Request) (agent.Result, error) {
	if role == agent.Perform && f.forge != nil && !*f.done {
		*f.done = true
		if st, err := ledger.Open(filepath.Join(f.dir, "runtime")); err == nil {
			f.forge(st)
		}
	}
	return f.inner.Dispatch(ctx, role, req)
}

func TestJoinPushesNothingWhenTheRunAddsOwnerEvents(t *testing.T) {
	cases := []struct {
		name, reason string
		forge        func(t *testing.T, st *ledger.Store, dir, x, y string)
	}{
		{name: "a handover on the fired story", reason: "made a handover",
			forge: func(t *testing.T, st *ledger.Store, _, x, _ string) {
				appendNode(t, st, x, item.KindOwnerChanged, item.OwnerChange{From: adaID, To: bobID, By: adaID})
			}},
		{name: "a new owned item", reason: "created an item owned by",
			forge: func(t *testing.T, st *ledger.Store, _, _, _ string) {
				appendNode(t, st, "sto_0000beef", item.KindCreated, item.Fields{Kind: ptr("story"), Title: ptr("x"), Owner: ptr(bobID)})
			}},
		{name: "a seat on an owned story the fire did not name", reason: "breaks the owner rule",
			forge: func(t *testing.T, st *ledger.Store, _, _, y string) {
				appendNode(t, st, y, item.KindSeatBound, item.Seat{Session: "n1", Location: kernel.LocationRemote + "n1"})
			}},
		{name: "a rewrite of what the node pulled", reason: "no longer holds what it pulled",
			forge: func(t *testing.T, _ *ledger.Store, dir, x, _ string) {
				file := filepath.Join(dir, "runtime", "ledger", x+".jsonl")
				b, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				first, rest, _ := strings.Cut(string(b), "\n")
				var e ledger.Event
				if err := json.Unmarshal([]byte(first), &e); err != nil {
					t.Fatal(err)
				}
				e.Hash = strings.Repeat("0", len(e.Hash))
				forged, err := ledger.Encode(e)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(string(forged)+"\n"+rest), 0o644); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "no forgery: the fired story's own seat"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := newLocalRepo(t)
			x, err := l.k.Create(item.Fields{Kind: ptr("story"), Title: ptr("fired"), Owner: ptr(adaID)}, "ada")
			if err != nil {
				t.Fatal(err)
			}
			y, err := l.k.Create(item.Fields{Kind: ptr("story"), Title: ptr("not fired"), Owner: ptr(adaID)}, "ada")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := l.k.Transition(context.Background(), x.ID, "b", "ada"); err != nil {
				t.Fatal(err)
			}
			if _, err := l.repl().Push(context.Background()); err != nil {
				t.Fatal(err)
			}
			l.srv.AddNode(&fakeserver.Node{ID: "nod_9", Token: "node-tok", Bundle: nodeBundle(t), Version: "v3",
				Secrets: map[string]string{"NOTE": nodeSecret}, Run: &satellepb.RunDescriptor{Mode: ModeItem, Project: l.project, ItemId: x.ID}})
			dir := t.TempDir()
			done := false
			f := forgeLedger{inner: &answers{text: map[string]string{"doer": "did it", "r1": `{"verdict":"accept","notes":"fine"}`}}, dir: dir, done: &done}
			if tc.forge != nil {
				f.forge = func(st *ledger.Store) {
					if strings.Contains(tc.name, "seat on an owned story") {
						held, err := l.k.Ledger.Read(y.ID)
						if err != nil {
							t.Fatal(err)
						}
						if events, _ := st.Read(y.ID); len(events) == 0 {
							if _, err := st.Import(held); err != nil {
								t.Fatal(err)
							}
						}
					}
					tc.forge(t, st, dir, x.ID, y.ID)
				}
			}
			var log bytes.Buffer
			_, err = Join(context.Background(), JoinOptions{Server: l.srv.URL, NodeID: "nod_9", Token: "node-tok", Dir: dir,
				Log: &log, Version: "0.0.900", Dispatcher: f})
			pushed := false
			for _, m := range methods(l.srv, "node-tok") {
				pushed = pushed || m == "Append" || m == "PutItems"
			}
			if tc.forge == nil {
				if err != nil || !pushed {
					t.Fatalf("an honest run: Join = %v, pushed %v\n%s", err, pushed, log.String())
				}
				return
			}
			if !done {
				t.Fatalf("the run never performed, so nothing was forged\n%s", log.String())
			}
			if err == nil {
				t.Fatalf("Join accepted a run that %s\n%s", tc.name, log.String())
			}
			st := l.srv.NodeStatuses("nod_9")
			if last := st[len(st)-1]; last.GetVerdict() != kernel.VerdictReject || !strings.Contains(last.GetNotes(), tc.reason) {
				t.Fatalf("conclusion = %+v, want a reject naming %q", last, tc.reason)
			}
			if pushed {
				t.Fatalf("the node pushed its ledger after a run that %s", tc.name)
			}
		})
	}
}

func TestNodeOwnerCheckRefusesASeatOutsideTheFire(t *testing.T) {
	_, k, _ := localFixture(t, "1.0.0")
	x, _ := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("fired"), Owner: ptr(adaID)}, "ada")
	y, _ := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("not fired"), Owner: ptr(adaID)}, "ada")
	open, _ := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("unowned")}, "ada")
	dir := t.TempDir()
	st, err := ledger.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{x.ID, y.ID, open.ID} {
		held, _ := k.Ledger.Read(id)
		if _, err := st.Import(held); err != nil {
			t.Fatal(err)
		}
	}
	pulled, err := pulledHashes(st)
	if err != nil {
		t.Fatal(err)
	}
	judged := map[string]bool{x.ID: true}
	seat := item.Seat{Session: "n1", Location: kernel.LocationRemote + "n1"}
	for _, id := range []string{x.ID, open.ID} {
		appendNode(t, st, id, item.KindSeatBound, seat)
	}
	if err := nodeOwnerCheck(st, pulled, judged); err != nil {
		t.Fatalf("seats on the fired story and an unowned one refused: %v", err)
	}
	appendNode(t, st, y.ID, item.KindSeatBound, seat)
	var refused *SeatInRecord
	if err := nodeOwnerCheck(st, pulled, judged); !errors.As(err, &refused) || refused.Item != y.ID ||
		!strings.Contains(err.Error(), "which the fire did not name") {
		t.Fatalf("nodeOwnerCheck = %v", err)
	}
}
