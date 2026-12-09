package item_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
)

func TestFoldRegisterMatchesKernelRequests(t *testing.T) {
	t.Setenv("SATELLE_HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), ".satelle")
	if err := kernel.Init(root); err != nil {
		t.Fatal(err)
	}
	classes := map[string]string{
		"loose.toml": "title = \"Loose\"\n",
		"risky.toml": "title = \"Risky\"\n[accept]\nlow = [\"person\", \"relayed\", \"independent\"]\nmedium = [\"person\", \"relayed\"]\nhigh = [\"person\"]\n",
	}
	if err := os.MkdirAll(filepath.Join(root, kernel.RequestsDir), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range classes {
		if err := os.WriteFile(filepath.Join(root, kernel.RequestsDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	k, err := kernel.Open(kernel.Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	k.Identity = "ada@example.com"
	kind, title := "story", "needs a person"
	it, err := k.Create(item.Fields{Kind: &kind, Title: &title}, "me")
	if err != nil {
		t.Fatal(err)
	}
	other, err := k.Create(item.Fields{Kind: &kind, Title: &title}, "me")
	if err != nil {
		t.Fatal(err)
	}
	body := `{"question":"q","options":["a","b"]}`
	to := []string{"ada@example.com"}
	open, err := k.OpenRequest(it.ID, "loose", body, to, "", "", "me")
	must(t, err)
	_, err = k.NoteRequest(open.ID, "a note", "", "me")
	must(t, err)
	rated, err := k.OpenRequest(it.ID, "risky", body, to, "", "", "me")
	must(t, err)
	_, err = k.RateRisk(rated.ID, item.RiskLow, "small", "", "me")
	must(t, err)
	amended, err := k.OpenRequest(it.ID, "loose", body, to, "", "", "me")
	must(t, err)
	_, err = k.AmendRequest(amended.ID, `{"question":"q2","options":["a","b"]}`, "", "me")
	must(t, err)
	answered, err := k.AnswerRequest(amended.ID, "b", "", "", "", nil, false, "me", nil)
	must(t, err)
	actioned, err := k.OpenRequest(other.ID, "loose", body, to, "", "", "me")
	must(t, err)
	a, err := k.AnswerRequest(actioned.ID, "a", "", "", "", nil, false, "me", nil)
	must(t, err)
	_, err = k.ActionRequest(actioned.ID, a.AnsweredEvent, "s-1", "me")
	must(t, err)
	gone, err := k.OpenRequest(other.ID, "loose", body, to, "", "", "me")
	must(t, err)
	_, err = k.WithdrawRequest(gone.ID, "", "me")
	must(t, err)

	want, err := k.Requests()
	must(t, err)
	var chain []item.Request
	for _, id := range []string{it.ID, other.ID} {
		events, err := k.Cache.Events(id, "")
		must(t, err)
		chain = append(chain, item.FoldRegister(events)...)
	}
	all, err := k.Cache.ChainEvents(item.RequestKinds...)
	must(t, err)
	got := item.FoldRegister(all)
	if len(want) != 5 || len(got) != len(want) || len(chain) != len(want) {
		t.Fatalf("requests: kernel %d, FoldRegister %d, per-item chains %d; want 5 each", len(want), len(got), len(chain))
	}
	statuses := map[string]string{}
	for i := range want {
		w := want[i]
		w.ItemTitle, w.Seat, w.ClassTitle, w.Act = "", nil, "", nil
		if !reflect.DeepEqual(w, got[i]) {
			t.Errorf("request %d:\nkernel       %+v\nFoldRegister %+v", i, w, got[i])
		}
		statuses[w.ID] = w.Status
	}
	byID := map[string]item.Request{}
	for _, r := range chain {
		byID[r.ID] = r
	}
	for _, w := range got {
		if !reflect.DeepEqual(byID[w.ID], w) {
			t.Errorf("folding %s's own chain differs:\n%+v\n%+v", w.Item, byID[w.ID], w)
		}
	}
	for id, st := range map[string]string{open.ID: item.RequestStatusOpen, gone.ID: item.RequestStatusWithdrawn, answered.ID: item.RequestStatusAnswered, actioned.ID: item.RequestStatusActioned} {
		if statuses[id] != st {
			t.Errorf("request %s status %q, want %q", id, statuses[id], st)
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
