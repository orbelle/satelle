package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
)

func lastRequestEvent(t *testing.T, id, kind string, p any) {
	t.Helper()
	evs := chainKinds(t, id)
	last := evs[len(evs)-1]
	if last.Kind != kind {
		t.Fatalf("last event %s, want %s", last.Kind, kind)
	}
	if err := json.Unmarshal(last.Payload, p); err != nil {
		t.Fatal(err)
	}
}

func requestDetail(t *testing.T, req string) item.RequestDetail {
	t.Helper()
	var d item.RequestDetail
	if err := json.Unmarshal([]byte(must(t, "request", "get", req, "--json")), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestRequestAmendAppendsAndGetShowsTheNewBody(t *testing.T) {
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\n"})
	req := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	other := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	first := `{"question":"q1","options":[{"id":"a"}]}`
	if out := must(t, "request", "amend", req, "--file", writeBody(t, first)); out != "amended "+req+": version 1\n" {
		t.Errorf("first amend printed %q", out)
	}
	second := `{"question":"q2","options":[{"id":"b"}]}`
	out, err := run(t, second, "request", "amend", req, "--file", "-")
	if err != nil || out != "amended "+req+": version 2\n" {
		t.Errorf("amend from stdin printed %q, %v", out, err)
	}
	var p item.RequestAmended
	lastRequestEvent(t, id, item.KindRequestAmended, &p)
	if p.Request != req || p.Body != second || p.Version != 2 {
		t.Errorf("request.amended payload %+v", p)
	}
	d := requestDetail(t, req)
	if d.Body != second || d.Amendments != 2 || d.BodyVersion != 2 || d.AmendedAt == nil || d.Status != item.RequestStatusOpen {
		t.Errorf("request get --json after two amendments: %+v", d.Request)
	}
	if text := must(t, "request", "get", req); !strings.Contains(text, "body version: 2") {
		t.Errorf("request get lacks the body version:\n%s", text)
	}
	var raw []map[string]any
	if err := json.Unmarshal([]byte(must(t, "request", "list", "--json")), &raw); err != nil {
		t.Fatal(err)
	}
	for _, row := range raw {
		if row["id"] != other {
			continue
		}
		if row["amendments"] != float64(0) || row["body_version"] != float64(0) {
			t.Errorf("a never-amended row: amendments %v body_version %v", row["amendments"], row["body_version"])
		}
		if _, ok := row["amended_at"]; ok {
			t.Errorf("a never-amended row carries amended_at")
		}
	}
}

func TestRequestAmendRefusesAnUnknownID(t *testing.T) {
	answerSetup(t, nil)
	if _, err := run(t, "", "request", "amend", "req_nope", "--file", writeBody(t, optionsBody)); err == nil || !strings.Contains(err.Error(), "no request req_nope") {
		t.Errorf("amend of an unknown id: %v", err)
	}
}

func TestRequestAmendRefusesAnsweredAndWithdrawn(t *testing.T) {
	id := answerSetup(t, map[string]string{"decision": "title = \"Decision\"\n"})
	answered := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	withdrawn := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	must(t, "request", "answer", answered, "--option", "a")
	must(t, "request", "withdraw", withdrawn)
	for req, want := range map[string]string{answered: "answered", withdrawn: "withdrawn"} {
		before := requestRow(t, req)
		if _, err := run(t, "", "request", "amend", req, "--file", writeBody(t, `{"question":"new","options":["a"]}`)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("amend of a %s request: %v", want, err)
		}
		if after := requestRow(t, req); after.Body != before.Body || after.Status != before.Status || after.BodyVersion != 0 {
			t.Errorf("the refused amend changed the %s row: %+v", want, after)
		}
	}
	if n := countEvents(t, id, item.KindRequestAmended); n != 0 {
		t.Errorf("%d request.amended events after refusals", n)
	}
}

func TestRequestAmendRefusesABodyAnOptionClassCannotRender(t *testing.T) {
	id := answerSetup(t, map[string]string{
		"decision": "title = \"Decision\"\nanswer = \"option\"\n",
		"approval": "title = \"Approval\"\n",
	})
	req := openWithBody(t, id, "decision", optionsBody, "--to", "ada@example.com")
	for _, body := range []string{"not json", `{"question":"q"}`, `{"options":[{"id":"a"}]}`} {
		_, amendErr := run(t, "", "request", "amend", req, "--file", writeBody(t, body))
		_, openErr := run(t, "", "request", "open", id, "--class", "decision", "--file", writeBody(t, body), "--to", "ada@example.com")
		if amendErr == nil || openErr == nil || amendErr.Error() != openErr.Error() {
			t.Errorf("body %q: amend refused with %v, open with %v", body, amendErr, openErr)
		}
	}
	if n := countEvents(t, id, item.KindRequestAmended); n != 0 {
		t.Errorf("%d request.amended events after refusals", n)
	}
	if r := requestRow(t, req); r.BodyVersion != 0 || r.Body != optionsBody {
		t.Errorf("the refusals changed the row: %+v", r)
	}
	if out := must(t, "request", "amend", req, "--file", writeBody(t, `{"question":"q2","options":["a"]}`)); out != "amended "+req+": version 1\n" {
		t.Errorf("a valid body printed %q", out)
	}
	loose := openWithBody(t, id, "approval", "free words", "--to", "ada@example.com")
	if out := must(t, "request", "amend", loose, "--file", writeBody(t, "other words")); out != "amended "+loose+": version 1\n" {
		t.Errorf("a class with no answer key printed %q", out)
	}
	if r := requestRow(t, loose); r.Body != "other words" {
		t.Errorf("the class with no answer key stored %q", r.Body)
	}
}

func TestRequestAmendWarnsOnTechnicalDetailAsOpenDoes(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "decision", "title = \"Decision\"\nanswer = \"option\"\n")
	id := createID(t, "story", "create", "--title", "needs a person", "--criteria", "c")
	clean := `{"question":"Ship it?","summary":"Customers wait.","options":[{"id":"a","label":"Ship","cost":"a day"},{"id":"b","label":"Wait","cost":"a week"}]}`
	req := strings.TrimSpace(must(t, "request", "open", id, "--class", "decision", "--file", writeBody(t, clean), "--to", "ada@example.com"))
	dirty := `{"question":"Ship it?","summary":"Customers wait.","options":[{"id":"a","label":"Ship","cost":"see .satelle/requests"},{"id":"b","label":"Wait","cost":"a week"}]}`
	stdout, stderr, err := runSplit(t, "", "request", "amend", req, "--file", writeBody(t, dirty))
	if err != nil {
		t.Fatalf("request amend: %v\n%s", err, stderr)
	}
	if want := "amended " + req + ": version 1\n"; stdout != want {
		t.Errorf("stdout %q, want %q", stdout, want)
	}
	if lines := strings.Split(strings.TrimSpace(stderr), "\n"); len(lines) != 1 || !strings.HasPrefix(lines[0], "warning: option a cost carries a path (.satelle/requests)") {
		t.Errorf("amend with one dirty field gave stderr %q", stderr)
	}
	if _, stderr, err = runSplit(t, "", "request", "amend", req, "--file", writeBody(t, clean)); err != nil || strings.TrimSpace(stderr) != "" {
		t.Errorf("a clean amendment: %v, stderr %q", err, stderr)
	}
}
