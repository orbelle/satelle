package kernel

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/workflow"
)

func (k *Kernel) AddressedTo(r item.Request, identity string) bool {
	if r.Addressee.Names(identity) {
		return true
	}
	c, ok := k.RequestClasses[r.Class]
	if r.Addressee.Role() == "" || !ok {
		return false
	}
	return item.IdentityAddressee(c.Members(r.Addressee.Role())).Names(identity)
}

func (k *Kernel) CheckAnswer(id, option, text, session string) (item.Request, *workflow.RequestClass, error) {
	r, err := k.Request(id)
	if err != nil {
		return r, nil, err
	}
	switch {
	case r.Status == item.RequestStatusWithdrawn:
		return r, nil, fmt.Errorf("request %s was withdrawn at %s; it takes no answer", id, stamp(r.WithdrawnAt))
	case r.Status == item.RequestStatusAnswered:
		return r, nil, fmt.Errorf("request %s was answered at %s by %s with %s (event %s); a request takes one answer",
			id, stamp(r.AnsweredAt), orDash(r.AnsweredBy), answerText(r.AnswerOption, r.AnswerBody), r.AnsweredEvent)
	}
	c, ok := k.RequestClasses[r.Class]
	if !ok {
		return r, nil, k.undeclaredClass(r.Class)
	}
	if session != "" {
		return r, c, fmt.Errorf("answering request %s is a person's word; a named session (%s) is an agent: answer from your own terminal with SATELLE_SESSION unset and no --session, or from the herdr Approvals tab", id, session)
	}
	if strings.TrimSpace(k.Identity) == "" {
		return r, c, errors.New("answering a request needs a satelle login: run satelle login")
	}
	if !k.AddressedTo(r, k.Identity) {
		to := r.Addressee.String()
		if role := r.Addressee.Role(); role != "" {
			to += " (members: " + strings.Join(c.Members(role), ", ") + ")"
		}
		return r, c, fmt.Errorf("request %s is addressed to %s; %s is not", id, to, k.Identity)
	}
	if (option == "") == (text == "") {
		return r, c, errors.New("give --option <option id> or --text <text>")
	}
	if option == item.RejectAll {
		return r, c, nil
	}
	if c.AnswerKind() == workflow.AnswerText {
		if option != "" {
			return r, c, fmt.Errorf("request %s (class %s) takes a free-text answer (--text) or reject (--option %s)", id, r.Class, item.RejectAll)
		}
		if strings.TrimSpace(text) == "" {
			return r, c, fmt.Errorf("request %s takes a free-text answer, and the text is empty", id)
		}
		return r, c, nil
	}
	if text != "" {
		return r, c, fmt.Errorf("request %s (class %s) takes an option (--option <option id>)", id, r.Class)
	}
	options := item.RequestOptions(r.Body)
	if len(options) == 0 {
		if option == item.Acknowledge {
			return r, c, nil
		}
		return r, c, fmt.Errorf("request %s lists no options; answer --option %s (you performed it) or --option %s", id, item.Acknowledge, item.RejectAll)
	}
	if !slices.Contains(options, option) {
		return r, c, fmt.Errorf("request %s has no option %s; its options: %s", id, option, strings.Join(append(options, item.RejectAll), ", "))
	}
	return r, c, nil
}

func (k *Kernel) AnswerRequest(id, option, text, session string, retyped bool, actor string) (item.Request, error) {
	r, c, err := k.CheckAnswer(id, option, text, session)
	if err != nil {
		return r, err
	}
	proof := item.AnswerProofUnverified
	if c.ProofKind() == workflow.ProofTerminal {
		if !retyped {
			return r, fmt.Errorf("request class %s takes its answer by the terminal proof: retype the request id on the controlling terminal", r.Class)
		}
		proof = item.AnswerProofTerminal
	}
	p := item.RequestAnswered{Request: id, Option: option, Body: text, Proof: proof, Session: session}
	if _, err := k.append(r.Item, item.KindRequestAnswered, actor, p); err != nil {
		return item.Request{}, err
	}
	return k.Request(id)
}

func answeredRefusal(r item.Request, act string) error {
	return fmt.Errorf("request %s was answered at %s; %s", r.ID, stamp(r.AnsweredAt), act)
}

func answerText(option, body string) string {
	if option != "" {
		return option
	}
	if rs := []rune(body); len(rs) > 60 {
		body = string(rs[:60]) + "…"
	}
	return fmt.Sprintf("text %q", body)
}

func stamp(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.UTC().Format(time.RFC3339)
}

func orDash(s *string) string {
	if s == nil || *s == "" {
		return "-"
	}
	return *s
}
