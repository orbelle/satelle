package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
)

func declareClass(t *testing.T, name, body string) {
	t.Helper()
	dir := filepath.Join(".satelle", "requests")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeBody(t *testing.T, body string) string {
	t.Helper()
	if err := os.WriteFile("body.md", []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return "body.md"
}

func openRequest(t *testing.T, id, class string, addressee ...string) string {
	t.Helper()
	args := append([]string{"request", "open", id, "--class", class, "--file", writeBody(t, "a body\n")}, addressee...)
	return strings.TrimSpace(must(t, args...))
}

func listRequests(t *testing.T, args ...string) []item.Request {
	t.Helper()
	var rows []item.Request
	if err := json.Unmarshal([]byte(must(t, append([]string{"request", "list", "--json"}, args...)...)), &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func requestIDs(rows []item.Request) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.ID)
	}
	slices.Sort(out)
	return out
}

func storyStatus(t *testing.T, id string) string {
	t.Helper()
	var it item.Item
	if err := json.Unmarshal([]byte(must(t, "story", "get", id, "--json")), &it); err != nil {
		t.Fatal(err)
	}
	return it.Status
}

func TestRequestOpenAppendsAnOpenedEvent(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "decision", "title = \"Decision\"\n[roles]\nops = [\"ada@example.com\"]\n")
	id := createID(t, "story", "create", "--title", "needs a person", "--criteria", "c")
	status := storyStatus(t, id)
	body := "Which store?\n\n- a\n- b\n"
	writeBody(t, body)
	out := must(t, "request", "open", id, "--class", "decision", "--file", "body.md", "--to", "ada@example.com", "--session", "s1")
	req := strings.TrimSpace(out)
	if !strings.HasPrefix(req, "req_") || strings.Contains(req, "\n") {
		t.Fatalf("request open printed %q, want one req_ id", out)
	}
	evs := chainKinds(t, id)
	last := evs[len(evs)-1]
	if last.Kind != item.KindRequestOpened {
		t.Fatalf("last event %s, want request.opened", last.Kind)
	}
	var p struct {
		Request, Class, Body, State, Session string
		Addressee                            json.RawMessage
	}
	if err := json.Unmarshal(last.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.Request != req || p.Class != "decision" || p.Body != body || compactJSON(t, p.Addressee) != `["ada@example.com"]` || p.State != status || p.Session != "s1" {
		t.Errorf("request.opened payload %s", last.Payload)
	}
	if got := storyStatus(t, id); got != status {
		t.Errorf("opening a request moved the story from %s to %s", status, got)
	}
	second := openRequest(t, id, "decision", "--role", "ops")
	rows := listRequests(t, "--open")
	if !slices.Equal(requestIDs(rows), requestIDs([]item.Request{{ID: req}, {ID: second}})) {
		t.Fatalf("two open requests on one item: %+v", rows)
	}
	for _, r := range rows {
		if r.ID == second && r.Addressee.Role() != "ops" {
			t.Errorf("the role request's addressee is %v", r.Addressee)
		}
	}
}

func TestLedgerAppendRefusesRequestKinds(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "decision", "title = \"Decision\"\n")
	id := createID(t, "story", "create", "--title", "guarded", "--criteria", "c")
	req := openRequest(t, id, "decision", "--to", "ada@example.com")
	before := len(chainKinds(t, id))
	for _, c := range []struct{ kind, payload string }{
		{item.KindRequestOpened, `{"request":"` + req + `","class":"decision","body":"forged","addressee":["eve@example.com"]}`},
		{item.KindRequestOpened, `{"request":"req_forged","class":"undeclared","body":"x","addressee":["eve@example.com"]}`},
		{item.KindRequestWithdrawn, `{"request":"` + req + `"}`},
	} {
		if _, err := run(t, "", "ledger", "append", id, "--kind", c.kind, "--payload", c.payload); err == nil || !strings.Contains(err.Error(), "written only by satelle's own verbs") {
			t.Errorf("ledger append --kind %s %s: %v", c.kind, c.payload, err)
		}
	}
	if after := len(chainKinds(t, id)); after != before {
		t.Errorf("the chain grew from %d to %d events", before, after)
	}
	rows := listRequests(t)
	if len(rows) != 1 || rows[0].ID != req || !rows[0].Open() || rows[0].Body != "a body\n" || !rows[0].Addressee.Names("ada@example.com") {
		t.Errorf("the register changed: %+v", rows)
	}
}

func TestRequestOpenRefusesAnUndeclaredClass(t *testing.T) {
	isolate(t)
	must(t, "init")
	id := createID(t, "story", "create", "--title", "x", "--criteria", "c")
	_, err := run(t, "", "request", "open", id, "--class", "nope", "--file", writeBody(t, "b"), "--to", "a@example.com")
	if err == nil || !strings.Contains(err.Error(), "no class is declared") {
		t.Errorf("with no class declared: %v", err)
	}
	declareClass(t, "decision", "title = \"Decision\"\n")
	declareClass(t, "approval", "title = \"Approval\"\n")
	_, err = run(t, "", "request", "open", id, "--class", "nope", "--file", "body.md", "--to", "a@example.com")
	if err == nil || !strings.Contains(err.Error(), `"nope"`) || !strings.Contains(err.Error(), "decision") || !strings.Contains(err.Error(), "approval") {
		t.Errorf("an undeclared class: %v, want it and the declared classes named", err)
	}
	if n := countEvents(t, id, item.KindRequestOpened); n != 0 {
		t.Errorf("%d request.opened events after refusals", n)
	}
}

func TestRequestWithdrawAppendsAndLeavesOpen(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "decision", "title = \"Decision\"\n")
	id := createID(t, "story", "create", "--title", "x", "--criteria", "c")
	req := openRequest(t, id, "decision", "--to", "a@example.com")
	if out := must(t, "request", "withdraw", req, "--session", "s2"); strings.TrimSpace(out) != req+" withdrawn" {
		t.Errorf("withdraw printed %q", out)
	}
	evs := chainKinds(t, id)
	last := evs[len(evs)-1]
	var p item.RequestWithdrawn
	if err := json.Unmarshal(last.Payload, &p); err != nil || last.Kind != item.KindRequestWithdrawn || p.Request != req || p.Session != "s2" {
		t.Fatalf("last event %s %s", last.Kind, last.Payload)
	}
	if rows := listRequests(t, "--open"); len(rows) != 0 {
		t.Errorf("a withdrawn request lists as open: %+v", rows)
	}
	rows := listRequests(t)
	if len(rows) != 1 || rows[0].Status != item.RequestStatusWithdrawn || rows[0].WithdrawnAt == nil {
		t.Errorf("list: %+v", rows)
	}
	n := len(evs)
	if _, err := run(t, "", "request", "withdraw", req); err == nil || !strings.Contains(err.Error(), "was withdrawn at") {
		t.Errorf("a second withdraw: %v", err)
	}
	if _, err := run(t, "", "request", "withdraw", "req_00000000"); err == nil || !strings.Contains(err.Error(), "no request") {
		t.Errorf("an unknown request: %v", err)
	}
	if got := len(chainKinds(t, id)); got != n {
		t.Errorf("refused withdrawals appended: %d -> %d", n, got)
	}
}

func TestRequestListJSONCarriesTheContract(t *testing.T) {
	isolate(t)
	must(t, "init")
	signInWithPrincipal(t, "ada@example.com", "Ada", "usr_1")
	declareClass(t, "decision", "title = \"Decision\"\n")
	seated := createID(t, "story", "create", "--title", "seated one", "--criteria", "c")
	unseated := createID(t, "story", "create", "--title", "unseated one", "--criteria", "c")
	must(t, "story", "seat", seated, "--session", "s-1")
	r1 := openRequest(t, seated, "decision", "--to", "bob@example.com")
	r2 := openRequest(t, unseated, "decision", "--to", "bob@example.com")
	must(t, "request", "withdraw", r2)
	var seatMachine, openedEvent string
	for _, e := range chainKinds(t, seated) {
		switch e.Kind {
		case item.KindSeatBound:
			var s item.Seat
			_ = json.Unmarshal(e.Payload, &s)
			seatMachine = s.Machine
		case item.KindRequestOpened:
			openedEvent = e.ID
		}
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(must(t, "request", "list", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows %d, want 2", len(rows))
	}
	str := func(m map[string]json.RawMessage, k string) string {
		var s string
		_ = json.Unmarshal(m[k], &s)
		return s
	}
	byID := map[string]map[string]json.RawMessage{}
	for _, m := range rows {
		for _, k := range []string{"id", "item", "item_title", "class", "addressee", "state", "status", "body", "opened_at", "opened_by", "opened_origin", "opened_event", "seat"} {
			if _, ok := m[k]; !ok {
				t.Errorf("row %s lacks %s", m["id"], k)
			}
		}
		byID[str(m, "id")] = m
	}
	open, gone := byID[r1], byID[r2]
	if str(open, "item") != seated || str(open, "item_title") != "seated one" || str(open, "class") != "decision" || str(open, "status") != "open" ||
		str(open, "opened_by") != "ada@example.com" || str(open, "opened_event") != openedEvent || compactJSON(t, open["addressee"]) != `["bob@example.com"]` {
		t.Errorf("open row %v", open)
	}
	var origin map[string]json.RawMessage
	_ = json.Unmarshal(open["opened_origin"], &origin)
	if _, ok := origin["harness"]; !ok {
		t.Errorf("opened_origin lacks harness: %s", open["opened_origin"])
	}
	if _, ok := origin["session"]; !ok {
		t.Errorf("opened_origin lacks session: %s", open["opened_origin"])
	}
	var seat item.RequestSeat
	if err := json.Unmarshal(open["seat"], &seat); err != nil || seat.Session != "s-1" || seat.Machine == "" || seat.Machine != seatMachine {
		t.Errorf("seat %s, want session s-1 on machine %q", open["seat"], seatMachine)
	}
	if string(gone["seat"]) != "null" {
		t.Errorf("the unseated item's seat is %s, want null", gone["seat"])
	}
	if _, ok := open["withdrawn_at"]; ok {
		t.Error("an open row carries withdrawn_at")
	}
	if _, ok := open["withdrawn_by"]; ok {
		t.Error("an open row carries withdrawn_by")
	}
	if str(gone, "status") != "withdrawn" || str(gone, "withdrawn_at") == "" || str(gone, "withdrawn_by") != "ada@example.com" {
		t.Errorf("withdrawn row %v", gone)
	}
}

func TestRequestListOpenClassMine(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "c", "title = \"C\"\n[roles]\nops = [\"Ada@Example.com\"]\n")
	declareClass(t, "d", "title = \"D\"\n")
	id := createID(t, "story", "create", "--title", "x", "--criteria", "c")
	if _, err := run(t, "", "request", "list", "--mine"); err == nil || !strings.Contains(err.Error(), "satelle login") {
		t.Errorf("--mine signed out: %v", err)
	}
	signInWithPrincipal(t, "ada@example.com", "Ada", "usr_1")
	r1 := openRequest(t, id, "c", "--to", "ada@example.com")
	openRequest(t, id, "c", "--to", "bob@example.com")
	openRequest(t, id, "d", "--to", "ada@example.com")
	r4 := openRequest(t, id, "c", "--role", "ops")
	r5 := openRequest(t, id, "c", "--to", "ada@example.com")
	must(t, "request", "withdraw", r5)
	got := requestIDs(listRequests(t, "--open", "--class", "c", "--mine"))
	if want := requestIDs([]item.Request{{ID: r1}, {ID: r4}}); !slices.Equal(got, want) {
		t.Errorf("--open --class c --mine = %v, want %v", got, want)
	}
	if n := len(listRequests(t)); n != 5 {
		t.Errorf("unfiltered list has %d rows, want 5", n)
	}
	if out := must(t, "request", "list", "--open", "--class", "d"); !strings.Contains(out, " open d "+id+" ada@example.com") {
		t.Errorf("text list: %q", out)
	}
}

func TestRequestOpenRefusesARoleTheClassDoesNotDeclare(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "c", "title = \"C\"\n[roles]\nops = [\"a@example.com\"]\n")
	id := createID(t, "story", "create", "--title", "x", "--criteria", "c")
	for _, args := range [][]string{{"--role", "nope"}, {"--role", "ops", "--to", "a@example.com"}, {}} {
		full := append([]string{"request", "open", id, "--class", "c", "--file", writeBody(t, "b")}, args...)
		if _, err := run(t, "", full...); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
	if n := countEvents(t, id, item.KindRequestOpened); n != 0 {
		t.Errorf("%d request.opened events after refusals", n)
	}
}

func TestHelpRequests(t *testing.T) {
	isolate(t)
	out := must(t, "help", "requests")
	for _, want := range []string{"Classes", "request open", "request withdraw", "request list"} {
		if !strings.Contains(out, want) {
			t.Errorf("help requests lacks %q", want)
		}
	}
	if !strings.Contains(must(t, "help"), "requests") {
		t.Error("satelle help does not list the requests topic")
	}
}
