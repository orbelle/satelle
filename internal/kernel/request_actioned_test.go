package kernel

import (
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
)

func answeredLoose(t *testing.T, options ...string) (*Kernel, string, string, []item.Request) {
	t.Helper()
	k, id := answerKernel(t)
	r, err := k.OpenRequest(id, "loose", `{"question":"q","options":["a","b"]}`, []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	var answers []item.Request
	for _, o := range options {
		got, err := k.AnswerRequest(r.ID, o, "", "", "", nil, false, "me", nil)
		if err != nil {
			t.Fatal(err)
		}
		answers = append(answers, got)
	}
	return k, id, r.ID, answers
}

func TestActionRequestRecordsTheAnswerActedOn(t *testing.T) {
	k, id, req, answers := answeredLoose(t, "a", "b")
	if answers[1].AnsweredEvent == answers[0].AnsweredEvent || answers[1].AnswerOption != "b" {
		t.Fatalf("the changed answer does not hold: %+v", answers[1])
	}
	r, err := k.ActionRequest(req, answers[1].AnsweredEvent, "s-1", "me")
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != item.RequestStatusActioned || r.ActionedAnswer != answers[1].AnsweredEvent || r.ActionedAt == nil ||
		r.ActionedBy == nil || r.ActionedOrigin == nil || r.ActionedOrigin.Session != "s-1" || r.ActionedEvent == "" || r.AnswerOption != "b" {
		t.Errorf("actioned row %+v", r)
	}
	if n := chainCount(t, k, id, item.KindRequestActioned); n != 1 {
		t.Errorf("request.actioned events: %d, want 1", n)
	}
}

func TestActionRequestRefusals(t *testing.T) {
	k, id, req, answers := answeredLoose(t, "a", "b")
	open, err := k.OpenRequest(id, "loose", `{"question":"q","options":["a"]}`, []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	gone, err := k.OpenRequest(id, "loose", `{"question":"q","options":["a"]}`, []string{"ada@example.com"}, "", "", "me")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.WithdrawRequest(gone.ID, "", "me"); err != nil {
		t.Fatal(err)
	}
	latest := answers[1].AnsweredEvent
	for _, tc := range []struct {
		name, req, answer, session, want string
	}{
		{"no answer", req, "", "s-1", "--answer is required"},
		{"no session", req, latest, "", "name the session"},
		{"an open request", open.ID, latest, "s-1", "is open: it has no answer to action"},
		{"a withdrawn request", gone.ID, latest, "s-1", "was withdrawn at"},
		{"not an answer of the request", req, open.OpenedEvent, "s-1", "event " + open.OpenedEvent + " is not an answer of request " + req},
		{"an older answer", req, answers[0].AnsweredEvent, "s-1", "is not its latest: " + latest},
	} {
		if _, err := k.ActionRequest(tc.req, tc.answer, tc.session, "me"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
	identity := k.Identity
	k.Identity = ""
	if _, err := k.ActionRequest(req, latest, "s-1", "me"); err == nil || !strings.Contains(err.Error(), "satelle login") {
		t.Errorf("no login: %v", err)
	}
	k.Identity = identity
	if n := chainCount(t, k, id, item.KindRequestActioned); n != 0 {
		t.Fatalf("a refusal appended %d request.actioned", n)
	}
	first, err := k.ActionRequest(req, latest, "s-1", "me")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.ActionRequest(req, latest, "s-1", "me"); err == nil || !strings.Contains(err.Error(), "already actioned") || !strings.Contains(err.Error(), first.ActionedEvent) {
		t.Errorf("a second actioned: %v", err)
	}
	if n := chainCount(t, k, id, item.KindRequestActioned); n != 1 {
		t.Errorf("request.actioned events: %d, want 1", n)
	}
}

func TestAnswerAfterActionedIsRefused(t *testing.T) {
	k, id, req, answers := answeredLoose(t, "a")
	r, err := k.ActionRequest(req, answers[0].AnsweredEvent, "s-1", "me")
	if err != nil {
		t.Fatal(err)
	}
	want := func(what string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "was actioned at") || !strings.Contains(err.Error(), r.ActionedEvent) {
			t.Errorf("%s after actioned: %v", what, err)
		}
	}
	_, err = k.AnswerRequest(req, "b", "", "", "", nil, false, "me", nil)
	want("answer", err)
	_, _, err = k.CheckAnswer(req, "b", "", "", nil)
	want("CheckAnswer", err)
	_, err = k.WithdrawRequest(req, "", "me")
	want("withdraw", err)
	_, err = k.NoteRequest(req, "n", "", "me")
	want("note", err)
	_, err = k.AmendRequest(req, `{"question":"q2","options":["a"]}`, "", "me")
	want("amend", err)
	if n := chainCount(t, k, id, item.KindRequestAnswered); n != 1 {
		t.Errorf("request.answered events: %d, want 1", n)
	}
	if got, _ := k.Request(req); got.Status != item.RequestStatusActioned || got.AnswerOption != "a" {
		t.Errorf("row after the refusals: %+v", got)
	}
}

func TestActionRequestRacingANewerAnswerIsRefused(t *testing.T) {
	k, id, req, answers := answeredLoose(t, "a")
	var newer item.Request
	k.requestTailHook = func(string) {
		k.requestTailHook = nil
		var err error
		if newer, err = k.AnswerRequest(req, "b", "", "", "", nil, false, "me", nil); err != nil {
			t.Fatal(err)
		}
	}
	_, err := k.ActionRequest(req, answers[0].AnsweredEvent, "s-1", "me")
	if err == nil || !strings.Contains(err.Error(), "is not its latest: "+newer.AnsweredEvent) {
		t.Fatalf("an actioned racing a newer answer: %v", err)
	}
	if n := chainCount(t, k, id, item.KindRequestActioned); n != 0 {
		t.Errorf("request.actioned events: %d, want 0", n)
	}
}
