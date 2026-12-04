package item

import (
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/ledger"
)

func amendEvent(t *testing.T, id, itemID string, at time.Time, body string) ledger.Event {
	t.Helper()
	return requestEvent(t, id, itemID, KindRequestAmended, at, map[string]any{"request": "req_1", "body": body, "version": 99})
}

func TestFoldAmendmentsCountsAndTheLastBodyWins(t *testing.T) {
	r := FoldAmendments(answerRows(t), []ledger.Event{
		amendEvent(t, "evt_2", "sto_a", answerT0.Add(time.Minute), "b1"),
		amendEvent(t, "evt_3", "sto_a", answerT0.Add(2*time.Minute), "b2"),
	})[0]
	if r.Body != "b2" || r.Amendments != 2 || r.BodyVersion != 2 || r.AmendedAt == nil || !r.AmendedAt.Equal(answerT0.Add(2*time.Minute)) {
		t.Errorf("row %+v", r)
	}
}

func TestFoldAmendmentsNoneLeavesVersionZero(t *testing.T) {
	r := FoldAmendments(answerRows(t), nil)[0]
	if r.Body != "b" || r.Amendments != 0 || r.BodyVersion != 0 || r.AmendedAt != nil {
		t.Errorf("row %+v", r)
	}
}

func TestFoldAmendmentsOtherChainIgnored(t *testing.T) {
	r := FoldAmendments(answerRows(t), []ledger.Event{
		amendEvent(t, "evt_2", "sto_b", answerT0.Add(time.Minute), "b1"),
	})[0]
	if r.Body != "b" || r.Amendments != 0 || r.AmendedAt != nil {
		t.Errorf("an amendment on another chain counted: %+v", r)
	}
}

func TestFoldAmendmentsAfterWithdrawalIgnored(t *testing.T) {
	opened := []ledger.Event{requestEvent(t, "evt_1", "sto_a", KindRequestOpened, answerT0, map[string]any{"request": "req_1", "class": "c", "body": "b", "addressee": []string{"a"}})}
	withdrawn := []ledger.Event{requestEvent(t, "evt_w", "sto_a", KindRequestWithdrawn, answerT0.Add(time.Minute), map[string]any{"request": "req_1"})}
	r := FoldAmendments(FoldAnswers(FoldRequests(opened, withdrawn, nil), nil), []ledger.Event{
		amendEvent(t, "evt_2", "sto_a", answerT0.Add(2*time.Minute), "b1"),
	})[0]
	if r.Body != "b" || r.Amendments != 0 || r.Status != RequestStatusWithdrawn {
		t.Errorf("an amendment after the withdrawal counted: %+v", r)
	}
}

func TestFoldAmendmentsAfterTheAnswerIgnored(t *testing.T) {
	rows := FoldAnswers(answerRows(t), []ledger.Event{
		answerEvent(t, "evt_a", "sto_a", answerT0.Add(time.Minute), map[string]any{"request": "req_1", "option": "a", "version": 0}),
	})
	r := FoldAmendments(rows, []ledger.Event{
		amendEvent(t, "evt_2", "sto_a", answerT0.Add(2*time.Minute), "b1"),
	})[0]
	if r.Body != "b" || r.Amendments != 0 || r.BodyVersion != 0 || r.AmendedAt != nil {
		t.Errorf("an amendment after the answer changed the answered body: %+v", r)
	}
}

func TestFoldAmendmentsPinTheAnsweredVersion(t *testing.T) {
	rows := FoldAnswers(answerRows(t), []ledger.Event{
		answerEvent(t, "evt_a", "sto_a", answerT0.Add(time.Hour), map[string]any{"request": "req_1", "option": "a", "version": 1}),
	})
	r := FoldAmendments(rows, []ledger.Event{
		amendEvent(t, "evt_2", "sto_a", answerT0.Add(time.Minute), "b1"),
		amendEvent(t, "evt_3", "sto_a", answerT0.Add(2*time.Minute), "b2"),
	})[0]
	if r.Body != "b1" || r.BodyVersion != 1 || r.Amendments != 1 || r.AmendedAt == nil || !r.AmendedAt.Equal(answerT0.Add(time.Minute)) {
		t.Errorf("the answered row did not show the version it chose from: %+v", r)
	}
	if r.AnswerVersion == nil || *r.AnswerVersion != 1 {
		t.Errorf("answer_version %v, want 1", r.AnswerVersion)
	}
}
