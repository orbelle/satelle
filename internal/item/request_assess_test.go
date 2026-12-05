package item

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/ledger"
)

var assessAt = time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)

func assessEvent(t *testing.T, n int, kind string, payload any) ledger.Event {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return ledger.Event{ID: kind + string(rune('a'+n)), Item: "sto_1", Kind: kind, At: assessAt.Add(time.Duration(n) * time.Second), Payload: b}
}

func perRiskRow(t *testing.T) []Request {
	t.Helper()
	opened := assessEvent(t, 0, KindRequestOpened, RequestOpened{Request: "req_1", Class: "risky", Body: "b", Accept: []string{AcceptPerson},
		AcceptByRisk: map[string][]string{
			RiskLow:    {AcceptPerson, AcceptRelayed, AcceptIndependent},
			RiskMedium: {AcceptPerson, AcceptRelayed},
			RiskHigh:   {AcceptPerson},
		}})
	return FoldRequests([]ledger.Event{opened}, nil, nil)
}

func assessed(t *testing.T, n int, by, risk string, accept ...string) ledger.Event {
	return assessEvent(t, n, KindRequestAssessed, RequestAssessed{Request: "req_1", Risk: risk, Reason: by + " " + risk, By: by, Accept: accept})
}

func kinds(r Request) string { return strings.Join(r.Accept, ",") }

func TestFoldRequestsStartsAPerRiskRequestHigh(t *testing.T) {
	r := perRiskRow(t)[0]
	if !r.PerRisk() || r.CurrentRisk() != RiskHigh || r.Risk != "" || kinds(r) != "person" {
		t.Errorf("unassessed row: per-risk %v, risk %q (%q), accept %v", r.PerRisk(), r.CurrentRisk(), r.Risk, r.Accept)
	}
	list := FoldRequests([]ledger.Event{assessEvent(t, 0, KindRequestOpened, RequestOpened{Request: "req_2", Accept: []string{AcceptRelayed}})}, nil, nil)[0]
	if list.PerRisk() || list.CurrentRisk() != "" || kinds(list) != "relayed" {
		t.Errorf("list row: %+v", list)
	}
	if out := FoldAssessments([]Request{list}, []ledger.Event{assessEvent(t, 1, KindRequestAssessed, RequestAssessed{Request: "req_2", Risk: RiskLow, By: AssessedByPerson})}); out[0].Risk != "" {
		t.Errorf("an assessment counted on a list-form request: %+v", out[0])
	}
}

func TestFoldAssessmentsRaiseCountsOnlyHigher(t *testing.T) {
	rows := FoldAssessments(perRiskRow(t), []ledger.Event{
		assessed(t, 1, AssessedByPerson, RiskLow),
		assessed(t, 2, AssessedByRaise, RiskLow),
		assessed(t, 3, AssessedByRaise, RiskMedium),
		assessed(t, 4, AssessedByRaise, RiskLow),
	})
	r := rows[0]
	if r.Risk != RiskMedium || r.RiskBy != AssessedByRaise || r.RiskReason != "raise medium" || kinds(r) != "person,relayed" {
		t.Errorf("person:low raise:low raise:medium raise:low folds to %q by %q (%q), accept %v", r.Risk, r.RiskBy, r.RiskReason, r.Accept)
	}
}

func TestFoldAssessmentsTakesKindsFromTheStamp(t *testing.T) {
	r := FoldAssessments(perRiskRow(t), []ledger.Event{assessed(t, 1, AssessedByPerson, RiskMedium, AcceptPerson, AcceptRelayed, AcceptIndependent)})[0]
	if kinds(r) != "person,relayed" {
		t.Errorf("the event's accept was trusted: %v", r.Accept)
	}
}

func TestFoldAssessmentsGateCountsOnlyFirst(t *testing.T) {
	r := FoldAssessments(perRiskRow(t), []ledger.Event{
		assessed(t, 1, AssessedByPerson, RiskMedium),
		assessed(t, 2, AssessedByGate, RiskLow),
	})[0]
	if r.Risk != RiskMedium || r.RiskBy != AssessedByPerson {
		t.Errorf("a gate event after a person's counted: %q by %q", r.Risk, r.RiskBy)
	}
	r = FoldAssessments(perRiskRow(t), []ledger.Event{
		assessed(t, 1, AssessedByGate, RiskMedium),
		assessed(t, 2, AssessedByGate, RiskLow),
	})[0]
	if r.Risk != RiskMedium || r.RiskBy != AssessedByGate || kinds(r) != "person,relayed" {
		t.Errorf("a second gate event counted: %q by %q", r.Risk, r.RiskBy)
	}
	r = FoldAssessments(perRiskRow(t), []ledger.Event{
		assessed(t, 1, AssessedByGate, RiskLow),
		assessed(t, 2, AssessedByPerson, RiskHigh),
		assessed(t, 3, AssessedByPerson, RiskLow),
	})[0]
	if r.Risk != RiskLow || r.RiskBy != AssessedByPerson || kinds(r) != "person,relayed,independent" {
		t.Errorf("the person's word always counts, lower included: %q by %q", r.Risk, r.RiskBy)
	}
}

func TestFoldAssessmentsIgnoresMalformed(t *testing.T) {
	bad := []ledger.Event{
		assessed(t, 1, AssessedByPerson, "severe"),
		assessed(t, 2, "agent", RiskLow),
		{ID: "x", Item: "sto_1", Kind: KindRequestAssessed, At: assessAt, Payload: json.RawMessage(`{"request":1}`)},
		assessEvent(t, 3, KindRequestAssessed, RequestAssessed{Request: "req_9", Risk: RiskLow, By: AssessedByPerson}),
	}
	other := assessed(t, 4, AssessedByPerson, RiskLow)
	other.Item = "sto_2"
	bad = append(bad, other)
	r := FoldAssessments(perRiskRow(t), bad)[0]
	if r.Risk != "" || r.CurrentRisk() != RiskHigh || kinds(r) != "person" {
		t.Errorf("a malformed event counted: %+v", r)
	}
	r = FoldAssessments(perRiskRow(t), append(bad, assessed(t, 5, AssessedByGate, RiskLow)))[0]
	if r.Risk != RiskLow || r.RiskBy != AssessedByGate {
		t.Errorf("malformed events took the gate's first place: %q by %q", r.Risk, r.RiskBy)
	}
}
