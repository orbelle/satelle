package kernel

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/workflow"
)

const transitionApprove = "approve"

type RequestRefusal struct {
	Item, From, To string
	Request        item.Request
	Reason         string
}

func (e *RequestRefusal) Error() string {
	return fmt.Sprintf("%s did not move %s -> %s: request %s (class %s) %s", e.Item, e.From, e.To, e.Request.ID, e.Request.Class, e.Reason)
}

type transitionBody struct {
	Question    string             `json:"question"`
	Summary     string             `json:"summary"`
	Details     string             `json:"details"`
	Options     []transitionOption `json:"options"`
	Recommended string             `json:"recommended"`
}

type transitionOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Cost  string `json:"cost"`
}

func transitionRequestBody(it item.Item, from, to, class string) string {
	b, _ := json.Marshal(transitionBody{
		Question: fmt.Sprintf("May this item move from %s to %s?", from, to),
		Summary:  it.Title,
		Details: fmt.Sprintf("Item %s presents the transition %s -> %s, which asks request class %s; answer approve to let the move run its gates, or reject all to refuse it.",
			it.ID, from, to, class),
		Options:     []transitionOption{{ID: transitionApprove, Label: "Approve the move", Cost: "the item moves on once its gates accept"}},
		Recommended: transitionApprove,
	})
	return string(b)
}

func latestTransitionRequest(events []ledger.Event, from, to string) (item.Request, bool) {
	since := map[string]bool{}
	for _, e := range item.SinceEntered(events) {
		since[e.ID] = true
	}
	var latest item.Request
	found := false
	for _, r := range item.FoldAmendments(item.FoldAnswers(item.FoldRequests(events, events, events), events), events) {
		if t := r.Transition; t != nil && t.From == from && t.To == to && since[r.OpenedEvent] {
			latest, found = r, true
		}
	}
	return latest, found
}

func answeredBy(r item.Request) string {
	who := "-"
	if r.AnsweredBy != nil && *r.AnsweredBy != "" {
		who = *r.AnsweredBy
	}
	if r.AnsweredProof != "" {
		who += " (" + r.AnsweredProof + ")"
	}
	return who
}

func transitionRefusal(it item.Item, to string, r item.Request) *RequestRefusal {
	ref := &RequestRefusal{Item: it.ID, From: it.Status, To: to, Request: r}
	switch {
	case r.AnswerOption == item.RejectAll:
		ref.Reason = fmt.Sprintf("was answered %s by %s; present the transition again to ask anew", item.RejectAll, answeredBy(r))
	case r.Amendments > 0:
		ref.Reason = fmt.Sprintf("was amended %d time(s) after satelle wrote it, so its answer is not taken; present the transition again to ask anew", r.Amendments)
	default:
		return nil
	}
	return ref
}

func (k *Kernel) requestPresenter(it item.Item, to string, tr *workflow.Transition, session string) error {
	if session == "" {
		return fmt.Errorf("%s: the transition %s -> %s asks request class %s, which a named session presents: name the session (--session <session>)", it.ID, it.Status, to, tr.Request.Class)
	}
	if strings.TrimSpace(k.Identity) == "" {
		return fmt.Errorf("%s: the transition %s -> %s asks request class %s, and presenting it needs a satelle login: run satelle login", it.ID, it.Status, to, tr.Request.Class)
	}
	return nil
}

func (k *Kernel) gateRequest(ctx context.Context, it item.Item, events []ledger.Event, tr *workflow.Transition, to, session, actor string) (opened, accepted *item.Request, err error) {
	if err := k.requestPresenter(it, to, tr, session); err != nil {
		return nil, nil, err
	}
	r, ok := latestTransitionRequest(events, it.Status, to)
	switch {
	case !ok || r.Status == item.RequestStatusWithdrawn || r.Status == item.RequestStatusActioned:
		body := transitionRequestBody(it, it.Status, to, tr.Request.Class)
		o, _, err := k.openAssessed(ctx, it.ID, tr.Request.Class, body, tr.Request.To, tr.Request.Role, session, actor, &item.RequestTransition{From: it.Status, To: to})
		if err != nil {
			return nil, nil, err
		}
		return &o, nil, nil
	case r.Open():
		return nil, nil, &RequestHoldError{Item: it.ID, Kind: it.Kind, Verb: HoldTransition, Requests: []item.Request{r}}
	}
	if ref := transitionRefusal(it, to, r); ref != nil {
		if _, err := k.ActionRequest(r.ID, r.AnsweredEvent, session, actor); err != nil {
			return nil, nil, err
		}
		return nil, nil, ref
	}
	return nil, &r, nil
}

func (k *Kernel) confirmAccepted(it item.Item, to string, accepted item.Request, chain []ledger.Event, session, actor string) error {
	cur, ok := latestTransitionRequest(chain, it.Status, to)
	if !ok || cur.ID != accepted.ID || cur.Status != item.RequestStatusAnswered || cur.AnsweredEvent != accepted.AnsweredEvent {
		return &RequestRefusal{Item: it.ID, From: it.Status, To: to, Request: accepted,
			Reason: "changed while the gates ran, so the move does not take its earlier answer; present the transition again"}
	}
	if ref := transitionRefusal(it, to, cur); ref != nil {
		return ref
	}
	_, err := k.ActionRequest(cur.ID, cur.AnsweredEvent, session, actor)
	return err
}
