package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/item"
)

const (
	riskClass = "title = \"Risky\"\n[accept]\nlow = [\"person\", \"relayed\"]\nmedium = [\"person\", \"relayed\"]\nhigh = [\"person\"]\n"
	riskWide  = "[accept]\nlow = [\"person\", \"relayed\", \"independent\"]\nmedium = [\"person\", \"relayed\"]\nhigh = [\"person\"]\n"
	risk3     = "title = \"Risky\"\n" + riskWide
)

func assessedCount(t *testing.T, id string) int {
	t.Helper()
	return countEvents(t, id, item.KindRequestAssessed)
}

func lastAssessedPayload(t *testing.T, id string) item.RequestAssessed {
	t.Helper()
	evs := chainKinds(t, id)
	last := evs[len(evs)-1]
	if last.Kind != item.KindRequestAssessed {
		t.Fatalf("last event %s, want %s", last.Kind, item.KindRequestAssessed)
	}
	var p item.RequestAssessed
	if err := json.Unmarshal(last.Payload, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func listLine(t *testing.T, req string) string {
	t.Helper()
	for _, l := range strings.Split(must(t, "request", "list"), "\n") {
		if strings.HasPrefix(l, req+" ") {
			return l
		}
	}
	t.Fatalf("no list line for %s", req)
	return ""
}

func jsonRow(t *testing.T, req string) map[string]json.RawMessage {
	t.Helper()
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(must(t, "request", "list", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if string(r["id"]) == `"`+req+`"` {
			return r
		}
	}
	t.Fatalf("no JSON row for %s", req)
	return nil
}

func TestPerRiskRequestOpensHigh(t *testing.T) {
	id := answerSetup(t, map[string]string{"risky": riskClass, "listed": relayClass})
	stdout, stderr, err := runSplit(t, "", "request", "open", id, "--class", "risky", "--file", writeBody(t, optionsBody), "--to", "ada@example.com", "--session", "s-1")
	req := strings.TrimSpace(stdout)
	if err != nil || !strings.HasPrefix(req, "req_") || strings.Contains(req, "\n") || strings.Contains(stderr, "assess") || strings.Contains(stderr, "risk") {
		t.Fatalf("open printed %q, stderr %q: %v", stdout, stderr, err)
	}
	p := openedPayload(t, id, req)
	var byRisk map[string][]string
	if err := json.Unmarshal(p["accept_by_risk"], &byRisk); err != nil || compactJSON(t, p["accept"]) != `["person"]` ||
		strings.Join(byRisk["low"], ",") != "person,relayed" || strings.Join(byRisk["medium"], ",") != "person,relayed" || strings.Join(byRisk["high"], ",") != "person" {
		t.Errorf("request.opened accept %s, accept_by_risk %s: %v", p["accept"], p["accept_by_risk"], err)
	}
	listed := openWithBody(t, id, "listed", optionsBody, "--to", "ada@example.com")
	if raw, ok := openedPayload(t, id, listed)["accept_by_risk"]; ok {
		t.Errorf("a list-form request.opened carries accept_by_risk: %s", raw)
	}
	row := jsonRow(t, req)
	for _, k := range []string{"risk", "risk_reason", "risk_by", "accept_by_risk"} {
		if _, ok := row[k]; ok {
			t.Errorf("an unassessed row carries %s", k)
		}
	}
	if compactJSON(t, row["accept"]) != `["person"]` {
		t.Errorf("accept %s", row["accept"])
	}
	if l := listLine(t, req); !strings.HasSuffix(l, " risk:high") {
		t.Errorf("list line %q", l)
	}
	if l := listLine(t, listed); strings.Contains(l, "risk:") {
		t.Errorf("a list-form line names a risk: %q", l)
	}
	_, err = run(t, "", "request", "relay", req, "--option", "a", "--source", "chat", "--session", "s-2")
	if err == nil || !strings.Contains(err.Error(), "request "+req+" (class risky, risk high) accepts person;") {
		t.Errorf("relay on an unassessed request: %v", err)
	}
	if n := answeredCount(t, id) + assessedCount(t, id); n != 0 {
		t.Errorf("%d events appended", n)
	}
	if _, err := run(t, "", "ledger", "append", id, "--kind", item.KindRequestAssessed, "--payload", `{"request":"`+req+`","risk":"low","by":"person"}`); err == nil {
		t.Error("ledger append wrote request.assessed")
	}
}

func TestRequestRaiseRecordsOnlyHigher(t *testing.T) {
	id := answerSetup(t, map[string]string{"risky": riskClass, "listed": relayClass})
	req := openWithBody(t, id, "risky", optionsBody, "--to", "ada@example.com")
	for _, risk := range []string{"high", "low"} {
		_, err := run(t, "", "request", "raise", req, "--risk", risk, "--reason", "r", "--session", "s-2")
		if err == nil || !strings.Contains(err.Error(), "is at risk high; "+risk+" is not higher") {
			t.Errorf("raise %s on an unassessed request: %v", risk, err)
		}
	}
	if n := assessedCount(t, id); n != 0 {
		t.Fatalf("%d request.assessed appended", n)
	}
	must(t, "request", "rate", req, "--risk", "low", "--reason", "routine")
	out := must(t, "request", "raise", req, "--risk", "medium", "--reason", "touches prod", "--session", "s-2")
	if want := "raised " + req + ": medium (accepts person, relayed)\n"; out != want {
		t.Errorf("raise printed %q, want %q", out, want)
	}
	if p := lastAssessedPayload(t, id); p.By != item.AssessedByRaise || p.Session != "s-2" || p.Risk != "medium" || p.Reason != "touches prod" {
		t.Errorf("request.assessed %+v", p)
	}
	if r := requestRow(t, req); r.Risk != "medium" || r.RiskBy != item.AssessedByRaise || r.RiskReason != "touches prod" {
		t.Errorf("row %+v", r)
	}
	before := assessedCount(t, id)
	for _, risk := range []string{"medium", "low"} {
		_, err := run(t, "", "request", "raise", req, "--risk", risk, "--reason", "r", "--session", "s-2")
		if err == nil || !strings.Contains(err.Error(), "is at risk medium; "+risk+" is not higher") {
			t.Errorf("raise %s at medium: %v", risk, err)
		}
	}
	if n := assessedCount(t, id); n != before {
		t.Errorf("a refused raise appended %d", n-before)
	}
	must(t, "request", "raise", req, "--risk", "high", "--reason", "r", "--session", "s-2")
	if r := requestRow(t, req); r.Risk != "high" || strings.Join(r.Accept, ",") != "person" {
		t.Errorf("raised high: %+v", r)
	}
	checkRiskRefusals(t, id, "raise", "--session", "s-2")
}

func checkRiskRefusals(t *testing.T, id, verb string, extra ...string) {
	t.Helper()
	listed := openWithBody(t, id, "listed", optionsBody, "--to", "ada@example.com")
	gone := openWithBody(t, id, "risky", optionsBody, "--to", "ada@example.com")
	must(t, "request", "withdraw", gone)
	live := openWithBody(t, id, "risky", optionsBody, "--to", "ada@example.com")
	before := assessedCount(t, id)
	for name, c := range map[string]struct {
		req  string
		args []string
		want string
	}{
		"list form":    {listed, []string{"--risk", "high", "--reason", "r"}, "was opened with accept as a list, not per risk"},
		"withdrawn":    {gone, []string{"--risk", "high", "--reason", "r"}, "was withdrawn"},
		"empty reason": {live, []string{"--risk", "high", "--reason", " "}, "--reason is required"},
		"no reason":    {live, []string{"--risk", "high"}, "--reason is required"},
		"unknown risk": {live, []string{"--risk", "severe", "--reason", "r"}, `risk "severe" is not a risk; risks: low, medium, high`},
	} {
		args := append(append([]string{"request", verb, c.req}, c.args...), extra...)
		if _, err := run(t, "", args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %s: %v, want %q", verb, name, err, c.want)
		}
	}
	if n := assessedCount(t, id); n != before {
		t.Errorf("refused %s appended %d", verb, n-before)
	}
}

func TestRequestRateIsThePersonsVerb(t *testing.T) {
	id := answerSetup(t, map[string]string{"risky": riskClass, "listed": relayClass})
	req := openWithBody(t, id, "risky", optionsBody, "--to", "ada@example.com")
	out := must(t, "request", "rate", req, "--risk", "low", "--reason", "routine")
	if want := "rated " + req + ": low (accepts person, relayed)\n"; out != want {
		t.Errorf("rate printed %q, want %q", out, want)
	}
	if p := lastAssessedPayload(t, id); p.By != item.AssessedByPerson || p.Session != "" || p.Risk != "low" || strings.Join(p.Accept, ",") != "person,relayed" {
		t.Errorf("request.assessed %+v", p)
	}
	must(t, "request", "rate", req, "--risk", "high", "--reason", "on reflection")
	if r := requestRow(t, req); r.Risk != "high" || r.RiskBy != item.AssessedByPerson || strings.Join(r.Accept, ",") != "person" {
		t.Errorf("rated high: %+v", r)
	}
	must(t, "request", "rate", req, "--risk", "low", "--reason", "fine after all")
	if r := requestRow(t, req); r.Risk != "low" || strings.Join(r.Accept, ",") != "person,relayed" {
		t.Errorf("the person lowered the risk: %+v", r)
	}
	before := assessedCount(t, id)
	if _, err := run(t, "", "request", "rate", req, "--risk", "high", "--reason", "r", "--session", "s-2"); err == nil || !strings.Contains(err.Error(), "a named session (s-2) is an agent") {
		t.Errorf("rate with a session: %v", err)
	}
	if n := assessedCount(t, id); n != before {
		t.Errorf("a refused rate appended %d", n-before)
	}
	checkRiskRefusals(t, id, "rate")
}

func TestRequestRiskNeedsALogin(t *testing.T) {
	isolate(t)
	must(t, "init")
	declareClass(t, "risky", riskClass)
	id := createID(t, "story", "create", "--title", "x", "--criteria", "c")
	req := openWithBody(t, id, "risky", optionsBody, "--to", "ada@example.com")
	for _, args := range [][]string{
		{"request", "raise", req, "--risk", "high", "--reason", "r", "--session", "s-1"},
		{"request", "rate", req, "--risk", "low", "--reason", "r"},
	} {
		if _, err := run(t, "", args...); err == nil || !strings.Contains(err.Error(), "needs a satelle login") {
			t.Errorf("%v signed out: %v", args, err)
		}
	}
	if n := assessedCount(t, id); n != 0 {
		t.Errorf("%d request.assessed appended", n)
	}
}

func TestPerRiskAnswerRefusalNamesTheRisk(t *testing.T) {
	relayHigh := "title = \"Relay high\"\n[accept]\nlow = [\"person\", \"relayed\"]\nmedium = [\"relayed\"]\nhigh = [\"relayed\"]\n"
	id := answerSetup(t, map[string]string{"risky": risk3, "relayhigh": relayHigh, "listed": relayClass})
	attachReasoning(t, id, "reasoning.md")
	req := openWithBody(t, id, "risky", optionsBody, "--to", "ada@example.com")
	must(t, "request", "rate", req, "--risk", "medium", "--reason", "r")
	indep := []string{"request", "independent", req, "--option", "a", "--reasoning", "reasoning.md", "--session", "s-2"}
	if _, err := run(t, "", indep...); err == nil || !strings.Contains(err.Error(), "request "+req+" (class risky, risk medium) accepts person, relayed;") {
		t.Errorf("independent at medium: %v", err)
	}
	if n := answeredCount(t, id); n != 0 {
		t.Fatalf("%d request.answered appended", n)
	}
	must(t, "request", "rate", req, "--risk", "low", "--reason", "r")
	must(t, indep...)
	if p, _ := answeredPayload(t, id); p.Proof != item.AnswerProofIndependent {
		t.Errorf("independent at low: %+v", p)
	}

	rh := openWithBody(t, id, "relayhigh", optionsBody, "--to", "ada@example.com")
	if _, err := run(t, "", "request", "answer", rh, "--option", "a"); err == nil || !strings.Contains(err.Error(), "(class relayhigh, risk high) accepts relayed;") {
		t.Errorf("the person's answer on an unassessed relay-high request: %v", err)
	}

	stale := openWithBody(t, id, "risky", optionsBody, "--to", "ada@example.com")
	declareClass(t, "risky", "title = \"Risky\"\n[accept]\nlow = [\"person\", \"relayed\", \"independent\"]\nmedium = [\"person\", \"relayed\", \"independent\"]\nhigh = [\"person\", \"relayed\", \"independent\"]\n")
	must(t, "request", "rate", stale, "--risk", "medium", "--reason", "r")
	if p := lastAssessedPayload(t, id); strings.Join(p.Accept, ",") != "person,relayed" {
		t.Errorf("rate read the changed class file: accept %v", p.Accept)
	}
	staleIndep := []string{"request", "independent", stale, "--option", "a", "--reasoning", "reasoning.md", "--session", "s-2"}
	if _, err := run(t, "", staleIndep...); err == nil || !strings.Contains(err.Error(), "(class risky, risk medium) accepts person, relayed;") {
		t.Errorf("independent after the class file changed: %v", err)
	}

	listed := openWithBody(t, id, "listed", optionsBody, "--to", "ada@example.com")
	_, err := run(t, "", "request", "independent", listed, "--option", "a", "--reasoning", "reasoning.md", "--session", "s-2")
	if err == nil || !strings.Contains(err.Error(), "request "+listed+" (class listed) accepts person, relayed;") || strings.Contains(err.Error(), "risk") {
		t.Errorf("a list-form refusal: %v", err)
	}
}

type riskJudge struct{ text string }

func (j riskJudge) Dispatch(context.Context, agent.Role, agent.Request) (agent.Result, error) {
	return agent.Result{Text: j.text, Model: "m-judge"}, nil
}

func TestRequestListShowsTheGatesRisk(t *testing.T) {
	isolate(t)
	must(t, "init")
	signInAs(t, "ada@example.com", "Ada")
	for path, body := range map[string]string{
		filepath.Join(".satelle", "agents.toml"):              "[agents.judge]\ncommand = \"claude\"\nmodel = \"m-judge\"\ntools = [\"Read\"]\n",
		filepath.Join(".satelle", "skills", "assess-risk.md"): "Assess the request's risk.\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	declareClass(t, "gated", "title = \"Gated\"\n"+riskWide+"[assess]\nskill = \"assess-risk\"\nagent = \"judge\"\n")
	id := createID(t, "story", "create", "--title", "x", "--criteria", "c")
	k, _, err := openKernel()
	if err != nil {
		t.Fatal(err)
	}
	k.Dispatcher = riskJudge{`{"verdict":"accept","notes":"routine","class":"low"}`}
	r, a, err := k.OpenRequestAssessed(context.Background(), id, "gated", optionsBody, []string{"ada@example.com"}, "", "s-1", "me")
	k.Close()
	if err != nil || !a.Recorded {
		t.Fatalf("open: %+v %v", a, err)
	}
	row := jsonRow(t, r.ID)
	for k, want := range map[string]string{"risk": `"low"`, "risk_reason": `"routine"`, "risk_by": `"gate"`, "accept": `["person","relayed","independent"]`} {
		if got := compactJSON(t, row[k]); got != want {
			t.Errorf("%s = %s, want %s", k, got, want)
		}
	}
	if _, ok := row["accept_by_risk"]; ok {
		t.Error("the row carries accept_by_risk")
	}
	if l := listLine(t, r.ID); !strings.HasSuffix(l, " risk:low") {
		t.Errorf("list line %q", l)
	}
	if out := must(t, "request", "relay", r.ID, "--option", "a", "--source", "chat", "--session", "s-2"); !strings.HasPrefix(out, "relayed ") {
		t.Errorf("relay at low: %q", out)
	}
	if l := listLine(t, r.ID); !strings.HasSuffix(l, " relayed chat risk:low") {
		t.Errorf("answered list line %q", l)
	}
}
