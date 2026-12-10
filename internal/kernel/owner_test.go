//go:build unix

package kernel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/item"
)

const ada, bob = "ada@example.com", "bob@example.com"

func ownedThing(t *testing.T, k *Kernel, owner string) item.Item {
	t.Helper()
	f := item.Fields{Kind: ptr("thing"), Title: ptr("t"), Body: ptr("b")}
	if owner != "" {
		f.Owner = ptr(owner)
	}
	it, err := k.Create(f, "me")
	if err != nil {
		t.Fatal(err)
	}
	return it
}

func seatsBound(t *testing.T, k *Kernel, id string) int {
	t.Helper()
	events, err := k.Cache.Events(id, item.KindSeatBound)
	if err != nil {
		t.Fatal(err)
	}
	return len(events)
}

func TestBindSeatOwnerRule(t *testing.T) {
	cases := []struct {
		name                       string
		kind, owner, id, bindingID string
		refused, fromBinding       bool
	}{
		{name: "team, another person's story", kind: WorkspaceTeam, owner: ada, id: bob, refused: true},
		{name: "team, signed out, binding records another person", kind: WorkspaceTeam, owner: ada, bindingID: bob, refused: true, fromBinding: true},
		{name: "team, unowned story", kind: WorkspaceTeam, id: bob},
		{name: "team, own story", kind: WorkspaceTeam, owner: ada, id: ada},
		{name: "team, own story in another case", kind: WorkspaceTeam, owner: "ADA@example.com", id: ada},
		{name: "team, signed out, binding records the owner", kind: WorkspaceTeam, owner: ada, bindingID: ada},
		{name: "team, signed out, no binding identity", kind: WorkspaceTeam, owner: ada},
		{name: "unbound or kind not recorded", kind: "", owner: ada, id: bob},
		{name: "personal workspace", kind: "personal", owner: ada, id: bob},
		{name: "signed-in identity wins over the binding's", kind: WorkspaceTeam, owner: ada, id: ada, bindingID: bob},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k, _, _ := multiState(t)
			it := ownedThing(t, k, tc.owner)
			k.WorkspaceKind, k.Identity, k.BindingIdentity = tc.kind, tc.id, tc.bindingID
			before := chainLen(t, k, it.ID)
			_, err := k.Seat(it.ID, "s1", "local:/w", "", "me")
			if !tc.refused {
				if err != nil {
					t.Fatalf("seat refused: %v", err)
				}
				if seatsBound(t, k, it.ID) != 1 {
					t.Fatal("no seat bound")
				}
				return
			}
			var refused *OwnerRefused
			if !errors.As(err, &refused) {
				t.Fatalf("seat = %v, want *OwnerRefused", err)
			}
			if refused.Owner != ada || refused.FromBinding != tc.fromBinding || !strings.Contains(err.Error(), "owned by "+ada) {
				t.Fatalf("refusal %+v: %v", refused, err)
			}
			if tc.fromBinding && !strings.Contains(err.Error(), "no satelle login") {
				t.Fatalf("a signed-out refusal does not say so: %v", err)
			}
			if got := chainLen(t, k, it.ID); got != before || seatsBound(t, k, it.ID) != 0 {
				t.Fatalf("a refused seat recorded something: chain %d -> %d", before, got)
			}
		})
	}
}

func TestPerformLocalRefusedByBindSeat(t *testing.T) {
	k, d, _ := multiState(t)
	it := ownedThing(t, k, ada)
	k.WorkspaceKind, k.Identity = WorkspaceTeam, bob
	_, events, err := k.load(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	var refused *OwnerRefused
	if _, err := k.performLocal(context.Background(), it, events, agent.Request{}, "me"); !errors.As(err, &refused) {
		t.Fatalf("performLocal = %v, want *OwnerRefused", err)
	}
	if len(d.calls) != 0 || seatsBound(t, k, it.ID) != 0 {
		t.Fatalf("a refused perform dispatched %v or bound a seat", d.calls)
	}
}

func performOwned(t *testing.T, kind, id, bindingID string) (*Kernel, *fakeDispatcher, string, error) {
	t.Helper()
	k, d, repo := multiState(t)
	ctx := context.Background()
	it := ownedThing(t, k, ada)
	os.WriteFile(filepath.Join(repo, "marker"), nil, 0o644)
	if res, err := k.Transition(ctx, it.ID, "work", "me"); err != nil || !res.Moved {
		t.Fatalf("open->work: %v %s", err, gates(res))
	}
	d.calls = nil
	k.WorkspaceKind, k.Identity, k.BindingIdentity = kind, id, bindingID
	_, err := k.Perform(ctx, it.ID, "me")
	return k, d, it.ID, err
}

func TestPerformRefusedForAnotherPersonsStoryInTeamWorkspace(t *testing.T) {
	for _, tc := range []struct{ name, id, bindingID string }{
		{"signed in as another person", bob, ""},
		{"signed out, binding records another person", "", bob},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k, d, id, err := performOwned(t, WorkspaceTeam, tc.id, tc.bindingID)
			if err == nil || !strings.Contains(err.Error(), "owned by "+ada) {
				t.Fatalf("perform = %v", err)
			}
			runs, _ := k.Cache.Events(id, KindPerformerRun)
			if len(d.calls) != 0 || len(runs) != 0 || seatsBound(t, k, id) != 0 {
				t.Fatalf("refused perform left calls %v, %d runs, %d seats", d.calls, len(runs), seatsBound(t, k, id))
			}
		})
	}
	for _, kind := range []string{"", "personal"} {
		t.Run("kind "+kind, func(t *testing.T) {
			k, _, id, err := performOwned(t, kind, bob, "")
			if err != nil {
				t.Fatalf("perform outside a team workspace refused: %v", err)
			}
			if runs, _ := k.Cache.Events(id, KindPerformerRun); len(runs) != 1 {
				t.Fatalf("performer.run: %d", len(runs))
			}
		})
	}
}

func TestDriveStopsOnAnotherPersonsStoryInTeamWorkspace(t *testing.T) {
	k, _, repo := multiState(t)
	ctx := context.Background()
	it := ownedThing(t, k, ada)
	os.WriteFile(filepath.Join(repo, "marker"), nil, 0o644)
	if res, err := k.Transition(ctx, it.ID, "work", "me"); err != nil || !res.Moved {
		t.Fatalf("open->work: %v %s", err, gates(res))
	}
	k.WorkspaceKind, k.Identity = WorkspaceTeam, bob
	dr, err := k.Drive(ctx, it.ID, "me")
	if err != nil || dr.Verdict != VerdictReject || !strings.Contains(dr.Notes, "owned by "+ada) {
		t.Fatalf("drive: %v %+v", err, dr)
	}
	if seatsBound(t, k, it.ID) != 0 {
		t.Fatal("drive bound a seat on another person's story")
	}
}

func TestCheckFireRefusesAnotherPersonsStory(t *testing.T) {
	k, _, _ := multiState(t)
	story := ownedThing(t, k, ada)
	task, err := k.Create(item.Fields{Kind: ptr("task"), Title: ptr("sweep"), Inputs: &item.Selection{Kind: "thing", Status: "open"}}, "me")
	if err != nil {
		t.Fatal(err)
	}
	k.WorkspaceKind, k.Identity = WorkspaceTeam, bob
	var refused *OwnerRefused
	if err := k.CheckFire(story.ID); !errors.As(err, &refused) {
		t.Fatalf("CheckFire(story) = %v", err)
	}
	if err := k.CheckFire(task.ID); !errors.As(err, &refused) || refused.Item != story.ID {
		t.Fatalf("CheckFire(task over the story) = %v", err)
	}
	k.Identity = ada
	if err := k.CheckFire(task.ID); err != nil {
		t.Fatalf("the owner's fire refused: %v", err)
	}
}

func TestSetOwner(t *testing.T) {
	k, _, _ := multiState(t)
	story, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("s"), Owner: ptr(ada)}, "me")
	if err != nil {
		t.Fatal(err)
	}
	k.Identity = ada
	got, err := k.SetOwner(story.ID, bob, "me", "")
	if err != nil || got.Owner != bob {
		t.Fatalf("handover: %+v %v", got, err)
	}
	events, _ := k.Ledger.Read(story.ID)
	var c item.OwnerChange
	if last := events[len(events)-1]; last.Kind != item.KindOwnerChanged || last.Decode(&c) != nil || c != (item.OwnerChange{From: ada, To: bob, By: ada}) {
		t.Fatalf("handover event %+v %+v", last, c)
	}

	unowned, _ := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("u")}, "me")
	k.Identity = "cy@example.com"
	if got, err := k.SetOwner(unowned.ID, bob, "me", ""); err != nil || got.Owner != bob {
		t.Fatalf("set on an unowned story: %+v %v", got, err)
	}
	events, _ = k.Ledger.Read(unowned.ID)
	c = item.OwnerChange{}
	if events[len(events)-1].Decode(&c) != nil || c != (item.OwnerChange{To: bob, By: "cy@example.com"}) {
		t.Fatalf("unowned handover event %+v", c)
	}

	for _, tc := range []struct{ name, id, session, to, want string }{
		{"agent session", bob, "s1", ada, "a person's verb"},
		{"not the owner", "cy@example.com", "", ada, "owned by " + bob},
		{"signed out", "", "", ada, "needs a satelle login"},
		{"empty target", bob, "", " ", "--owner needs"},
		{"already the owner", bob, "", "BOB@example.com", "already owned"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k.Identity, k.BindingIdentity = tc.id, bob
			before := chainLen(t, k, story.ID)
			if _, err := k.SetOwner(story.ID, tc.to, "me", tc.session); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("SetOwner = %v, want %q", err, tc.want)
			}
			if chainLen(t, k, story.ID) != before {
				t.Fatal("a refused handover recorded something")
			}
		})
	}
	k.Identity = bob
	thing := ownedThing(t, k, bob)
	if _, err := k.SetOwner(thing.ID, ada, "me", ""); err == nil || !strings.Contains(err.Error(), "only a story") {
		t.Fatalf("SetOwner on a thing = %v", err)
	}
}

func TestUpdateRefusesOwner(t *testing.T) {
	k, _, _ := multiState(t)
	it := ownedThing(t, k, ada)
	if _, err := k.Update(it.ID, item.Fields{Owner: ptr(bob)}, "me"); err == nil || !strings.Contains(err.Error(), "--owner") {
		t.Fatalf("Update with an owner = %v", err)
	}
	if got, _ := k.Get(it.ID); got.Owner != ada {
		t.Fatalf("owner changed to %q", got.Owner)
	}
}
