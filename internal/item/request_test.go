package item

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/ledger"
)

func TestAddresseeRoundTripsBothForms(t *testing.T) {
	for _, c := range []struct {
		a    Addressee
		want string
	}{
		{IdentityAddressee([]string{"ada@example.com", "bob@example.com"}), `["ada@example.com","bob@example.com"]`},
		{RoleAddressee("ops"), `"ops"`},
		{Addressee{}, `[]`},
	} {
		b, err := json.Marshal(c.a)
		if err != nil || string(b) != c.want {
			t.Fatalf("marshal %+v = %s %v, want %s", c.a, b, err, c.want)
		}
		var back Addressee
		if err := json.Unmarshal(b, &back); err != nil {
			t.Fatal(err)
		}
		if back.Role() != c.a.Role() || len(back.Identities()) != len(c.a.Identities()) {
			t.Errorf("round trip of %s = %+v", b, back)
		}
	}
	var a Addressee
	if json.Unmarshal([]byte(`7`), &a) == nil {
		t.Error("a number decoded as an addressee")
	}
	if !IdentityAddressee([]string{"Ada@Example.com"}).Names("ada@example.com") || RoleAddressee("ops").Names("ops") {
		t.Error("Names is a case-blind identity match only")
	}
}

func requestEvent(t *testing.T, id, itemID, kind string, at time.Time, payload map[string]any) ledger.Event {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return ledger.Event{ID: id, Item: itemID, Kind: kind, At: at, Payload: b}
}

func TestFoldRequests(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	ada := map[string]any{"identity": "ada@example.com", "harness": "claude"}
	eve := map[string]any{"identity": "eve@example.com"}
	opened := []ledger.Event{
		requestEvent(t, "evt_1", "sto_a", KindRequestOpened, t0, map[string]any{
			"request": "req_1", "class": "decision", "body": "pick", "addressee": []string{"ada@example.com"}, "state": "plan", "session": "s1", "origin": ada}),
		requestEvent(t, "evt_2", "sto_b", KindRequestOpened, t0.Add(time.Minute), map[string]any{
			"request": "req_2", "class": "approval", "body": "ok?", "addressee": "ops", "state": "in_review", "session": "s2"}),
		requestEvent(t, "evt_3", "sto_c", KindRequestOpened, t0.Add(2*time.Minute), map[string]any{
			"request": "req_1", "class": "forged", "body": "forged", "addressee": []string{"eve@example.com"}, "state": "done", "origin": eve}),
		requestEvent(t, "evt_4", "sto_a", KindRequestOpened, t0, map[string]any{"class": "decision"}),
		{ID: "evt_5", Item: "sto_a", Kind: KindRequestOpened, Payload: json.RawMessage(`{"request":"req_9","addressee":7}`)},
	}
	withdrawn := []ledger.Event{
		requestEvent(t, "evt_6", "sto_a", KindRequestWithdrawn, t0.Add(3*time.Minute), map[string]any{"request": "req_nope", "origin": eve}),
		requestEvent(t, "evt_7", "sto_c", KindRequestWithdrawn, t0.Add(4*time.Minute), map[string]any{"request": "req_1", "origin": eve}),
		requestEvent(t, "evt_8", "sto_a", KindRequestWithdrawn, t0.Add(5*time.Minute), map[string]any{"request": "req_1", "origin": ada}),
		requestEvent(t, "evt_9", "sto_a", KindRequestWithdrawn, t0.Add(6*time.Minute), map[string]any{"request": "req_1", "origin": eve}),
	}
	rows := FoldRequests(opened, withdrawn, nil)
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want req_1 and req_2 only", rows)
	}
	r1, r2 := rows[0], rows[1]
	if r1.ID != "req_1" || r1.Item != "sto_a" || r1.Class != "decision" || r1.Body != "pick" || r1.State != "plan" ||
		r1.Addressee.Role() != "" || !r1.Addressee.Names("ada@example.com") || !r1.OpenedAt.Equal(t0) || r1.OpenedEvent != "evt_1" ||
		r1.OpenedBy != "ada@example.com" || r1.OpenedOrigin.Harness != "claude" || r1.OpenedOrigin.Session != "s1" {
		t.Errorf("the first request.opened does not hold: %+v", r1)
	}
	if r1.Status != RequestStatusWithdrawn || r1.WithdrawnAt == nil || !r1.WithdrawnAt.Equal(t0.Add(5*time.Minute)) || *r1.WithdrawnBy != "ada@example.com" {
		t.Errorf("req_1 withdrawal: the first valid withdrawal on its own chain must hold, got %+v", r1)
	}
	if r2.Status != RequestStatusOpen || r2.Addressee.Role() != "ops" || r2.OpenedBy != "" || r2.WithdrawnAt != nil || r2.WithdrawnBy != nil {
		t.Errorf("req_2 = %+v", r2)
	}
	b, _ := json.Marshal(r2)
	var m map[string]json.RawMessage
	_ = json.Unmarshal(b, &m)
	if _, ok := m["withdrawn_at"]; ok {
		t.Errorf("an open row carries withdrawn_at: %s", b)
	}
	if string(m["seat"]) != "null" || string(m["addressee"]) != `"ops"` {
		t.Errorf("seat or addressee: %s", b)
	}
}

func TestFoldRequestsIgnoresAWithdrawalOnAnotherChain(t *testing.T) {
	t0 := time.Now()
	opened := []ledger.Event{requestEvent(t, "e1", "sto_a", KindRequestOpened, t0, map[string]any{"request": "req_1", "addressee": []string{"a"}})}
	withdrawn := []ledger.Event{requestEvent(t, "e2", "sto_b", KindRequestWithdrawn, t0, map[string]any{"request": "req_1"})}
	if rows := FoldRequests(opened, withdrawn, nil); len(rows) != 1 || !rows[0].Open() {
		t.Fatalf("a withdrawal on another item's chain withdrew the request: %+v", rows)
	}
}

func TestFoldRequestsCountsNotes(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	ada := map[string]any{"identity": "ada@example.com"}
	bob := map[string]any{"identity": "bob@example.com"}
	opened := []ledger.Event{
		requestEvent(t, "e1", "sto_a", KindRequestOpened, t0, map[string]any{"request": "req_1", "addressee": []string{"bob@example.com"}}),
		requestEvent(t, "e2", "sto_b", KindRequestOpened, t0, map[string]any{"request": "req_2", "addressee": []string{"bob@example.com"}}),
	}
	noted := []ledger.Event{
		requestEvent(t, "n1", "sto_a", KindRequestNoted, t0.Add(time.Minute), map[string]any{"request": "req_1", "body": "first", "origin": ada}),
		requestEvent(t, "n2", "sto_a", KindRequestNoted, t0.Add(2*time.Minute), map[string]any{"request": "req_nope", "body": "x", "origin": ada}),
		requestEvent(t, "n3", "sto_b", KindRequestNoted, t0.Add(3*time.Minute), map[string]any{"request": "req_1", "body": "x", "origin": ada}),
		requestEvent(t, "n4", "sto_a", KindRequestNoted, t0.Add(4*time.Minute), map[string]any{"request": "req_1", "body": "second", "origin": bob}),
	}
	rows := FoldRequests(opened, nil, noted)
	if len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	r1, r2 := rows[0], rows[1]
	if r1.Notes != 2 || r1.LastNoteBy == nil || *r1.LastNoteBy != "bob@example.com" || r1.LastNoteAt == nil || !r1.LastNoteAt.Equal(t0.Add(4*time.Minute)) || !r1.Open() {
		t.Errorf("req_1 = %+v", r1)
	}
	if r2.Notes != 0 || r2.LastNoteBy != nil || r2.LastNoteAt != nil {
		t.Errorf("req_2 = %+v", r2)
	}
	b, _ := json.Marshal(r2)
	var m map[string]json.RawMessage
	_ = json.Unmarshal(b, &m)
	if string(m["notes"]) != "0" {
		t.Errorf("notes on a row with none: %s", b)
	}
	for _, k := range []string{"last_note_by", "last_note_at"} {
		if _, ok := m[k]; ok {
			t.Errorf("a row with no notes carries %s: %s", k, b)
		}
	}
}

func TestRequestNotesInChainOrder(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	r := Request{ID: "req_1", Item: "sto_a"}
	if got := RequestNotes(r, nil); got == nil || len(got) != 0 {
		t.Errorf("no notes = %#v, want an empty non-nil slice", got)
	}
	noted := []ledger.Event{
		requestEvent(t, "n1", "sto_a", KindRequestNoted, t0.Add(time.Minute), map[string]any{"request": "req_1", "body": "first", "session": "s1", "origin": map[string]any{"identity": "ada@example.com", "harness": "claude"}}),
		requestEvent(t, "n2", "sto_a", KindRequestNoted, t0, map[string]any{"request": "req_2", "body": "other"}),
		requestEvent(t, "n3", "sto_b", KindRequestNoted, t0, map[string]any{"request": "req_1", "body": "elsewhere"}),
		{ID: "n4", Item: "sto_a", Kind: KindRequestNoted, Payload: json.RawMessage(`{"request":7}`)},
		requestEvent(t, "n5", "sto_a", KindRequestNoted, t0, map[string]any{"request": "req_1", "body": "second", "origin": map[string]any{"identity": "bob@example.com"}}),
	}
	got := RequestNotes(r, noted)
	if len(got) != 2 || got[0].Event != "n1" || got[1].Event != "n5" {
		t.Fatalf("notes = %+v, want n1 then n5", got)
	}
	if got[0].Body != "first" || got[0].By != "ada@example.com" || got[0].Origin.Harness != "claude" || got[0].Origin.Session != "s1" || !got[0].At.Equal(t0.Add(time.Minute)) {
		t.Errorf("first note = %+v", got[0])
	}
	if got[1].Body != "second" || got[1].By != "bob@example.com" {
		t.Errorf("second note = %+v", got[1])
	}
}

func TestFoldRequestsAcceptStamp(t *testing.T) {
	at := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	opened := []ledger.Event{
		requestEvent(t, "e1", "sto_1", KindRequestOpened, at, map[string]any{"request": "req_1", "class": "c", "accept": []string{"relayed"}}),
		requestEvent(t, "e2", "sto_1", KindRequestOpened, at, map[string]any{"request": "req_2", "class": "c"}),
	}
	rows := FoldRequests(opened, nil, nil)
	if len(rows) != 2 {
		t.Fatalf("rows %+v", rows)
	}
	if !AcceptsKind(rows[0], AcceptRelayed) || AcceptsKind(rows[0], AcceptPerson) || len(rows[0].Accept) != 1 {
		t.Errorf("stamped relayed folds to %v", rows[0].Accept)
	}
	if !AcceptsKind(rows[1], AcceptPerson) || len(rows[1].Accept) != 1 {
		t.Errorf("an unstamped request folds to %v, want person only", rows[1].Accept)
	}
	answered := []ledger.Event{requestEvent(t, "e3", "sto_1", KindRequestAnswered, at, map[string]any{
		"request": "req_1", "option": "a", "proof": AnswerProofRelayed, "source": "chat", "link": "https://x", "reasoning": ""})}
	rows = FoldAnswers(rows, answered)
	if r := rows[0]; r.AnsweredProof != AnswerProofRelayed || r.AnsweredSource != "chat" || r.AnsweredLink != "https://x" {
		t.Errorf("relayed answer folds to %+v", r)
	}
}

func TestFoldRequestsBlocksStamp(t *testing.T) {
	at := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	opened := []ledger.Event{
		requestEvent(t, "e1", "sto_1", KindRequestOpened, at, map[string]any{"request": "req_1", "class": "hold", "blocks": true}),
		requestEvent(t, "e2", "sto_1", KindRequestOpened, at, map[string]any{"request": "req_2", "class": "plain"}),
	}
	rows := FoldRequests(opened, nil, nil)
	if len(rows) != 2 || !rows[0].Blocks || !rows[0].Holds() {
		t.Fatalf("a stamped blocking request folds to %+v", rows)
	}
	if rows[1].Blocks || rows[1].Holds() {
		t.Errorf("an unstamped request holds: %+v", rows[1])
	}
	withdrawn := []ledger.Event{requestEvent(t, "e3", "sto_1", KindRequestWithdrawn, at, map[string]any{"request": "req_1"})}
	if rows := FoldRequests(opened, withdrawn, nil); !rows[0].Blocks || rows[0].Holds() {
		t.Errorf("a withdrawn blocking request still holds: %+v", rows[0])
	}
	answered := []ledger.Event{requestEvent(t, "e4", "sto_1", KindRequestAnswered, at, map[string]any{"request": "req_1", "option": "a", "proof": AnswerProofUnverified})}
	if rows := FoldAnswers(FoldRequests(opened, nil, nil), answered); rows[0].Holds() {
		t.Errorf("an answered blocking request still holds: %+v", rows[0])
	}
}
