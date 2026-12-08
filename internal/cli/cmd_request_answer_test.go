package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/item"
)

const optionsBody = `{"question":"q","options":[{"id":"a"},{"id":"b"}]}`

func answerSetup(t *testing.T, classes map[string]string) string {
	t.Helper()
	isolate(t)
	must(t, "init")
	signInAs(t, "ada@example.com", "Ada")
	for name, body := range classes {
		declareClass(t, name, body)
	}
	return createID(t, "story", "create", "--title", "needs a person", "--criteria", "c")
}

func openWithBody(t *testing.T, id, class, body string, addressee ...string) string {
	t.Helper()
	args := append([]string{"request", "open", id, "--class", class, "--file", writeBody(t, body)}, addressee...)
	return strings.TrimSpace(must(t, args...))
}

func requestRow(t *testing.T, req string) item.Request {
	t.Helper()
	for _, r := range listRequests(t) {
		if r.ID == req {
			return r
		}
	}
	t.Fatalf("no row for %s", req)
	return item.Request{}
}

func answeredPayload(t *testing.T, id string) (item.RequestAnswered, string) {
	t.Helper()
	evs := chainKinds(t, id)
	last := evs[len(evs)-1]
	if last.Kind != item.KindRequestAnswered {
		t.Fatalf("last event %s, want %s", last.Kind, item.KindRequestAnswered)
	}
	var p item.RequestAnswered
	if err := json.Unmarshal(last.Payload, &p); err != nil {
		t.Fatal(err)
	}
	return p, last.ID
}

func TestRequestAnswerUnverifiedAppendsAnswered(t *testing.T) {
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\n"})
	req := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	out := must(t, "request", "answer", req, "--option", "a")
	if want := "answered " + req + ": a (unverified)\n"; out != want {
		t.Errorf("answer printed %q, want %q", out, want)
	}
	p, evID := answeredPayload(t, id)
	if p.Request != req || p.Option != "a" || p.Body != "" || p.Proof != item.AnswerProofUnverified || p.Session != "" {
		t.Errorf("request.answered payload %+v", p)
	}
	evs := chainKinds(t, id)
	_, o := eventOrigin(t, evs[len(evs)-1])
	if o.Identity != "ada@example.com" {
		t.Errorf("answered origin identity %q", o.Identity)
	}
	r := requestRow(t, req)
	if r.Status != item.RequestStatusAnswered || r.AnswerOption != "a" || r.AnsweredBy == nil || *r.AnsweredBy != "ada@example.com" ||
		r.AnsweredOrigin == nil || r.AnsweredOrigin.Identity != "ada@example.com" || r.AnsweredEvent != evID || r.AnsweredAt == nil ||
		r.AnsweredProof != item.AnswerProofUnverified || r.AnswerBody != "" {
		t.Errorf("answered row %+v", r)
	}
	line := strings.TrimSpace(must(t, "request", "list"))
	if !strings.HasPrefix(line, req+" answered ") || !strings.HasSuffix(line, " unverified") {
		t.Errorf("text line %q", line)
	}
	if rows := listRequests(t, "--open"); len(rows) != 0 {
		t.Errorf("an answered request lists as open: %+v", rows)
	}
}

func TestRequestAnswerRefusedByTheEditGate(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	got := claudeDenyReason(t, claudePayload("s-1", dir, "Bash", "", "env -u SATELLE_SESSION -u CLAUDECODE satelle request answer req_1 --option reject"))
	if got != hook.RequestAnswerDenied {
		t.Errorf("the edit gate's answer: %q, want the answer denial", got)
	}
}

func TestRequestAnswerTerminalProofRefusesWithoutTerminal(t *testing.T) {
	id := answerSetup(t, map[string]string{"approval": "title = \"Approval\"\nproof = \"terminal\"\n"})
	req := openWithBody(t, id, "approval", optionsBody, "--to", "ada@example.com")
	useTerminal(t, nil)
	if _, err := run(t, "", "request", "answer", req, "--option", "a"); err == nil || !strings.Contains(err.Error(), "no controlling terminal") || !strings.Contains(err.Error(), "nothing answered") {
		t.Errorf("no terminal: %v", err)
	}
	opened := false
	openTerminal = func() (io.ReadWriteCloser, error) { opened = true; return nil, errNoTerminal }
	if _, err := run(t, "", "request", "answer", req, "--option", "a", "--session", "s1"); err == nil || !strings.Contains(err.Error(), "named session (s1)") {
		t.Errorf("a named session: %v", err)
	}
	if opened {
		t.Error("a named session reached the terminal")
	}
	if n := countEvents(t, id, item.KindRequestAnswered); n != 0 {
		t.Errorf("%d request.answered events after refusals", n)
	}
	if r := requestRow(t, req); !r.Open() {
		t.Errorf("the request is %s", r.Status)
	}
}

func TestRequestAnswerTerminalProofRetyped(t *testing.T) {
	id := answerSetup(t, map[string]string{"approval": "title = \"Approval\"\nproof = \"terminal\"\n"})
	req := openWithBody(t, id, "approval", optionsBody, "--to", "ada@example.com")
	wrong := "req_wrong"
	useTerminal(t, &wrong)
	if _, err := run(t, "", "request", "answer", req, "--option", "a"); err == nil || !strings.Contains(err.Error(), "nothing answered") {
		t.Errorf("a wrong retype: %v", err)
	}
	if n := countEvents(t, id, item.KindRequestAnswered); n != 0 {
		t.Fatalf("%d request.answered events after a wrong retype", n)
	}
	ft := useTerminal(t, &req)
	if out := must(t, "request", "answer", req, "--option", "b"); !strings.Contains(out, "(terminal)") {
		t.Errorf("answer printed %q", out)
	}
	if !strings.Contains(ft.prompt.String(), req) {
		t.Errorf("the prompt %q does not name the request", ft.prompt.String())
	}
	if p, _ := answeredPayload(t, id); p.Proof != item.AnswerProofTerminal || p.Option != "b" {
		t.Errorf("payload %+v", p)
	}
	if n := countEvents(t, id, item.KindRequestAnswered); n != 1 {
		t.Errorf("%d request.answered events", n)
	}
	if r := requestRow(t, req); r.Status != item.RequestStatusAnswered || r.AnsweredProof != item.AnswerProofTerminal {
		t.Errorf("row %+v", r)
	}
}

func TestRequestAnswerRefusesOutsideTheAddressee(t *testing.T) {
	id := answerSetup(t, map[string]string{
		"decision": "title = \"Decision\"\n[roles]\nops = [\"bob@example.com\", \"cy@example.com\"]\nleads = [\"ada@example.com\"]\n",
	})
	toBob := openWithBody(t, id, "decision", optionsBody, "--to", "bob@example.com")
	if _, err := run(t, "", "request", "answer", toBob, "--option", "a"); err == nil || !strings.Contains(err.Error(), "addressed to bob@example.com") {
		t.Errorf("outside an identity addressee: %v", err)
	}
	toOps := openWithBody(t, id, "decision", optionsBody, "--role", "ops")
	if _, err := run(t, "", "request", "answer", toOps, "--option", "a"); err == nil || !strings.Contains(err.Error(), "role:ops") || !strings.Contains(err.Error(), "bob@example.com, cy@example.com") {
		t.Errorf("outside a role addressee: %v", err)
	}
	if n := countEvents(t, id, item.KindRequestAnswered); n != 0 {
		t.Fatalf("%d request.answered events after refusals", n)
	}
	toLeads := openWithBody(t, id, "decision", optionsBody, "--role", "leads")
	must(t, "request", "answer", toLeads, "--option", "a")
	if r := requestRow(t, toLeads); r.Status != item.RequestStatusAnswered {
		t.Errorf("a role member's answer: %+v", r)
	}
}

func TestRequestAnswerRejectAllAlwaysValid(t *testing.T) {
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\n", "note": "title = \"Note\"\nanswer = \"text\"\n"})
	notJSON := openWithBody(t, id, "decision", "Which store?\n", "--to", "ada@example.com")
	noReject := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	textClass := openWithBody(t, id, "note", "say something", "--to", "ada@example.com")
	if _, err := run(t, "", "request", "answer", noReject, "--option", "zzz"); err == nil || !strings.Contains(err.Error(), "its options: a, b, reject") {
		t.Errorf("an option not in the body: %v", err)
	}
	for _, req := range []string{notJSON, noReject, textClass} {
		must(t, "request", "answer", req, "--option", item.RejectAll)
		if p, _ := answeredPayload(t, id); p.Request != req || p.Option != item.RejectAll {
			t.Errorf("%s payload %+v", req, p)
		}
		if r := requestRow(t, req); r.Status != item.RequestStatusAnswered || r.AnswerOption != item.RejectAll {
			t.Errorf("%s row %+v", req, r)
		}
	}
}

func TestRequestAnswerFreeText(t *testing.T) {
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\n", "note": "title = \"Note\"\nanswer = \"text\"\n"})
	req := openWithBody(t, id, "note", "which store?", "--to", "ada@example.com")
	if _, err := run(t, "", "request", "answer", req, "--option", "a"); err == nil || !strings.Contains(err.Error(), "free-text") {
		t.Errorf("an option on a text class: %v", err)
	}
	if _, err := run(t, "", "request", "answer", req, "--text", "   "); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("whitespace text: %v", err)
	}
	opt := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	if _, err := run(t, "", "request", "answer", opt, "--text", "use postgres"); err == nil || !strings.Contains(err.Error(), "takes an option") {
		t.Errorf("text on an option class: %v", err)
	}
	if n := countEvents(t, id, item.KindRequestAnswered); n != 0 {
		t.Fatalf("%d request.answered events after refusals", n)
	}
	must(t, "request", "answer", req, "--text", "use postgres")
	p, _ := answeredPayload(t, id)
	if p.Body != "use postgres" || p.Option != "" {
		t.Errorf("payload %+v", p)
	}
	if r := requestRow(t, req); r.AnswerBody != "use postgres" || r.AnswerOption != "" {
		t.Errorf("row %+v", r)
	}
}

func TestRequestAnswerRefusesWithdrawn(t *testing.T) {
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\n"})
	req := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	must(t, "request", "withdraw", req)
	if _, err := run(t, "", "request", "answer", req, "--option", "a"); err == nil || !strings.Contains(err.Error(), "was withdrawn") {
		t.Errorf("a withdrawn request: %v", err)
	}
	if n := countEvents(t, id, item.KindRequestAnswered); n != 0 {
		t.Errorf("%d request.answered events", n)
	}
	if r := requestRow(t, req); r.Status != item.RequestStatusWithdrawn {
		t.Errorf("row %+v", r)
	}
}

func TestRequestAnswerChangesBeforeActioned(t *testing.T) {
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\n"})
	req := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	must(t, "request", "answer", req, "--option", "a")
	first, firstID := answeredPayload(t, id)
	out := must(t, "request", "answer", req, "--option", "b")
	if want := "answered " + req + ": b (unverified)\n"; out != want {
		t.Errorf("a changed answer printed %q, want %q", out, want)
	}
	second, secondID := answeredPayload(t, id)
	if n := countEvents(t, id, item.KindRequestAnswered); n != 2 {
		t.Errorf("%d request.answered events, want 2", n)
	}
	if first.Option != "a" || second.Option != "b" || firstID == secondID {
		t.Errorf("answers on the ledger: %+v (%s) then %+v (%s)", first, firstID, second, secondID)
	}
	var ids []string
	for _, e := range chainKinds(t, id) {
		if e.Kind == item.KindRequestAnswered {
			ids = append(ids, e.ID)
		}
	}
	if len(ids) != 2 || ids[0] != firstID {
		t.Errorf("the earlier answer %s is not kept on the ledger: %v", firstID, ids)
	}
	if r := requestRow(t, req); r.Status != item.RequestStatusAnswered || r.AnswerOption != "b" || r.AnsweredEvent != secondID {
		t.Errorf("row %+v", r)
	}
	if _, err := run(t, "", "request", "withdraw", req); err == nil || !strings.Contains(err.Error(), "was answered") {
		t.Errorf("withdrawing an answered request: %v", err)
	}
	if n := countEvents(t, id, item.KindRequestWithdrawn); n != 0 {
		t.Errorf("%d request.withdrawn events", n)
	}
	if _, err := run(t, "", "request", "note", req, "--body", "late"); err == nil || !strings.Contains(err.Error(), "was answered") {
		t.Errorf("noting an answered request: %v", err)
	}
}

func TestRequestAnswerOnAnAnsweredActClassIsRefusedBeforeTheScript(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	id := actSetup(t, "#!/bin/sh\ncat > /dev/null\necho ran >> "+marker+"\necho 'identity: ada@contoso.com'\necho 'result: voted'\n")
	req := openWithBody(t, id, "pr-vote", actBody, "--to", "ada@example.com")
	must(t, "request", "answer", req, "--option", "reject")
	_, first := answeredPayload(t, id)
	_, err := run(t, "", "request", "answer", req, "--option", "approve")
	if err == nil || !strings.Contains(err.Error(), "declares act .satelle/scripts/act.sh") || !strings.Contains(err.Error(), first) {
		t.Errorf("a further answer on an act class: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("the act script ran on a refused answer: %v", err)
	}
	if n := countEvents(t, id, item.KindRequestAnswered); n != 1 {
		t.Errorf("%d request.answered events, want 1", n)
	}
	if r := requestRow(t, req); r.AnswerOption != "reject" {
		t.Errorf("row %+v", r)
	}
}

func TestRequestAnswerLedgerAppendRefused(t *testing.T) {
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\n"})
	before := len(chainKinds(t, id))
	_, err := run(t, "", "ledger", "append", id, "--kind", item.KindRequestAnswered, "--payload", `{"request":"req_x","option":"a"}`)
	if err == nil || !strings.Contains(err.Error(), "written only by satelle's own verbs") {
		t.Errorf("ledger append request.answered: %v", err)
	}
	if after := len(chainKinds(t, id)); after != before {
		t.Errorf("the chain grew from %d to %d events", before, after)
	}
}

func TestRequestAnswerNeedsALogin(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "decision", "title = \"Decision\"\n")
	id := createID(t, "story", "create", "--title", "x", "--criteria", "c")
	req := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	if _, err := run(t, "", "request", "answer", req, "--option", "a"); err == nil || !strings.Contains(err.Error(), "satelle login") {
		t.Errorf("signed out: %v", err)
	}
}

func TestHelpRequestsDescribesAnswer(t *testing.T) {
	isolate(t)
	must(t, "init")
	out := must(t, "help", "requests")
	for _, want := range []string{"request answer", "answered_proof", "request.answered", "ledger append"} {
		if !strings.Contains(out, want) {
			t.Errorf("satelle help requests does not mention %q", want)
		}
	}
}

func TestRequestAnswerRefusesAnOlderBodyVersion(t *testing.T) {
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\n"})
	req := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	if d := requestDetail(t, req); d.BodyVersion != 0 {
		t.Fatalf("a new request at body_version %d", d.BodyVersion)
	}
	must(t, "request", "amend", req, "--file", writeBody(t, `{"question":"q2","options":[{"id":"a"},{"id":"b"}]}`))
	d := requestDetail(t, req)
	_, err := run(t, "", "request", "answer", req, "--option", "a", "--version", "0")
	if err == nil || !strings.Contains(err.Error(), "amended at") || !strings.Contains(err.Error(), "body version 1") ||
		!strings.Contains(err.Error(), d.AmendedAt.UTC().Format("2006-01-02T15:04:05Z07:00")) {
		t.Errorf("an answer to an older version: %v", err)
	}
	if n := countEvents(t, id, item.KindRequestAnswered); n != 0 {
		t.Errorf("%d request.answered events after the refusal", n)
	}
	if r := requestRow(t, req); !r.Open() {
		t.Errorf("the request is %s after the refusal", r.Status)
	}
	must(t, "request", "answer", req, "--option", "a", "--version", "1")
	if p, _ := answeredPayload(t, id); p.Version != 1 {
		t.Errorf("payload version %d, want 1", p.Version)
	}
	if r := requestRow(t, req); r.AnswerVersion == nil || *r.AnswerVersion != 1 {
		t.Errorf("answer_version %v, want 1", r.AnswerVersion)
	}
}

func TestRequestAnswerWithoutVersionRecordsTheCurrentVersion(t *testing.T) {
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\n"})
	req := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	must(t, "request", "amend", req, "--file", writeBody(t, optionsBody))
	must(t, "request", "answer", req, "--option", "b")
	if p, _ := answeredPayload(t, id); p.Version != 1 {
		t.Errorf("payload version %d, want 1", p.Version)
	}
	if r := requestRow(t, req); r.AnswerVersion == nil || *r.AnswerVersion != 1 || r.BodyVersion != 1 {
		t.Errorf("answered row %+v", r)
	}
}

func TestRequestAnswerRefusesAVersionThatDoesNotExist(t *testing.T) {
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\n"})
	req := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	for v, want := range map[string]string{"5": "has no body version 5; its current version is 0", "-1": "0 or more"} {
		if _, err := run(t, "", "request", "answer", req, "--option", "a", "--version", v); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("--version %s: %v, want %q", v, err, want)
		}
	}
	if n := countEvents(t, id, item.KindRequestAnswered); n != 0 {
		t.Errorf("%d request.answered events", n)
	}
}

func TestRequestAnswerAckOnARequestWithNoOptions(t *testing.T) {
	id := answerSetup(t, map[string]string{"approval": "title = \"Approval\"\n", "note": "title = \"Note\"\nanswer = \"text\"\n"})
	bodies := map[string]string{
		"plain text":           "Run scripts/break-glass.sh\n",
		"JSON with no options": `{"question":"Did you run it?","summary":"s","details":"d","command":"scripts/break-glass.sh"}`,
		"empty options":        `{"question":"Did you run it?","options":[]}`,
	}
	for name, body := range bodies {
		req := openWithBody(t, id, "approval", body, "--to", "ada@example.com")
		before := countEvents(t, id, item.KindRequestAnswered)
		if _, err := run(t, "", "request", "answer", req, "--option", "zzz"); err == nil ||
			!strings.Contains(err.Error(), "--option ack") || !strings.Contains(err.Error(), "--option reject") {
			t.Errorf("%s: an unlisted option on a request with no options: %v", name, err)
		}
		if n := countEvents(t, id, item.KindRequestAnswered); n != before {
			t.Fatalf("%s: a refused option appended request.answered", name)
		}
		out := must(t, "request", "answer", req, "--option", item.Acknowledge)
		if want := "answered " + req + ": ack (unverified)\n"; out != want {
			t.Errorf("%s: answer printed %q, want %q", name, out, want)
		}
		if p, _ := answeredPayload(t, id); p.Request != req || p.Option != item.Acknowledge || p.Body != "" {
			t.Errorf("%s: payload %+v", name, p)
		}
		if r := requestRow(t, req); r.Status != item.RequestStatusAnswered || r.AnswerOption != item.Acknowledge {
			t.Errorf("%s: row %+v", name, r)
		}
	}
	text := openWithBody(t, id, "note", "Run scripts/break-glass.sh\n", "--to", "ada@example.com")
	before := countEvents(t, id, item.KindRequestAnswered)
	if _, err := run(t, "", "request", "answer", text, "--option", item.Acknowledge); err == nil || !strings.Contains(err.Error(), "free-text") {
		t.Errorf("ack on a text class: %v", err)
	}
	if n := countEvents(t, id, item.KindRequestAnswered); n != before {
		t.Errorf("ack on a text class appended request.answered")
	}
	if r := requestRow(t, text); !r.Open() {
		t.Errorf("the text request is %s", r.Status)
	}
}

func TestRequestAnswerAckRefusedWhenTheBodyListsOptions(t *testing.T) {
	id := answerSetup(t, map[string]string{"approval": "title = \"Approval\"\n"})
	req := openWithBody(t, id, "approval", optionsBody, "--to", "ada@example.com")
	_, err := run(t, "", "request", "answer", req, "--option", item.Acknowledge)
	if err == nil || !strings.Contains(err.Error(), "has no option ack") || !strings.Contains(err.Error(), "its options: a, b, reject") {
		t.Errorf("ack on a body with options: %v", err)
	}
	if n := countEvents(t, id, item.KindRequestAnswered); n != 0 {
		t.Errorf("%d request.answered events after the refusal", n)
	}
	if r := requestRow(t, req); !r.Open() {
		t.Errorf("the request is %s", r.Status)
	}
	listed := openWithBody(t, id, "approval", `{"question":"q","options":[{"id":"ack"},{"id":"later"}]}`, "--to", "ada@example.com")
	must(t, "request", "answer", listed, "--option", item.Acknowledge)
	if r := requestRow(t, listed); r.Status != item.RequestStatusAnswered || r.AnswerOption != item.Acknowledge {
		t.Errorf("a listed ack option: %+v", r)
	}
}

func TestHelpRequestsDescribesAck(t *testing.T) {
	isolate(t)
	must(t, "init")
	out := must(t, "help", "requests")
	for _, want := range []string{"lists no options", "--option ack", "--option reject", "`command`", "does not read `command`"} {
		if !strings.Contains(out, want) {
			t.Errorf("satelle help requests does not mention %q", want)
		}
	}
	flat := strings.Join(strings.Fields(out), " ")
	for _, want := range []string{"ack button and reject all", "copy command button"} {
		if !strings.Contains(flat, want) {
			t.Errorf("satelle help requests does not mention %q", want)
		}
	}
	if strings.Contains(flat, "read-only, with no select and no reject all") {
		t.Error("satelle help requests still says a request with no options shows read-only")
	}
}

const actClass = "title = \"PR vote\"\n[act]\nscript = \"scripts/act.sh\"\nparams = [\"pr\"]\n"

const actBody = `{"question":"Approve PR 3392?","options":["approve","later"],"act":{"pr":"3392"}}`

func actSetup(t *testing.T, script string) string {
	t.Helper()
	isolate(t)
	must(t, "init")
	signInAs(t, "ada@example.com", "Ada")
	path := filepath.Join(".satelle", "scripts", "act.sh")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	declareClass(t, "pr-vote", actClass)
	declareClass(t, "decision", "title = \"Decision\"\n")
	return createID(t, "story", "create", "--title", "needs a vote", "--criteria", "c")
}

const actOK = "#!/bin/sh\ncat > /dev/null\necho 'identity: ada@contoso.com'\necho 'result: voted approve on 3392'\n"

func TestRequestAnswerRunsTheActAndPrintsIt(t *testing.T) {
	id := actSetup(t, actOK)
	req := openWithBody(t, id, "pr-vote", actBody, "--to", "ada@example.com")
	out := must(t, "request", "answer", req, "--option", "approve")
	if want := "answered " + req + ": approve (unverified) · acted as ada@contoso.com: voted approve on 3392\n"; out != want {
		t.Errorf("answer printed %q, want %q", out, want)
	}
	if p, _ := answeredPayload(t, id); p.ActIdentity != "ada@contoso.com" || p.ActResult != "voted approve on 3392" || p.Proof != item.AnswerProofUnverified {
		t.Errorf("request.answered %+v", p)
	}
}

func TestRequestAnswerActFailureRefuses(t *testing.T) {
	id := actSetup(t, "#!/bin/sh\necho 'not signed in to Azure DevOps' >&2\nexit 3\n")
	req := openWithBody(t, id, "pr-vote", actBody, "--to", "ada@example.com")
	_, err := run(t, "", "request", "answer", req, "--option", "approve")
	if err == nil || !strings.Contains(err.Error(), "exited 3") || !strings.Contains(err.Error(), "not signed in to Azure DevOps") {
		t.Errorf("a failing act: %v", err)
	}
	if n := countEvents(t, id, item.KindRequestAnswered); n != 0 {
		t.Errorf("%d request.answered events", n)
	}
	if r := requestRow(t, req); !r.Open() {
		t.Errorf("the request is %s", r.Status)
	}
}

func TestRequestListJSONShowsActIdentityAndResult(t *testing.T) {
	id := actSetup(t, actOK)
	req := openWithBody(t, id, "pr-vote", actBody, "--to", "ada@example.com")
	plain := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	must(t, "request", "answer", req, "--option", "approve")
	must(t, "request", "answer", plain, "--option", "a")
	var rows []map[string]any
	if err := json.Unmarshal([]byte(must(t, "request", "list", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		switch r["id"] {
		case req:
			act, _ := r["act"].(map[string]any)
			if r["act_identity"] != "ada@contoso.com" || r["act_result"] != "voted approve on 3392" || act["script"] != ".satelle/scripts/act.sh" {
				t.Errorf("act row %v", r)
			}
		case plain:
			for _, k := range []string{"act", "act_identity", "act_result"} {
				if _, ok := r[k]; ok {
					t.Errorf("a class without act carries %s: %v", k, r)
				}
			}
		}
	}
	if out := must(t, "request", "list", "--class", "pr-vote"); !strings.Contains(out, " acted as ada@contoso.com") {
		t.Errorf("text line %q", out)
	}
}

func TestRequestOpenRefusesAnUndeclaredActField(t *testing.T) {
	id := actSetup(t, actOK)
	_, err := run(t, "", "request", "open", id, "--class", "pr-vote", "--file", writeBody(t, `{"question":"q","options":["a"],"act":{"pr":"1","code":"rm -rf /"}}`), "--to", "ada@example.com")
	if err == nil || !strings.Contains(err.Error(), "act input field code") {
		t.Errorf("an undeclared act field: %v", err)
	}
	if rows := listRequests(t); len(rows) != 0 {
		t.Errorf("a refused open added %v", rows)
	}
}

func TestRequestAnswerRecordsAComment(t *testing.T) {
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\n"})
	req := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	out := must(t, "request", "answer", req, "--option", "a", "--comment", "labs CLI runs anywhere")
	if want := "answered " + req + ": a (unverified)\n"; out != want {
		t.Errorf("answer printed %q, want %q", out, want)
	}
	p, _ := answeredPayload(t, id)
	if p.Option != "a" || p.Comment != "labs CLI runs anywhere" {
		t.Errorf("request.answered payload %+v", p)
	}
	if r := requestRow(t, req); r.AnswerComment != "labs CLI runs anywhere" {
		t.Errorf("row answer_comment %q", r.AnswerComment)
	}
	rejected := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	must(t, "request", "answer", rejected, "--option", item.RejectAll, "--comment", "why")
	if p, _ := answeredPayload(t, id); p.Option != item.RejectAll || p.Comment != "why" {
		t.Errorf("reject payload %+v", p)
	}
}

func TestRequestGetAndListShowTheAnswerComment(t *testing.T) {
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\n"})
	req := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	comment := "line one\nline two"
	must(t, "request", "answer", req, "--option", "a", "--comment", comment)
	var d item.RequestDetail
	if err := json.Unmarshal([]byte(must(t, "request", "get", req, "--json")), &d); err != nil {
		t.Fatal(err)
	}
	if d.AnswerComment != comment {
		t.Errorf("get --json answer_comment %q", d.AnswerComment)
	}
	got := must(t, "request", "get", req)
	for _, want := range []string{"answer: a (unverified)\n", "comment:\n  line one\n  line two\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("request get lacks %q:\n%s", want, got)
		}
	}
	var rows []item.Request
	if err := json.Unmarshal([]byte(must(t, "request", "list", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].AnswerComment != comment {
		t.Errorf("request list --json rows %+v", rows)
	}
}

func TestRequestAnswerWithoutCommentRecordsNone(t *testing.T) {
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\n"})
	for _, extra := range [][]string{nil, {"--comment", "   "}} {
		req := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
		must(t, append([]string{"request", "answer", req, "--option", "a"}, extra...)...)
		assertNoComment(t, id, req)
	}
}

func assertNoComment(t *testing.T, id, req string) {
	t.Helper()
	evs := chainKinds(t, id)
	if last := evs[len(evs)-1]; strings.Contains(string(last.Payload), `"comment"`) {
		t.Errorf("request.answered carries a comment key: %s", last.Payload)
	}
	if r := requestRow(t, req); r.AnswerComment != "" {
		t.Errorf("row answer_comment %q", r.AnswerComment)
	}
	if got := must(t, "request", "get", req); strings.Contains(got, "comment:") {
		t.Errorf("request get prints a comment:\n%s", got)
	}
	if js := must(t, "request", "list", "--json"); strings.Contains(js, "answer_comment") {
		t.Errorf("request list --json carries answer_comment")
	}
}
