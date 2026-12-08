package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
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

func ledgerFixture(t *testing.T, name string, v any) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(wd, "..", "ledgerrepl", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatal(err)
	}
}

func appendRecorded(t *testing.T, id string, events []recordedEvent) {
	t.Helper()
	l := runtimeLedger(t)
	for _, e := range events {
		if _, err := l.Append(id, e.Kind, e.Actor, e.Payload); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLedgerDevRebasesRequestEventsPastTheStoresTransitions(t *testing.T) {
	var fixture []recordedEvent
	ledgerFixture(t, "forked-request-events.json", &fixture)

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
	appendRecorded(t, id, fixture)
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

type recordedFork struct {
	Name    string          `json:"name"`
	Request string          `json:"request"`
	Prefix  []recordedEvent `json:"prefix"`
	Store   []recordedEvent `json:"store"`
	Local   []recordedEvent `json:"local"`
}

func TestLedgerPullRebasesALocalRunPastAStoreAnswer(t *testing.T) {
	var forks []recordedFork
	ledgerFixture(t, "forked-request-answer.json", &forks)
	i := slices.IndexFunc(forks, func(f recordedFork) bool {
		return f.Name == "fork-at-85"
	})
	if i < 0 {
		t.Fatal("no fork-at-85 in the fixture")
	}
	f := forks[i]

	srv := fakeserver.Start(t, testToken)
	a := newMachine(t)
	must(t, "project", "create", "shared", "--bind", "--server", srv.URL)
	id := createID(t, "story", "create", "--title", "base", "--criteria", "c")
	from := folded(t, id).Status
	if _, err := runtimeLedger(t).Append(id, item.KindTransitioned, "worker", item.Move{From: from, To: "plan"}); err != nil {
		t.Fatal(err)
	}
	appendRecorded(t, id, f.Prefix)
	must(t, "ledger", "rebuild")
	must(t, "ledger", "push")
	prefix := len(srv.Events("shared", id))

	b := newMachine(t)
	must(t, "project", "bind", "shared", "--server", srv.URL)
	must(t, "ledger", "pull")

	a.use(t)
	appendRecorded(t, id, f.Store)
	must(t, "ledger", "rebuild")
	must(t, "ledger", "push")

	b.use(t)
	appendRecorded(t, id, f.Local)
	var opened []string
	for _, e := range f.Local {
		if e.Kind == item.KindRequestOpened {
			var p item.RequestOpened
			if err := json.Unmarshal(e.Payload, &p); err != nil {
				t.Fatal(err)
			}
			opened = append(opened, p.Request)
		}
	}
	if len(opened) != 2 {
		t.Fatalf("the fixture opens %v, want two action requests", opened)
	}
	must(t, "ledger", "rebuild")
	out := must(t, "ledger", "pull")
	if !strings.Contains(out, "rebased: "+id+":") {
		t.Fatalf("pull did not re-base the local run:\n%s", out)
	}
	var rows []item.Request
	if err := json.Unmarshal([]byte(must(t, "request", "list", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	status := map[string]string{}
	for _, r := range rows {
		status[r.ID] = strings.TrimSpace(r.Status + " " + r.AnswerOption)
	}
	if status[f.Request] != "answered "+item.Acknowledge {
		t.Errorf("request list shows %s as %q, want answered ack: %v", f.Request, status[f.Request], status)
	}
	for _, req := range opened {
		if status[req] != item.RequestStatusOpen {
			t.Errorf("request list shows %s as %q, want open: %v", req, status[req], status)
		}
	}
	must(t, "ledger", "push")
	if out := must(t, "ledger", "status"); strings.Contains(out, "diverged") || strings.Contains(out, "ahead") {
		t.Errorf("status after push = %q", out)
	}
	if ev, want := srv.Events("shared", id), prefix+len(f.Store)+len(f.Local); len(ev) != want {
		t.Errorf("server chain has %d events, want %d", len(ev), want)
	}
}
