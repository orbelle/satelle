package remotenode

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/ledger"
)

const adaID, bobID = "ada@example.com", "bob@example.com"

func nodeRecord(t *testing.T, k *kernel.Kernel, id string, add func(st *ledger.Store)) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "blobs"), 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := ledger.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if id != "" {
		events, err := k.Ledger.Read(id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.Import(events); err != nil {
			t.Fatal(err)
		}
	}
	add(st)
	return dir
}

func appendNode(t *testing.T, st *ledger.Store, id, kind string, payload any) {
	t.Helper()
	if _, err := st.Append(id, kind, "node:n1", payload); err != nil {
		t.Fatal(err)
	}
}

func seatOnNode(t *testing.T, id string) func(st *ledger.Store) {
	return func(st *ledger.Store) {
		appendNode(t, st, id, item.KindSeatBound, item.Seat{Session: "n1", Location: kernel.LocationRemote + "n1"})
	}
}

func TestImportBackRefusesSeatOnAnotherPersonsStory(t *testing.T) {
	cases := []struct {
		name, kind, id, bindingID string
		record                    func(t *testing.T, id string) func(*ledger.Store)
		sent                      bool
		refused                   bool
	}{
		{name: "seat, signed in as another person", kind: kernel.WorkspaceTeam, id: bobID, record: seatOnNode, sent: true, refused: true},
		{name: "seat, signed out, binding records another person", kind: kernel.WorkspaceTeam, bindingID: bobID, record: seatOnNode, sent: true, refused: true},
		{name: "seat by the owner", kind: kernel.WorkspaceTeam, id: adaID, record: seatOnNode, sent: true},
		{name: "seat, signed out, binding records the owner", kind: kernel.WorkspaceTeam, bindingID: adaID, record: seatOnNode, sent: true},
		{name: "seat in a personal workspace", kind: "personal", id: bobID, record: seatOnNode, sent: true},
		{name: "seat with no kind recorded", id: bobID, record: seatOnNode, sent: true},
		{name: "seat with neither login nor binding identity", kind: kernel.WorkspaceTeam, record: seatOnNode, sent: true},
		{name: "a handover made on the node", kind: kernel.WorkspaceTeam, id: adaID, sent: true, refused: true,
			record: func(t *testing.T, id string) func(*ledger.Store) {
				return func(st *ledger.Store) {
					appendNode(t, st, id, item.KindOwnerChanged, item.OwnerChange{From: adaID, To: bobID, By: adaID})
				}
			}},
		{name: "an owned item created on the node", kind: "personal", id: adaID, refused: true,
			record: func(t *testing.T, _ string) func(*ledger.Store) {
				return func(st *ledger.Store) {
					appendNode(t, st, "sto_0000beef", item.KindCreated, item.Fields{Kind: ptr("story"), Title: ptr("x"), Owner: ptr(adaID)})
				}
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, k, _ := localFixture(t, "1.0.0")
			story, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("owned"), Owner: ptr(adaID)}, "ada")
			if err != nil {
				t.Fatal(err)
			}
			k.WorkspaceKind, k.Identity, k.BindingIdentity = tc.kind, tc.id, tc.bindingID
			src := story.ID
			if !tc.sent {
				src = ""
			}
			dir := nodeRecord(t, k, src, tc.record(t, story.ID))
			before, _ := k.Ledger.Read(story.ID)
			_, err = importBack(k, dir, []string{story.ID}, "n1", nil)
			if !tc.refused {
				if err != nil {
					t.Fatalf("import refused: %v", err)
				}
				return
			}
			var refused *SeatInRecord
			if !errors.As(err, &refused) {
				t.Fatalf("importBack = %v, want *SeatInRecord", err)
			}
			after, _ := k.Ledger.Read(story.ID)
			if len(after) != len(before) {
				t.Fatalf("a refused import took in %d events", len(after)-len(before))
			}
			if ids, _ := k.Ledger.Items(); len(ids) != 2 {
				t.Fatalf("a refused import created items: %v", ids)
			}
			out, ok := rejectImport(err, nil)
			if !ok || out.Verdict != kernel.VerdictReject || !strings.Contains(out.Notes, "nothing of the run was imported") {
				t.Fatalf("rejectImport = %+v %v", out, ok)
			}
		})
	}
}

func TestBringBackRejectsRefusedSeat(t *testing.T) {
	out, ok := rejectImport(&SeatInRecord{Item: "sto_1", Reason: "story sto_1 is owned by " + adaID}, nil)
	if !ok || out.Verdict != kernel.VerdictReject || !strings.Contains(out.Notes, "owned by "+adaID) ||
		!strings.Contains(out.Notes, "nothing of the run was imported") {
		t.Fatalf("rejectImport = %+v %v", out, ok)
	}
	if _, ok := rejectImport(errors.New("other"), nil); ok {
		t.Fatal("an unrelated error became a reject")
	}
}

func TestImportBackChecksSecretsBeforeTheOwner(t *testing.T) {
	const secret = "s3cr3t-token-value"
	_, k, _ := localFixture(t, "1.0.0")
	k.WorkspaceKind, k.Identity = kernel.WorkspaceTeam, adaID
	dir := nodeRecord(t, k, "", func(st *ledger.Store) {
		appendNode(t, st, "sto_0000beef", item.KindCreated, item.Fields{Kind: ptr("story"), Title: ptr("x"), Owner: ptr(secret)})
	})
	_, err := importBack(k, dir, nil, "n1", map[string]string{"TOKEN": secret})
	var leak *SecretInRecord
	if !errors.As(err, &leak) {
		t.Fatalf("importBack = %v, want *SecretInRecord", err)
	}
	out, ok := rejectImport(err, []string{secret})
	if !ok || strings.Contains(out.Notes, secret) {
		t.Fatalf("rejectImport = %+v %v", out, ok)
	}
}

func TestRejectImportRedactsTheNodesReason(t *testing.T) {
	const secret = "s3cr3t-token-value"
	out, ok := rejectImport(&SeatInRecord{Item: "sto_1", Reason: "a node run created an item owned by " + secret}, []string{secret})
	if !ok || out.Verdict != kernel.VerdictReject || strings.Contains(out.Notes, secret) ||
		!strings.Contains(out.Notes, "nothing of the run was imported") {
		t.Fatalf("rejectImport = %+v %v", out, ok)
	}
}
