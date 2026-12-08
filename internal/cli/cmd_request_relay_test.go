package cli

import (
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
)

const (
	relayClass       = "title = \"Relayed\"\naccept = [\"person\", \"relayed\"]\n"
	independentClass = "title = \"Independent\"\naccept = [\"independent\"]\n"
)

func answeredCount(t *testing.T, id string) int {
	t.Helper()
	n := 0
	for _, e := range chainKinds(t, id) {
		if e.Kind == item.KindRequestAnswered {
			n++
		}
	}
	return n
}

func TestRelayAcceptedOnADefaultClass(t *testing.T) {
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\n"})
	req := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	if got := strings.Join(requestRow(t, req).Accept, ","); got != "person,relayed" {
		t.Errorf("a class with no accept stamped %q, want person,relayed", got)
	}
	out := must(t, "request", "relay", req, "--option", "a", "--source", "chat", "--session", "s-1")
	if want := "relayed " + req + ": a (relayed chat)\n"; out != want {
		t.Errorf("relay printed %q, want %q", out, want)
	}
	p, _ := answeredPayload(t, id)
	if p.Proof != item.AnswerProofRelayed || p.Source != "chat" || p.Session != "s-1" {
		t.Errorf("request.answered payload %+v", p)
	}
}

func TestRelayRefusedOnAPersonOnlyClass(t *testing.T) {
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\naccept = [\"person\"]\n"})
	req := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	_, err := run(t, "", "request", "relay", req, "--option", "a", "--source", "chat", "--session", "s-1")
	if err == nil || !strings.Contains(err.Error(), "accepts person;") || strings.Contains(err.Error(), "withdraw") {
		t.Errorf("relay on a person-only class: %v", err)
	}
	if n := answeredCount(t, id); n != 0 {
		t.Errorf("%d request.answered appended", n)
	}
}

func TestIndependentRefusedOnADefaultClass(t *testing.T) {
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\n"})
	req := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	attachReasoning(t, id, "reasoning.md")
	_, err := run(t, "", "request", "independent", req, "--option", "a", "--reasoning", "reasoning.md", "--session", "s-1")
	if err == nil || !strings.Contains(err.Error(), "accepts person, relayed;") ||
		!strings.Contains(err.Error(), "an independent answer is not one of them") || strings.Contains(err.Error(), "withdraw") {
		t.Errorf("independent on a class with no accept: %v", err)
	}
	if n := answeredCount(t, id); n != 0 {
		t.Errorf("%d request.answered appended", n)
	}
}

func TestRequestRelayRecordsSourceAndLink(t *testing.T) {
	id := answerSetup(t, map[string]string{"relayed": relayClass})
	req := openWithBody(t, id, "relayed", optionsBody, "--to", "bob@example.com")
	out := must(t, "request", "relay", req, "--option", "a", "--source", "slack", "--link", "https://x", "--session", "s-1")
	if want := "relayed " + req + ": a (relayed slack)\n"; out != want {
		t.Errorf("relay printed %q, want %q", out, want)
	}
	p, _ := answeredPayload(t, id)
	if p.Proof != item.AnswerProofRelayed || p.Source != "slack" || p.Link != "https://x" || p.Session != "s-1" || p.Option != "a" {
		t.Errorf("request.answered payload %+v", p)
	}
	evs := chainKinds(t, id)
	if _, o := eventOrigin(t, evs[len(evs)-1]); o.Identity != "ada@example.com" {
		t.Errorf("answered origin identity %q", o.Identity)
	}
	r := requestRow(t, req)
	if r.AnsweredSource != "slack" || r.AnsweredLink != "https://x" || r.AnsweredProof != item.AnswerProofRelayed ||
		r.AnsweredBy == nil || *r.AnsweredBy != "ada@example.com" {
		t.Errorf("relayed row %+v", r)
	}
	js := must(t, "request", "list", "--json")
	for _, f := range []string{`"answered_source"`, `"answered_link"`, `"accept"`} {
		if !strings.Contains(js, f) {
			t.Errorf("request list --json lacks %s", f)
		}
	}
	if line := strings.TrimSpace(must(t, "request", "list")); !strings.HasSuffix(line, " relayed slack") {
		t.Errorf("list line %q", line)
	}
}

func TestRequestRelayChangesARelayedAnswer(t *testing.T) {
	id := answerSetup(t, map[string]string{"relayed": relayClass})
	req := openWithBody(t, id, "relayed", optionsBody, "--to", "bob@example.com")
	must(t, "request", "relay", req, "--option", "a", "--source", "chat", "--session", "s-1")
	out := must(t, "request", "relay", req, "--option", "b", "--source", "slack", "--session", "s-1")
	if want := "relayed " + req + ": b (relayed slack)\n"; out != want {
		t.Errorf("a changed relay printed %q, want %q", out, want)
	}
	if n := answeredCount(t, id); n != 2 {
		t.Errorf("%d request.answered events, want 2", n)
	}
	if r := requestRow(t, req); r.AnswerOption != "b" || r.AnsweredSource != "slack" || r.Status != item.RequestStatusAnswered {
		t.Errorf("row %+v", r)
	}
}

func TestRequestRelayTakesAFreeSourceLabel(t *testing.T) {
	id := answerSetup(t, map[string]string{"relayed": relayClass})
	req := openWithBody(t, id, "relayed", optionsBody, "--to", "ada@example.com")
	t.Setenv("SATELLE_SESSION", "s-2")
	must(t, "request", "relay", req, "--option", "b", "--source", "carrier-pigeon")
	if p, _ := answeredPayload(t, id); p.Source != "carrier-pigeon" || p.Link != "" || p.Session != "s-2" {
		t.Errorf("payload %+v", p)
	}
}

func TestRequestRelayRefusals(t *testing.T) {
	id := answerSetup(t, map[string]string{"relayed": relayClass})
	req := openWithBody(t, id, "relayed", optionsBody, "--to", "ada@example.com")
	for name, args := range map[string][]string{
		"empty source": {"--source", " ", "--session", "s-1"},
		"no source":    {"--session", "s-1"},
		"no session":   {"--source", "chat"},
	} {
		if _, err := run(t, "", append([]string{"request", "relay", req, "--option", "a"}, args...)...); err == nil {
			t.Errorf("%s: relay accepted", name)
		}
	}
	if _, err := run(t, "", "request", "relay", req, "--option", "a", "--source", "chat"); err == nil || !strings.Contains(err.Error(), "agent's verb") {
		t.Errorf("no session: %v", err)
	}
	if n := answeredCount(t, id); n != 0 {
		t.Errorf("%d request.answered appended", n)
	}
}

func TestRequestRelayNeedsALogin(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "relayed", relayClass)
	id := createID(t, "story", "create", "--title", "x", "--criteria", "c")
	req := openWithBody(t, id, "relayed", optionsBody, "--to", "ada@example.com")
	if _, err := run(t, "", "request", "relay", req, "--option", "a", "--source", "chat", "--session", "s-1"); err == nil || !strings.Contains(err.Error(), "satelle login") {
		t.Errorf("signed out: %v", err)
	}
	if _, err := run(t, "", "request", "independent", req, "--option", "a", "--reasoning", "r.md", "--session", "s-1"); err == nil {
		t.Errorf("independent signed out on a relay-only class accepted")
	}
	if n := answeredCount(t, id); n != 0 {
		t.Errorf("%d request.answered appended", n)
	}
}

func attachReasoning(t *testing.T, id, name string) {
	t.Helper()
	f := writeBody(t, "the reasoning")
	must(t, "story", "attach", id, "--name", name, "--file", f)
}

func TestRequestIndependentNamesTheReasoning(t *testing.T) {
	id := answerSetup(t, map[string]string{"indep": independentClass})
	req := openWithBody(t, id, "indep", optionsBody, "--to", "bob@example.com")
	attachReasoning(t, id, "reasoning.md")
	out := must(t, "request", "independent", req, "--option", "a", "--reasoning", "reasoning.md", "--session", "s-1")
	if want := "answered " + req + ": a (independent reasoning.md)\n"; out != want {
		t.Errorf("independent printed %q, want %q", out, want)
	}
	p, _ := answeredPayload(t, id)
	if p.Proof != item.AnswerProofIndependent || p.Reasoning != "reasoning.md" || p.Session != "s-1" {
		t.Errorf("request.answered payload %+v", p)
	}
	evs := chainKinds(t, id)
	if _, o := eventOrigin(t, evs[len(evs)-1]); o.Identity != "ada@example.com" {
		t.Errorf("answered origin identity %q", o.Identity)
	}
	r := requestRow(t, req)
	if r.AnsweredReasoning != "reasoning.md" || r.AnsweredProof != item.AnswerProofIndependent {
		t.Errorf("independent row %+v", r)
	}
	if !strings.Contains(must(t, "request", "list", "--json"), `"answered_reasoning"`) {
		t.Errorf("request list --json lacks answered_reasoning")
	}
	if line := strings.TrimSpace(must(t, "request", "list")); !strings.HasSuffix(line, " independent reasoning.md") {
		t.Errorf("list line %q", line)
	}
}

func TestRequestIndependentRefusals(t *testing.T) {
	id := answerSetup(t, map[string]string{"indep": independentClass})
	other := createID(t, "story", "create", "--title", "another", "--criteria", "c")
	attachReasoning(t, other, "elsewhere.md")
	attachReasoning(t, id, "reasoning.md")
	req := openWithBody(t, id, "indep", optionsBody, "--to", "ada@example.com")
	for _, name := range []string{"missing.md", "elsewhere.md"} {
		_, err := run(t, "", "request", "independent", req, "--option", "a", "--reasoning", name, "--session", "s-1")
		if err == nil || !strings.Contains(err.Error(), `"`+name+`"`) {
			t.Errorf("reasoning %s: %v", name, err)
		}
	}
	if _, err := run(t, "", "request", "independent", req, "--option", "a", "--reasoning", "reasoning.md"); err == nil || !strings.Contains(err.Error(), "agent's verb") {
		t.Errorf("no session: %v", err)
	}
	if _, err := run(t, "", "request", "answer", req, "--option", "a"); err == nil || !strings.Contains(err.Error(), "accepts independent;") {
		t.Errorf("a person's answer on an independent-only class: %v", err)
	}
	if n := answeredCount(t, id); n != 0 {
		t.Errorf("%d request.answered appended", n)
	}
}

func TestRequestIndependentNeedsALogin(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "indep", independentClass)
	id := createID(t, "story", "create", "--title", "x", "--criteria", "c")
	attachReasoning(t, id, "reasoning.md")
	req := openWithBody(t, id, "indep", optionsBody, "--to", "ada@example.com")
	if _, err := run(t, "", "request", "independent", req, "--option", "a", "--reasoning", "reasoning.md", "--session", "s-1"); err == nil || !strings.Contains(err.Error(), "satelle login") {
		t.Errorf("signed out: %v", err)
	}
	if n := answeredCount(t, id); n != 0 {
		t.Errorf("%d request.answered appended", n)
	}
}

func TestRequestRelayRecordsAComment(t *testing.T) {
	id := answerSetup(t, map[string]string{"relayed": relayClass})
	req := openWithBody(t, id, "relayed", optionsBody, "--to", "bob@example.com")
	must(t, "request", "relay", req, "--option", item.RejectAll, "--source", "chat", "--comment", "x", "--session", "s-1")
	if p, _ := answeredPayload(t, id); p.Option != item.RejectAll || p.Comment != "x" {
		t.Errorf("request.answered payload %+v", p)
	}
	if r := requestRow(t, req); r.AnswerComment != "x" {
		t.Errorf("row answer_comment %q", r.AnswerComment)
	}
}

func TestRequestRelayWithoutCommentRecordsNone(t *testing.T) {
	id := answerSetup(t, map[string]string{"relayed": relayClass})
	req := openWithBody(t, id, "relayed", optionsBody, "--to", "bob@example.com")
	must(t, "request", "relay", req, "--option", "a", "--source", "chat", "--session", "s-1")
	assertNoComment(t, id, req)
}

func TestRequestIndependentRecordsAComment(t *testing.T) {
	id := answerSetup(t, map[string]string{"indep": independentClass})
	req := openWithBody(t, id, "indep", optionsBody, "--to", "bob@example.com")
	attachReasoning(t, id, "reasoning.md")
	must(t, "request", "independent", req, "--option", "a", "--reasoning", "reasoning.md", "--comment", "y", "--session", "s-1")
	if p, _ := answeredPayload(t, id); p.Option != "a" || p.Comment != "y" {
		t.Errorf("request.answered payload %+v", p)
	}
}
