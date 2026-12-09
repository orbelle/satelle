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

func TestFoldAnswersLatestHolds(t *testing.T) {
	ada := map[string]any{"identity": "ada@example.com", "harness": "claude"}
	bob := map[string]any{"identity": "bob@example.com"}
	rows := FoldAnswers(answerRows(t), []ledger.Event{
		answerEvent(t, "evt_2", "sto_a", answerT0.Add(time.Minute), map[string]any{"request": "req_1", "option": "a", "proof": "terminal", "act_identity": "x", "act_result": "y", "origin": ada}),
		answerEvent(t, "evt_3", "sto_a", answerT0.Add(2*time.Minute), map[string]any{"request": "req_1", "option": "b", "proof": "relayed", "source": "chat", "version": 0, "origin": bob}),
	})
	r := rows[0]
	if r.Status != RequestStatusAnswered || r.AnswerOption != "b" || r.AnsweredEvent != "evt_3" || r.AnsweredProof != AnswerProofRelayed ||
		r.AnsweredSource != "chat" || r.AnsweredBy == nil || *r.AnsweredBy != "bob@example.com" || r.AnsweredOrigin == nil || r.AnsweredOrigin.Harness != "" ||
		r.AnsweredAt == nil || !r.AnsweredAt.Equal(answerT0.Add(2*time.Minute)) || r.ActIdentity != "" || r.ActResult != "" {
		t.Errorf("the latest answer does not hold wholly: %+v", r)
	}
	if r.firstAnsweredAt == nil || !r.firstAnsweredAt.Equal(answerT0.Add(time.Minute)) {
		t.Errorf("the first answer's time is not kept for the amendment cut-off: %v", r.firstAnsweredAt)
	}
}

func actionedEvent(t *testing.T, id, itemID string, at time.Time, payload map[string]any) ledger.Event {
	t.Helper()
	return requestEvent(t, id, itemID, KindRequestActioned, at, payload)
}

func TestFoldActioned(t *testing.T) {
	cy := map[string]any{"identity": "cy@example.com", "harness": "claude"}
	at := func(m int) time.Time { return answerT0.Add(time.Duration(m) * time.Minute) }
	a1 := func() ledger.Event {
		return answerEvent(t, "ans_1", "sto_a", at(1), map[string]any{"request": "req_1", "option": "a"})
	}
	a2 := func() ledger.Event {
		return answerEvent(t, "ans_2", "sto_a", at(2), map[string]any{"request": "req_1", "option": "b"})
	}
	act := func(id, item, answer string, m int) ledger.Event {
		return actionedEvent(t, id, item, at(m), map[string]any{"request": "req_1", "answer": answer, "session": "s1", "origin": cy})
	}
	for _, tc := range []struct {
		name           string
		events         []ledger.Event
		status, option string
		event          string
	}{
		{"names the latest answer", []ledger.Event{a1(), a2(), act("act_1", "sto_a", "ans_2", 3)}, RequestStatusActioned, "b", "act_1"},
		{"names a superseded answer", []ledger.Event{a1(), a2(), act("act_1", "sto_a", "ans_1", 3)}, RequestStatusAnswered, "b", ""},
		{"a superseded one then the latest", []ledger.Event{a1(), a2(), act("act_1", "sto_a", "ans_1", 3), act("act_2", "sto_a", "ans_2", 4)}, RequestStatusActioned, "b", "act_2"},
		{"a second actioned is ignored", []ledger.Event{a1(), act("act_1", "sto_a", "ans_1", 2), act("act_2", "sto_a", "ans_1", 3)}, RequestStatusActioned, "a", "act_1"},
		{"on another chain", []ledger.Event{a1(), act("act_1", "sto_b", "ans_1", 2)}, RequestStatusAnswered, "a", ""},
		{"an answer after a counted actioned", []ledger.Event{a1(), act("act_1", "sto_a", "ans_1", 2), a2()}, RequestStatusActioned, "a", "act_1"},
		{"on an open request", []ledger.Event{act("act_1", "sto_a", "ans_1", 2)}, RequestStatusOpen, "", ""},
		{"chain order, not time, decides", []ledger.Event{a1(), act("act_1", "sto_a", "ans_1", 0), a2()}, RequestStatusActioned, "a", "act_1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := FoldAnswers(answerRows(t), tc.events)[0]
			if r.Status != tc.status || r.AnswerOption != tc.option || r.ActionedEvent != tc.event {
				t.Fatalf("status %s option %q actioned %q, want %s %q %q", r.Status, r.AnswerOption, r.ActionedEvent, tc.status, tc.option, tc.event)
			}
			if tc.event == "" {
				if r.ActionedAt != nil || r.ActionedBy != nil || r.ActionedOrigin != nil || r.ActionedAnswer != "" {
					t.Errorf("actioned fields on a row not actioned: %+v", r)
				}
				return
			}
			if r.ActionedAt == nil || r.ActionedBy == nil || *r.ActionedBy != "cy@example.com" || r.ActionedOrigin == nil ||
				r.ActionedOrigin.Session != "s1" || r.ActionedOrigin.Harness != "claude" || r.ActionedAnswer != r.AnsweredEvent {
				t.Errorf("actioned row %+v", r)
			}
		})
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

func TestFoldAnswerLatestCommentHolds(t *testing.T) {
	first := answerEvent(t, "evt_2", "sto_a", answerT0.Add(time.Minute), map[string]any{"request": "req_1", "option": "reject", "comment": "labs runs anywhere"})
	rows := FoldAnswers(answerRows(t), []ledger.Event{first})
	if got := rows[0].AnswerComment; got != "labs runs anywhere" {
		t.Errorf("answer_comment %q, want the answer's comment", got)
	}
	rows = FoldAnswers(answerRows(t), []ledger.Event{first,
		answerEvent(t, "evt_3", "sto_a", answerT0.Add(2*time.Minute), map[string]any{"request": "req_1", "option": "a"}),
	})
	if r := rows[0]; r.AnswerOption != "a" || r.AnswerComment != "" {
		t.Errorf("a later answer without a comment keeps the earlier one: %+v", r)
	}
	if p, _, ok := decodeAnswered(first); !ok || p.Comment != "labs runs anywhere" {
		t.Errorf("the first event lost its comment: %+v", p)
	}
}

func TestFoldAnswersIgnoresARepeat(t *testing.T) {
	ada := map[string]any{"identity": "ada@example.com"}
	bob := map[string]any{"identity": "bob@example.com"}
	at := func(m int) time.Time { return answerT0.Add(time.Duration(m) * time.Minute) }
	answer := func(id string, m int, over map[string]any) ledger.Event {
		p := map[string]any{"request": "req_1", "option": "a", "proof": "unverified", "origin": ada}
		for k, v := range over {
			if v == nil {
				delete(p, k)
				continue
			}
			p[k] = v
		}
		return answerEvent(t, id, "sto_a", at(m), p)
	}
	act := actionedEvent(t, "act_1", "sto_a", at(3), map[string]any{"request": "req_1", "answer": "ans_1", "session": "s1", "origin": ada})

	for _, tc := range []struct {
		name   string
		a1, a2 map[string]any
	}{
		{"an equal answer", nil, nil},
		{"an empty proof and an unverified one", map[string]any{"proof": nil}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := FoldAnswers(answerRows(t), []ledger.Event{answer("ans_1", 1, tc.a1), answer("ans_2", 2, tc.a2), act})[0]
			if r.Status != RequestStatusActioned || r.AnsweredEvent != "ans_1" || r.ActionedAnswer != "ans_1" || r.AnswerOption != "a" ||
				r.AnsweredAt == nil || !r.AnsweredAt.Equal(at(1)) || r.firstAnsweredAt == nil || !r.firstAnsweredAt.Equal(at(1)) {
				t.Fatalf("the repeat superseded the standing answer: %+v", r)
			}
		})
	}

	for _, tc := range []struct {
		name   string
		a1, a2 map[string]any
	}{
		{"option", nil, map[string]any{"option": "b"}},
		{"body", nil, map[string]any{"body": "text"}},
		{"comment", nil, map[string]any{"comment": "again"}},
		{"answerer", nil, map[string]any{"origin": bob}},
		{"proof", nil, map[string]any{"proof": "terminal"}},
		{"an act on the repeat", nil, map[string]any{"act_identity": "x", "act_result": "y"}},
		{"an act on the standing answer", map[string]any{"act_identity": "x", "act_result": "y"}, nil},
	} {
		t.Run("differs in "+tc.name, func(t *testing.T) {
			r := FoldAnswers(answerRows(t), []ledger.Event{answer("ans_1", 1, tc.a1), answer("ans_2", 2, tc.a2), act})[0]
			if r.Status != RequestStatusAnswered || r.AnsweredEvent != "ans_2" || r.ActionedEvent != "" {
				t.Fatalf("a differing answer did not supersede: %+v", r)
			}
		})
	}
}
