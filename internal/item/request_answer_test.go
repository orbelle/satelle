package item

import (
	"slices"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/ledger"
)

var answerT0 = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

func answerRows(t *testing.T) []Request {
	t.Helper()
	return FoldRequests([]ledger.Event{
		requestEvent(t, "evt_1", "sto_a", KindRequestOpened, answerT0, map[string]any{
			"request": "req_1", "class": "decision", "body": "b", "addressee": []string{"ada@example.com"}}),
	}, nil, nil)
}

func answerEvent(t *testing.T, id, itemID string, at time.Time, payload map[string]any) ledger.Event {
	t.Helper()
	return requestEvent(t, id, itemID, KindRequestAnswered, at, payload)
}

func TestFoldAnswersFirstHolds(t *testing.T) {
	ada := map[string]any{"identity": "ada@example.com", "harness": "claude"}
	rows := FoldAnswers(answerRows(t), []ledger.Event{
		answerEvent(t, "evt_2", "sto_a", answerT0.Add(time.Minute), map[string]any{"request": "req_1", "option": "a", "proof": "terminal", "origin": ada}),
		answerEvent(t, "evt_3", "sto_a", answerT0.Add(2*time.Minute), map[string]any{"request": "req_1", "option": "b", "proof": "unverified"}),
	})
	r := rows[0]
	if r.Status != RequestStatusAnswered || r.AnswerOption != "a" || r.AnsweredEvent != "evt_2" || r.AnsweredProof != AnswerProofTerminal ||
		r.AnsweredBy == nil || *r.AnsweredBy != "ada@example.com" || r.AnsweredOrigin == nil || r.AnsweredOrigin.Harness != "claude" ||
		r.AnsweredAt == nil || !r.AnsweredAt.Equal(answerT0.Add(time.Minute)) {
		t.Errorf("row %+v", r)
	}
}

func TestFoldAnswersOtherChainIgnored(t *testing.T) {
	rows := FoldAnswers(answerRows(t), []ledger.Event{
		answerEvent(t, "evt_2", "sto_b", answerT0.Add(time.Minute), map[string]any{"request": "req_1", "option": "a"}),
		answerEvent(t, "evt_3", "sto_a", answerT0.Add(time.Minute), map[string]any{"request": "req_x", "option": "a"}),
		answerEvent(t, "evt_4", "sto_a", answerT0.Add(time.Minute), map[string]any{"option": "a"}),
	})
	if !rows[0].Open() || rows[0].AnsweredAt != nil {
		t.Errorf("an answer on another chain or request counted: %+v", rows[0])
	}
}

func TestFoldAnswersRaceWithWithdrawal(t *testing.T) {
	opened := []ledger.Event{requestEvent(t, "evt_1", "sto_a", KindRequestOpened, answerT0, map[string]any{"request": "req_1", "class": "c", "addressee": []string{"a"}})}
	withdrawn := []ledger.Event{requestEvent(t, "evt_w", "sto_a", KindRequestWithdrawn, answerT0.Add(2*time.Minute), map[string]any{"request": "req_1"})}
	before := FoldAnswers(FoldRequests(opened, withdrawn, nil), []ledger.Event{
		answerEvent(t, "evt_a", "sto_a", answerT0.Add(time.Minute), map[string]any{"request": "req_1", "option": "a"}),
	})[0]
	if before.Status != RequestStatusAnswered || before.WithdrawnAt != nil || before.WithdrawnBy != nil {
		t.Errorf("an answer before the withdrawal: %+v", before)
	}
	after := FoldAnswers(FoldRequests(opened, withdrawn, nil), []ledger.Event{
		answerEvent(t, "evt_a", "sto_a", answerT0.Add(3*time.Minute), map[string]any{"request": "req_1", "option": "a"}),
	})[0]
	if after.Status != RequestStatusWithdrawn || after.AnsweredAt != nil {
		t.Errorf("an answer after the withdrawal: %+v", after)
	}
}

func TestFoldAnswersEmptyProofIsUnverified(t *testing.T) {
	rows := FoldAnswers(answerRows(t), []ledger.Event{
		answerEvent(t, "evt_2", "sto_a", answerT0.Add(time.Minute), map[string]any{"request": "req_1", "body": "use postgres"}),
	})
	if r := rows[0]; r.AnsweredProof != AnswerProofUnverified || r.AnswerBody != "use postgres" || r.AnswerOption != "" {
		t.Errorf("row %+v", r)
	}
}

func TestRequestOptions(t *testing.T) {
	for body, want := range map[string][]string{
		`{"question":"q","options":["a","b"]}`:                        {"a", "b"},
		`{"question":"q","options":[{"id":"x"},{"id":7},{"id":1.5}]}`: {"x", "7", "1.5"},
		`{"question":"q","options":[{"id":null},{"label":"l"},3]}`:    nil,
		`not json`:          nil,
		`{"options":["a"]}`: nil,
		`["a"]`:             nil,
		`{"question":"q"}`:  nil,
	} {
		if got := RequestOptions(body); !slices.Equal(got, want) {
			t.Errorf("RequestOptions(%s) = %q, want %q", body, got, want)
		}
	}
}

func TestOptionBodyMissing(t *testing.T) {
	for _, c := range []struct {
		body    string
		notJSON bool
		missing []string
	}{
		{"Which store?\n\n- a\n- b\n", true, []string{"question", "options"}},
		{`{"options":["a"]}`, false, []string{"question"}},
		{`{"question":7,"options":["a"]}`, false, []string{"question"}},
		{`{"question":null,"options":["a"]}`, false, []string{"question"}},
		{`{"question":"q"}`, false, []string{"options"}},
		{`{"question":"q","options":[]}`, false, []string{"options"}},
		{`{"question":"q","options":[3]}`, false, []string{"options"}},
		{`{"question":"q","options":[{"label":"l"}]}`, false, []string{"options"}},
		{`["a"]`, false, []string{"question", "options"}},
		{`{"question":"q","options":["a"]}`, false, nil},
		{`{"question":"q","options":[{"id":"a"},{"id":"b"}]}`, false, nil},
	} {
		notJSON, missing := OptionBodyMissing(c.body)
		if notJSON != c.notJSON || !slices.Equal(missing, c.missing) {
			t.Errorf("OptionBodyMissing(%q) = %v, %q; want %v, %q", c.body, notJSON, missing, c.notJSON, c.missing)
		}
	}
}

func TestFoldAnswersWithoutVersionFoldsToZero(t *testing.T) {
	r := FoldAnswers(answerRows(t), []ledger.Event{
		answerEvent(t, "evt_2", "sto_a", answerT0.Add(time.Minute), map[string]any{"request": "req_1", "option": "a"}),
	})[0]
	if r.AnswerVersion == nil || *r.AnswerVersion != 0 {
		t.Errorf("an answer with no version: answer_version %v, want 0", r.AnswerVersion)
	}
}
