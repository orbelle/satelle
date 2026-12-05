package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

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
		{item.KindRequestNoted, `{"request":"` + req + `","body":"forged"}`},
		{item.KindRequestAmended, `{"request":"` + req + `","body":"forged","version":1}`},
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
		for _, k := range []string{"id", "item", "item_title", "class", "class_title", "addressee", "state", "status", "body", "opened_at", "opened_by", "opened_origin", "opened_event", "seat", "notes"} {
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

func TestRequestListJSONCarriesClassTitle(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "decision", "title = \"Decision: a choice\"\n")
	id := createID(t, "story", "create", "--title", "x", "--criteria", "c")
	req := openRequest(t, id, "decision", "--to", "ada@example.com")
	if rows := listRequests(t); len(rows) != 1 || rows[0].ClassTitle != "Decision: a choice" {
		t.Fatalf("request list --json = %+v, want class_title Decision: a choice", rows)
	}
	var d item.RequestDetail
	if err := json.Unmarshal([]byte(must(t, "request", "get", req, "--json")), &d); err != nil {
		t.Fatal(err)
	}
	if d.ClassTitle != "Decision: a choice" {
		t.Errorf("request get --json class_title = %q, want Decision: a choice", d.ClassTitle)
	}
	if out := must(t, "request", "get", req); !strings.Contains(out, "class: decision (Decision: a choice)\n") {
		t.Errorf("request get lacks the class with its title:\n%s", out)
	}
	if err := os.Remove(filepath.Join(".satelle", "requests", "decision.toml")); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(must(t, "request", "list", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || string(rows[0]["class_title"]) != `""` {
		t.Errorf("undeclared class: rows %v, want class_title empty", rows)
	}
	if !strings.Contains(must(t, "help", "requests"), "class_title") {
		t.Error("help requests does not document class_title")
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
	for _, want := range []string{"Classes", "request open", "request withdraw", "request list", "Writing a request", "Lifecycle"} {
		if !strings.Contains(out, want) {
			t.Errorf("help requests lacks %q", want)
		}
	}
	if !strings.Contains(must(t, "help"), "requests") {
		t.Error("satelle help does not list the requests topic")
	}
}

func TestRequestOpenHelpPointsToBodyFormat(t *testing.T) {
	isolate(t)
	out := must(t, "request", "open", "--help")
	for _, want := range []string{"satelle help requests", "JSON"} {
		if !strings.Contains(out, want) {
			t.Errorf("request open --help lacks %q:\n%s", want, out)
		}
	}
}

func TestRequestNoteAppendsAndLeavesOpen(t *testing.T) {
	isolate(t)
	must(t, "init")
	signInWithPrincipal(t, "ada@example.com", "Ada", "usr_1")
	declareClass(t, "decision", "title = \"Decision\"\n")
	id := createID(t, "story", "create", "--title", "x", "--criteria", "c")
	status := storyStatus(t, id)
	req := openRequest(t, id, "decision", "--to", "bob@example.com")
	if out := must(t, "request", "note", req, "--body", "which store?", "--session", "s3"); strings.TrimSpace(out) != req+" noted" {
		t.Errorf("note printed %q", out)
	}
	evs := chainKinds(t, id)
	last := evs[len(evs)-1]
	var p struct {
		Request, Body, Session string
		Origin                 struct{ Identity, Machine, Worktree string }
	}
	if err := json.Unmarshal(last.Payload, &p); err != nil || last.Kind != item.KindRequestNoted {
		t.Fatalf("last event %s %s", last.Kind, last.Payload)
	}
	if p.Request != req || p.Body != "which store?" || p.Session != "s3" || p.Origin.Identity != "ada@example.com" || p.Origin.Machine == "" || p.Origin.Worktree == "" {
		t.Errorf("request.noted payload %s", last.Payload)
	}
	if rows := listRequests(t, "--open"); len(rows) != 1 || rows[0].ID != req || rows[0].Status != item.RequestStatusOpen {
		t.Errorf("after a note: %+v", rows)
	}
	if got := storyStatus(t, id); got != status {
		t.Errorf("a note moved the story from %s to %s", status, got)
	}
	n := len(evs)
	if _, err := run(t, "", "request", "note", req, "--body", " "); err == nil || !strings.Contains(err.Error(), "--body") {
		t.Errorf("an empty body: %v", err)
	}
	if _, err := run(t, "", "request", "note", "req_00000000", "--body", "x"); err == nil || !strings.Contains(err.Error(), "req_00000000") {
		t.Errorf("an unknown request: %v", err)
	}
	if got := len(chainKinds(t, id)); got != n {
		t.Errorf("refused notes appended: %d -> %d", n, got)
	}
	must(t, "request", "withdraw", req)
	n = len(chainKinds(t, id))
	if _, err := run(t, "", "request", "note", req, "--body", "late"); err == nil || !strings.Contains(err.Error(), "withdrawn") {
		t.Errorf("a note on a withdrawn request: %v", err)
	}
	if got := len(chainKinds(t, id)); got != n {
		t.Errorf("a refused note appended: %d -> %d", n, got)
	}
}

func TestRequestGetPrintsTheRequestAndItsNotesInOrder(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "decision", "title = \"Decision\"\n")
	id := createID(t, "story", "create", "--title", "needs a person", "--criteria", "c")
	signInWithPrincipal(t, "ada@example.com", "Ada", "usr_1")
	req := openRequest(t, id, "decision", "--to", "bob@example.com")
	must(t, "request", "note", req, "--body", "first thought")
	signInWithPrincipal(t, "bob@example.com", "Bob", "usr_2")
	must(t, "request", "note", req, "--body", "second thought")
	out := must(t, "request", "get", req)
	for _, want := range []string{req, id, "decision", "bob@example.com", "open", "a body", "notes: 2", "ada@example.com"} {
		if !strings.Contains(out, want) {
			t.Errorf("request get lacks %q:\n%s", want, out)
		}
	}
	if i, j := strings.Index(out, "first thought"), strings.Index(out, "second thought"); i < 0 || j < 0 || i > j {
		t.Errorf("notes out of order:\n%s", out)
	}
	var d item.RequestDetail
	if err := json.Unmarshal([]byte(must(t, "request", "get", req, "--json")), &d); err != nil {
		t.Fatal(err)
	}
	if d.ID != req || d.Item != id || d.Class != "decision" || d.Status != item.RequestStatusOpen || d.Body != "a body\n" || !d.Addressee.Names("bob@example.com") {
		t.Errorf("request get --json = %+v", d.Request)
	}
	if len(d.Notes) != 2 || d.Notes[0].Body != "first thought" || d.Notes[0].By != "ada@example.com" || d.Notes[1].Body != "second thought" ||
		d.Notes[1].By != "bob@example.com" || d.Notes[0].At.IsZero() || d.Notes[0].Event == "" {
		t.Errorf("notes = %+v", d.Notes)
	}
}

func TestRequestGetRefusesAnUnknownID(t *testing.T) {
	isolate(t)
	must(t, "init")
	for _, args := range [][]string{{"request", "get", "req_00000000"}, {"request", "get", "req_00000000", "--json"}} {
		out, err := run(t, "", args...)
		if err == nil || !strings.Contains(err.Error(), "req_00000000") {
			t.Errorf("%v: %v", args, err)
		}
		if strings.Contains(out, "{") {
			t.Errorf("%v printed %q", args, out)
		}
	}
}

func TestRequestListJSONCarriesNoteFields(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "decision", "title = \"Decision\"\n")
	a := createID(t, "story", "create", "--title", "a", "--criteria", "c")
	b := createID(t, "story", "create", "--title", "b", "--criteria", "c")
	signInWithPrincipal(t, "ada@example.com", "Ada", "usr_1")
	r1 := openRequest(t, a, "decision", "--to", "bob@example.com")
	r2 := openRequest(t, b, "decision", "--to", "bob@example.com")
	must(t, "request", "note", r1, "--body", "one")
	signInWithPrincipal(t, "bob@example.com", "Bob", "usr_2")
	must(t, "request", "note", r1, "--body", "two")
	evs := chainKinds(t, a)
	lastAt := evs[len(evs)-1].At
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(must(t, "request", "list", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	byID := map[string]map[string]json.RawMessage{}
	for _, m := range rows {
		var id string
		_ = json.Unmarshal(m["id"], &id)
		byID[id] = m
	}
	noted, bare := byID[r1], byID[r2]
	var by string
	var at time.Time
	_ = json.Unmarshal(noted["last_note_by"], &by)
	_ = json.Unmarshal(noted["last_note_at"], &at)
	if string(noted["notes"]) != "2" || by != "bob@example.com" || !at.Equal(lastAt) {
		t.Errorf("noted row notes=%s last_note_by=%q last_note_at=%v, want 2 bob %v", noted["notes"], by, at, lastAt)
	}
	if string(bare["notes"]) != "0" {
		t.Errorf("bare row notes=%s", bare["notes"])
	}
	for _, k := range []string{"last_note_by", "last_note_at"} {
		if _, ok := bare[k]; ok {
			t.Errorf("a row with no notes carries %s", k)
		}
	}
}

func openedBody(t *testing.T, id string) string {
	t.Helper()
	evs := chainKinds(t, id)
	last := evs[len(evs)-1]
	if last.Kind != item.KindRequestOpened {
		t.Fatalf("last event %s, want request.opened", last.Kind)
	}
	var p struct{ Body string }
	if err := json.Unmarshal(last.Payload, &p); err != nil {
		t.Fatal(err)
	}
	return p.Body
}

func assertOpensAsGiven(t *testing.T, id, class, body string) {
	t.Helper()
	out := must(t, "request", "open", id, "--class", class, "--file", writeBody(t, body), "--to", "ada@example.com")
	if req := strings.TrimSpace(out); !strings.HasPrefix(req, "req_") || strings.Contains(req, "\n") {
		t.Fatalf("request open (%s) printed %q, want one req_ id", class, out)
	}
	if got := openedBody(t, id); got != body {
		t.Errorf("class %s stored body %q, want %q as given", class, got, body)
	}
}

func TestRequestOpenRefusesABodyAnOptionClassCannotRender(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "decision", "title = \"Decision\"\nanswer = \"option\"\n")
	id := createID(t, "story", "create", "--title", "needs a person", "--criteria", "c")
	before := len(chainKinds(t, id))
	for _, c := range []struct {
		body      string
		want, not []string
	}{
		{"Which store?\n\n- a\n- b\n", []string{"not JSON", "question", "options"}, nil},
		{`{"options":["a"]}`, []string{"missing: question"}, []string{"missing: question, options"}},
		{`{"question":7,"options":["a"]}`, []string{"missing: question"}, []string{"missing: question, options"}},
		{`{"question":"q"}`, []string{"missing: options"}, []string{"missing: question"}},
		{`{"question":"q","options":[]}`, []string{"missing: options"}, []string{"missing: question"}},
		{`["a"]`, []string{"missing: question, options"}, []string{"not JSON"}},
	} {
		out, err := run(t, "", "request", "open", id, "--class", "decision", "--file", writeBody(t, c.body), "--to", "ada@example.com")
		if err == nil {
			t.Errorf("body %q opened (%q), want a refusal", c.body, out)
			continue
		}
		for _, w := range append(c.want, `answer = "option"`) {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("body %q refused with %q, lacking %q", c.body, err, w)
			}
		}
		for _, n := range c.not {
			if strings.Contains(err.Error(), n) {
				t.Errorf("body %q refused with %q, naming %q", c.body, err, n)
			}
		}
	}
	if n := countEvents(t, id, item.KindRequestOpened); n != 0 {
		t.Errorf("%d request.opened events after refusals, want 0", n)
	}
	if after := len(chainKinds(t, id)); after != before {
		t.Errorf("the refusals grew the chain from %d to %d events", before, after)
	}
	assertOpensAsGiven(t, id, "decision", optionsBody+"\n")
	assertOpensAsGiven(t, id, "decision", `{"question":"q","options":["a"]}`)
}

func TestRequestOpenStoresAnyBodyForAClassWithNoAnswerKey(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "approval", "title = \"Approval\"\n")
	declareClass(t, "note", "title = \"Note\"\nanswer = \"text\"\n")
	id := createID(t, "story", "create", "--title", "needs a person", "--criteria", "c")
	assertOpensAsGiven(t, id, "approval", "Approve the deploy?\n\n- details\n")
	assertOpensAsGiven(t, id, "approval", `{"question":"approve?"}`)
	assertOpensAsGiven(t, id, "note", "# Notes\n\nWhat changed?\n")
}

func TestRequestOpenHelpStatesTheOptionBodyContract(t *testing.T) {
	isolate(t)
	help := must(t, "request", "open", "--help")
	for _, w := range []string{`answer = "option"`, "JSON body", "question", "at least one option", "any other class stores its body as given"} {
		if !strings.Contains(help, w) {
			t.Errorf("request open --help lacks %q:\n%s", w, help)
		}
	}
	topic := must(t, "help", "requests")
	for _, w := range []string{`answer = "option"`, "JSON body", "`question`", "at least one option", "stores its", "body as given", "whose requests are a choice", "declares `answer = \"option\"` to get the refusal"} {
		if !strings.Contains(topic, w) {
			t.Errorf("satelle help requests lacks %q", w)
		}
	}
}

func TestRequestOpenWarnsOnTechnicalDetailInOperatorFields(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "decision", "title = \"Decision\"\nanswer = \"option\"\n")
	id := createID(t, "story", "create", "--title", "needs a person", "--criteria", "c")
	bt := "`"
	dirty := `{"question":"Should ` + bt + `Export` + bt + ` skip archived items?","summary":"It lives in internal/kernel/request.go.","details":"plain","options":[{"id":"a","label":"Ship sto_8c5a7bd0","cost":"a week"},{"id":"b","label":"Wait","cost":"blocks req_0123abcd"}]}`
	stdout, stderr, err := runSplit(t, "", "request", "open", id, "--class", "decision", "--file", writeBody(t, dirty), "--to", "ada@example.com")
	if err != nil {
		t.Fatalf("request open: %v\n%s", err, stderr)
	}
	if req := strings.TrimSpace(stdout); !strings.HasPrefix(req, "req_") || strings.Contains(req, "\n") {
		t.Fatalf("stdout %q, want one req_ id", stdout)
	}
	if n := countEvents(t, id, item.KindRequestOpened); n != 1 {
		t.Fatalf("%d request.opened events, want 1", n)
	}
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	fields := []string{"question", "summary", "option a label", "option b cost"}
	if len(lines) != len(fields) {
		t.Fatalf("stderr has %d lines, want %d:\n%s", len(lines), len(fields), stderr)
	}
	for i, f := range fields {
		if !strings.HasPrefix(lines[i], "warning: "+f+" carries ") || !strings.Contains(lines[i], "satelle help request-writing") {
			t.Errorf("warning line %d = %q, want it to name %s and point to satelle help request-writing", i, lines[i], f)
		}
	}

	one := `{"question":"Ship it?","summary":"Customers wait.","options":[{"id":"a","label":"Ship","cost":"see .satelle/requests"},{"id":"b","label":"Wait","cost":"a week"}]}`
	_, stderr, err = runSplit(t, "", "request", "open", id, "--class", "decision", "--file", writeBody(t, one), "--to", "ada@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(stderr), "\n"); len(lines) != 1 || !strings.HasPrefix(lines[0], "warning: option a cost carries a path (.satelle/requests)") {
		t.Errorf("one dirty field gave stderr %q", stderr)
	}
}

func TestRequestOpenWarnsNothingForTechnicalDetailOnlyInDetails(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "decision", "title = \"Decision\"\nanswer = \"option\"\n")
	id := createID(t, "story", "create", "--title", "needs a person", "--criteria", "c")
	bt := "`"
	body := `{"question":"Should archived items ship in the export?","summary":"Customers asked for them.","details":"` + bt + `Export` + bt + ` in internal/kernel/request.go, sto_8c5a7bd0 and req_0123abcd","options":[{"id":"a","label":"Ship them","cost":"the file grows by a third"},{"id":"b","label":"Leave them out","cost":"customers must ask"}]}`
	stdout, stderr, err := runSplit(t, "", "request", "open", id, "--class", "decision", "--file", writeBody(t, body), "--to", "ada@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(strings.TrimSpace(stdout), "req_") {
		t.Errorf("stdout %q, want a req_ id", stdout)
	}
	if stderr != "" {
		t.Errorf("technical text only in details warned: %q", stderr)
	}
}

func TestHelpRequestWritingStatesBothTests(t *testing.T) {
	isolate(t)
	out := must(t, "help", "request-writing")
	for _, w := range []string{"## Does it need raising?", "## Is it plain to choose?"} {
		if !strings.Contains(out, w) {
			t.Errorf("satelle help request-writing lacks %q", w)
		}
	}
}

func openedPayload(t *testing.T, id, req string) map[string]json.RawMessage {
	t.Helper()
	for _, e := range chainKinds(t, id) {
		if e.Kind != item.KindRequestOpened {
			continue
		}
		var p map[string]json.RawMessage
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			t.Fatal(err)
		}
		if string(p["request"]) == strconv.Quote(req) {
			return p
		}
	}
	t.Fatalf("no request.opened for %s on %s", req, id)
	return nil
}

func stampedMembers(t *testing.T, p map[string]json.RawMessage) []string {
	t.Helper()
	var m []string
	if err := json.Unmarshal(p["role_members"], &m); err != nil {
		t.Fatalf("role_members %s: %v", p["role_members"], err)
	}
	return m
}

func TestRequestOpenStampsTheClassOnOpened(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "decision", "title = \"Decision: a choice\"\nanswer = \"text\"\n[roles]\nops = [\"Ada@Example.com\", \"bob@example.com\"]\n")
	declareClass(t, "plain", "title = \"Plain\"\n[roles]\nops = [\"ada@example.com\"]\n")
	id := createID(t, "story", "create", "--title", "x", "--criteria", "c")

	p := openedPayload(t, id, openRequest(t, id, "decision", "--role", "ops"))
	if got := stampedMembers(t, p); !slices.Equal(got, []string{"Ada@Example.com", "bob@example.com"}) {
		t.Errorf("role request role_members = %q, want the members as the class file writes them", got)
	}
	if got := string(p["class_title"]); got != `"Decision: a choice"` {
		t.Errorf("role request class_title = %s", got)
	}
	if got := string(p["answer"]); got != `"text"` {
		t.Errorf("role request answer = %s, want text", got)
	}

	p = openedPayload(t, id, openRequest(t, id, "plain", "--role", "ops"))
	if got := string(p["answer"]); got != `"option"` {
		t.Errorf("a class with no answer key stamps answer = %s, want option", got)
	}

	p = openedPayload(t, id, openRequest(t, id, "decision", "--to", "ada@example.com"))
	if _, ok := p["role_members"]; ok {
		t.Errorf("an identity request carries role_members: %s", p["role_members"])
	}
	if string(p["class_title"]) != `"Decision: a choice"` || string(p["answer"]) != `"text"` {
		t.Errorf("identity request class_title = %s, answer = %s", p["class_title"], p["answer"])
	}
}

func TestRequestOpenedKeepsRoleMembersAtOpen(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "c", "title = \"C\"\n[roles]\nops = [\"ada@example.com\"]\n")
	id := createID(t, "story", "create", "--title", "x", "--criteria", "c")
	req := openRequest(t, id, "c", "--role", "ops")
	declareClass(t, "c", "title = \"C2\"\n[roles]\nops = [\"bob@example.com\"]\n")

	p := openedPayload(t, id, req)
	if got := stampedMembers(t, p); !slices.Equal(got, []string{"ada@example.com"}) {
		t.Errorf("after the class file changed, role_members = %q, want the members at open", got)
	}
	if got := string(p["class_title"]); got != `"C"` {
		t.Errorf("after the class file changed, class_title = %s, want the title at open", got)
	}

	signInWithPrincipal(t, "bob@example.com", "Bob", "usr_2")
	if got := requestIDs(listRequests(t, "--mine")); !slices.Equal(got, []string{req}) {
		t.Errorf("request list --mine as bob = %v, want %s: members are read from the class file at list time", got, req)
	}

	var rows []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(must(t, "request", "list", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	var detail map[string]json.RawMessage
	if err := json.Unmarshal([]byte(must(t, "request", "get", req, "--json")), &detail); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("request list --json has %d rows, want 1", len(rows))
	}
	for name, row := range map[string]map[string]json.RawMessage{"request list --json": rows[0], "request get --json": detail} {
		for _, key := range []string{"role_members", "answer"} {
			if _, ok := row[key]; ok {
				t.Errorf("%s carries %s", name, key)
			}
		}
		if got := string(row["class_title"]); got != `"C2"` {
			t.Errorf("%s class_title = %s, want C2 from the loaded class", name, got)
		}
	}
}
