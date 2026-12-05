package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
)

type recordedEvent struct {
	Kind    string          `json:"kind"`
	Actor   string          `json:"actor"`
	Payload json.RawMessage `json:"payload"`
}

func folded(t *testing.T, id string) item.Item {
	t.Helper()
	evs, err := runtimeLedger(t).Read(id)
	if err != nil {
		t.Fatal(err)
	}
	it, err := item.Fold(evs)
	if err != nil {
		t.Fatal(err)
	}
	return it
}

func TestLedgerDevRebasesRequestEventsPastTheStoresTransitions(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(wd, "..", "ledgerrepl", "testdata", "forked-request-events.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture []recordedEvent
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}

	srv := fakeserver.Start(t, testToken)
	a := newMachine(t)
	must(t, "project", "create", "shared", "--bind", "--server", srv.URL)
	id := createID(t, "story", "create", "--title", "base", "--criteria", "c")
	must(t, "ledger", "push")

	b := newMachine(t)
	must(t, "project", "bind", "shared", "--server", srv.URL)
	must(t, "ledger", "pull")

	a.use(t)
	from := folded(t, id).Status
	la := runtimeLedger(t)
	for _, step := range []struct {
		kind    string
		payload any
	}{
		{item.KindTransitioned, item.Move{From: from, To: "plan"}},
		{"gate.run", map[string]string{"gate": "g", "verdict": "accept"}},
		{item.KindTransitioned, item.Move{From: "plan", To: "in_progress"}},
		{"gate.run", map[string]string{"gate": "h", "verdict": "accept"}},
	} {
		if _, err := la.Append(id, step.kind, "worker", step.payload); err != nil {
			t.Fatal(err)
		}
	}
	must(t, "ledger", "rebuild")
	must(t, "ledger", "push")
	storeStatus := folded(t, id).Status

	b.use(t)
	lb := runtimeLedger(t)
	for _, e := range fixture {
		if _, err := lb.Append(id, e.Kind, e.Actor, e.Payload); err != nil {
			t.Fatal(err)
		}
	}
	must(t, "ledger", "rebuild")
	out := must(t, "ledger", "pull")
	if !strings.Contains(out, "rebased: "+id+":") {
		t.Fatalf("pull did not re-base the request events:\n%s", out)
	}
	if got := folded(t, id).Status; got != storeStatus || got != "in_progress" {
		t.Errorf("B reads %q, want the store's %q", got, storeStatus)
	}
	var rows []item.Request
	if err := json.Unmarshal([]byte(must(t, "request", "list", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	answers := map[string]string{}
	for _, r := range rows {
		answers[r.ID] = r.Status + " " + r.AnswerOption
	}
	for _, req := range []string{"req_c431173b", "req_ff209b78"} {
		if answers[req] != "answered a" {
			t.Errorf("request list shows %s as %q, want answered a: %v", req, answers[req], answers)
		}
	}
	must(t, "ledger", "push")
	if out := must(t, "ledger", "status"); strings.Contains(out, "diverged") || strings.Contains(out, "ahead") {
		t.Errorf("status after push = %q", out)
	}
	if ev := srv.Events("shared", id); len(ev) != 1+4+len(fixture) {
		t.Errorf("server chain has %d events, want %d", len(ev), 1+4+len(fixture))
	}
}
