package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/item"
)

func actionedEvents(t *testing.T, id string) []item.RequestActioned {
	t.Helper()
	var out []item.RequestActioned
	for _, e := range chainKinds(t, id) {
		if e.Kind != item.KindRequestActioned {
			continue
		}
		var p item.RequestActioned
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func answeredDecision(t *testing.T, options ...string) (string, string, []string) {
	t.Helper()
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\naccept = [\"person\", \"relayed\", \"independent\"]\n"})
	req := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	var events []string
	for _, o := range options {
		must(t, "request", "answer", req, "--option", o)
		_, ev := answeredPayload(t, id)
		events = append(events, ev)
	}
	return id, req, events
}

func TestRequestActionedRecordsTheAnswer(t *testing.T) {
	id, req, answers := answeredDecision(t, "a")
	out := must(t, "request", "actioned", req, "--answer", answers[0], "--session", "s1")
	if want := "actioned " + req + ": a (answer " + answers[0] + ")\n"; out != want {
		t.Errorf("actioned printed %q, want %q", out, want)
	}
	got := actionedEvents(t, id)
	if len(got) != 1 || got[0].Request != req || got[0].Answer != answers[0] || got[0].Session != "s1" {
		t.Fatalf("request.actioned events %+v", got)
	}
	evs := chainKinds(t, id)
	if _, o := eventOrigin(t, evs[len(evs)-1]); o.Identity != "ada@example.com" {
		t.Errorf("actioned origin identity %q", o.Identity)
	}
	r := requestRow(t, req)
	if r.Status != item.RequestStatusActioned || r.ActionedAt == nil || r.ActionedBy == nil || *r.ActionedBy != "ada@example.com" ||
		r.ActionedEvent != evs[len(evs)-1].ID || r.ActionedAnswer != r.AnsweredEvent || r.ActionedAnswer != answers[0] ||
		r.ActionedOrigin == nil || r.ActionedOrigin.Session != "s1" || r.AnswerOption != "a" {
		t.Errorf("actioned row %+v", r)
	}
	js := must(t, "request", "list", "--json")
	for _, f := range []string{`"status": "actioned"`, `"actioned_at"`, `"actioned_by"`, `"actioned_origin"`, `"actioned_event"`, `"actioned_answer"`} {
		if !strings.Contains(js, f) {
			t.Errorf("request list --json lacks %s", f)
		}
	}
	if line := strings.TrimSpace(must(t, "request", "list")); !strings.HasPrefix(line, req+" actioned decision "+id+" ") || !strings.HasSuffix(line, " unverified") {
		t.Errorf("list line %q", line)
	}
	if rows := listRequests(t, "--open"); len(rows) != 0 {
		t.Errorf("--open lists an actioned request: %+v", rows)
	}
	if !strings.Contains(must(t, "request", "get", req), "status: actioned") {
		t.Error("request get does not show status actioned")
	}
}

func TestRequestActionedRefusals(t *testing.T) {
	id, req, answers := answeredDecision(t, "a")
	open := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	gone := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	must(t, "request", "withdraw", gone)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no session", []string{req, "--answer", answers[0]}, "name the session"},
		{"no answer", []string{req, "--session", "s1"}, "--answer is required"},
		{"an open request", []string{open, "--answer", answers[0], "--session", "s1"}, "is open"},
		{"a withdrawn request", []string{gone, "--answer", answers[0], "--session", "s1"}, "was withdrawn"},
		{"not an answer of the request", []string{req, "--answer", "evt_nope", "--session", "s1"}, "is not an answer of request " + req},
	} {
		t.Setenv("SATELLE_SESSION", "")
		if _, err := run(t, "", append([]string{"request", "actioned"}, tc.args...)...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
	if got := actionedEvents(t, id); len(got) != 0 {
		t.Fatalf("a refusal appended %+v", got)
	}
	must(t, "request", "actioned", req, "--answer", answers[0], "--session", "s1")
	first := requestRow(t, req).ActionedEvent
	if _, err := run(t, "", "request", "actioned", req, "--answer", answers[0], "--session", "s1"); err == nil ||
		!strings.Contains(err.Error(), "already actioned") || !strings.Contains(err.Error(), first) {
		t.Errorf("a second actioned: %v", err)
	}
	for _, verb := range [][]string{{"withdraw", req}, {"note", req, "--body", "late"}, {"amend", req, "--file", writeBody(t, optionsBody)}} {
		if _, err := run(t, "", append([]string{"request"}, verb...)...); err == nil || !strings.Contains(err.Error(), "was actioned") || !strings.Contains(err.Error(), first) {
			t.Errorf("%s on an actioned request: %v", verb[0], err)
		}
	}
	if got := actionedEvents(t, id); len(got) != 1 {
		t.Errorf("request.actioned events %+v", got)
	}
}

func TestRequestActionedNeedsALogin(t *testing.T) {
	_, req, answers := answeredDecision(t, "a")
	gc, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if err := (hosted.FileStore{}).Delete(hosted.ConfiguredServer(gc)); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "", "request", "actioned", req, "--answer", answers[0], "--session", "s1"); err == nil || !strings.Contains(err.Error(), "satelle login") {
		t.Errorf("actioned with no login: %v", err)
	}
}

func TestAnswerAfterActionedIsRefused(t *testing.T) {
	id, req, answers := answeredDecision(t, "a")
	must(t, "request", "actioned", req, "--answer", answers[0], "--session", "s1")
	actioned := requestRow(t, req).ActionedEvent
	attachReasoning(t, id, "reasoning.md")
	for _, args := range [][]string{
		{"answer", req, "--option", "b"},
		{"relay", req, "--option", "b", "--source", "chat", "--session", "s1"},
		{"independent", req, "--option", "b", "--reasoning", "reasoning.md", "--session", "s1"},
	} {
		if _, err := run(t, "", append([]string{"request"}, args...)...); err == nil || !strings.Contains(err.Error(), "actioned") || !strings.Contains(err.Error(), actioned) {
			t.Errorf("%s after actioned: %v", args[0], err)
		}
	}
	if n := countEvents(t, id, item.KindRequestAnswered); n != 1 {
		t.Errorf("%d request.answered events, want 1", n)
	}
	if r := requestRow(t, req); r.Status != item.RequestStatusActioned || r.AnswerOption != "a" {
		t.Errorf("row %+v", r)
	}
}

func TestActionedRefusesAnOlderAnswer(t *testing.T) {
	id, req, answers := answeredDecision(t, "a", "b")
	_, err := run(t, "", "request", "actioned", req, "--answer", answers[0], "--session", "s1")
	if err == nil || !strings.Contains(err.Error(), "is not its latest: "+answers[1]) {
		t.Errorf("actioned on an older answer: %v", err)
	}
	if got := actionedEvents(t, id); len(got) != 0 {
		t.Fatalf("a refused actioned appended %+v", got)
	}
	must(t, "request", "actioned", req, "--answer", answers[1], "--session", "s1")
	if r := requestRow(t, req); r.Status != item.RequestStatusActioned || r.ActionedAnswer != answers[1] || r.AnswerOption != "b" {
		t.Errorf("row %+v", r)
	}
}

func TestLedgerAppendRefusesRequestActioned(t *testing.T) {
	id, req, answers := answeredDecision(t, "a")
	before := len(chainKinds(t, id))
	_, err := run(t, "", "ledger", "append", id, "--kind", item.KindRequestActioned, "--payload", `{"request":"`+req+`","answer":"`+answers[0]+`"}`)
	if err == nil || !strings.Contains(err.Error(), "written only by satelle's own verbs") {
		t.Errorf("ledger append request.actioned: %v", err)
	}
	if after := len(chainKinds(t, id)); after != before {
		t.Errorf("the chain grew from %d to %d events", before, after)
	}
}
