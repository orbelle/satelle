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

func (k *Kernel) CheckAnswer(id, option, text, session string, version *int) (item.Request, *workflow.RequestClass, error) {
	r, err := k.Request(id)
	if err != nil {
		return r, nil, err
	}
	c, err := k.checkAnswer(r, option, text, session, version)
	return r, c, err
}

func (k *Kernel) checkAnswer(r item.Request, option, text, session string, version *int) (*workflow.RequestClass, error) {
	id := r.ID
	switch {
	case r.Status == item.RequestStatusWithdrawn:
		return nil, fmt.Errorf("request %s was withdrawn at %s; it takes no answer", id, stamp(r.WithdrawnAt))
	case r.Status == item.RequestStatusAnswered:
		return nil, fmt.Errorf("request %s was answered at %s by %s with %s (event %s); a request takes one answer",
			id, stamp(r.AnsweredAt), orDash(r.AnsweredBy), answerText(r.AnswerOption, r.AnswerBody), r.AnsweredEvent)
	}
	if err := versionRefusal(r, version); err != nil {
		return nil, err
	}
	c, ok := k.RequestClasses[r.Class]
	if !ok {
		return nil, k.undeclaredClass(r.Class)
	}
	if session != "" {
		return c, fmt.Errorf("answering request %s is a person's word; a named session (%s) is an agent: answer from your own terminal with SATELLE_SESSION unset and no --session, or from the herdr Approvals tab", id, session)
	}
	if strings.TrimSpace(k.Identity) == "" {
		return c, errors.New("answering a request needs a satelle login: run satelle login")
	}
	if !k.AddressedTo(r, k.Identity) {
		to := r.Addressee.String()
		if role := r.Addressee.Role(); role != "" {
			to += " (members: " + strings.Join(c.Members(role), ", ") + ")"
		}
		return c, fmt.Errorf("request %s is addressed to %s; %s is not", id, to, k.Identity)
	}
	if (option == "") == (text == "") {
		return c, errors.New("give --option <option id> or --text <text>")
	}
	if option == item.RejectAll {
		return c, nil
	}
	if c.AnswerKind() == workflow.AnswerText {
		if option != "" {
			return c, fmt.Errorf("request %s (class %s) takes a free-text answer (--text) or reject (--option %s)", id, r.Class, item.RejectAll)
		}
		if strings.TrimSpace(text) == "" {
			return c, fmt.Errorf("request %s takes a free-text answer, and the text is empty", id)
		}
		return c, nil
	}
	if text != "" {
		return c, fmt.Errorf("request %s (class %s) takes an option (--option <option id>)", id, r.Class)
	}
	options := item.RequestOptions(r.Body)
	if len(options) == 0 {
		if option == item.Acknowledge {
			return c, nil
		}
		return c, fmt.Errorf("request %s lists no options; answer --option %s (you performed it) or --option %s", id, item.Acknowledge, item.RejectAll)
	}
	if !slices.Contains(options, option) {
		return c, fmt.Errorf("request %s has no option %s; its options: %s", id, option, strings.Join(append(options, item.RejectAll), ", "))
	}
	return c, nil
}

func (k *Kernel) AnswerRequest(id, option, text, session string, version *int, retyped bool, actor string, act *item.ActOutcome) (item.Request, error) {
	got, err := k.requestAppend(id, item.KindRequestAnswered, actor, func(r item.Request) (any, error) {
		c, err := k.checkAnswer(r, option, text, session, version)
		if err != nil {
			return nil, err
		}
		if err := checkAct(r, c, option, act); err != nil {
			return nil, err
		}
		proof := item.AnswerProofUnverified
		if c.ProofKind() == workflow.ProofTerminal {
			if !retyped {
				return nil, fmt.Errorf("request class %s takes its answer by the terminal proof: retype the request id on the controlling terminal", r.Class)
			}
			proof = item.AnswerProofTerminal
		}
		v := r.BodyVersion
		if version != nil {
			v = *version
		}
		p := item.RequestAnswered{Request: id, Option: option, Body: text, Proof: proof, Session: session, Version: v}
		if act != nil {
			p.ActIdentity, p.ActResult = act.Identity, act.Result
		}
		return p, nil
	})
	if err != nil && act != nil {
		return got, fmt.Errorf("the act ran as %s: %s; nothing was appended: %w", act.Identity, act.Result, err)
	}
	return got, err
}

func versionRefusal(r item.Request, version *int) error {
	switch {
	case version == nil:
		return nil
	case *version < 0:
		return errors.New("--version is a body version, 0 or more")
	case *version < r.BodyVersion:
		return fmt.Errorf("request %s was amended at %s to body version %d; you answered version %d: read it again and answer the current version",
			r.ID, stamp(r.AmendedAt), r.BodyVersion, *version)
	case *version > r.BodyVersion:
		return fmt.Errorf("request %s has no body version %d; its current version is %d", r.ID, *version, r.BodyVersion)
	}
	return nil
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
