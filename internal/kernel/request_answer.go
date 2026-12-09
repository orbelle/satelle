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
	c, err := k.checkAnswerable(r, item.AcceptPerson, "a person's", version)
	if err != nil {
		return c, err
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
	return c, checkAnswerBody(r, c, option, text)
}

func (k *Kernel) checkAnswerable(r item.Request, kind, what string, version *int) (*workflow.RequestClass, error) {
	c, ok := k.RequestClasses[r.Class]
	if !ok {
		if err := answerableRefusal(r, nil); err != nil {
			return nil, err
		}
		return nil, k.undeclaredClass(r.Class)
	}
	if err := answerableRefusal(r, c); err != nil {
		return nil, err
	}
	if err := versionRefusal(r, version); err != nil {
		return nil, err
	}
	if !item.AcceptsKind(r, kind) {
		return c, acceptRefusal(r, c, kind, what)
	}
	return c, nil
}

func (k *Kernel) checkAgentAnswer(r item.Request, kind, what, verb, option, text, session string, version *int) (*workflow.RequestClass, error) {
	c, err := k.checkAnswerable(r, kind, what, version)
	if err != nil {
		return c, err
	}
	if session == "" {
		return c, fmt.Errorf("satelle request %s is an agent's verb: name the session (--session <session>); a person answers with satelle request answer", verb)
	}
	if strings.TrimSpace(k.Identity) == "" {
		return c, errors.New("recording an answer needs a satelle login: run satelle login")
	}
	return c, checkAnswerBody(r, c, option, text)
}

func openStatusRefusal(r item.Request) error {
	switch r.Status {
	case item.RequestStatusWithdrawn:
		return fmt.Errorf("request %s was withdrawn at %s; it is no longer open", r.ID, stamp(r.WithdrawnAt))
	case item.RequestStatusAnswered, item.RequestStatusActioned:
		return answeredRefusal(r, "it is no longer open")
	}
	return nil
}

func answerableRefusal(r item.Request, c *workflow.RequestClass) error {
	switch r.Status {
	case item.RequestStatusWithdrawn:
		return fmt.Errorf("request %s was withdrawn at %s; it takes no answer", r.ID, stamp(r.WithdrawnAt))
	case item.RequestStatusActioned:
		return fmt.Errorf("request %s was actioned at %s by %s (event %s) on answer %s; its answer can no longer change, and nothing was appended",
			r.ID, stamp(r.ActionedAt), orDash(r.ActionedBy), r.ActionedEvent, r.ActionedAnswer)
	case item.RequestStatusAnswered:
		if script := actScript(r, c); script != "" {
			return fmt.Errorf("request %s (class %s) declares act %s; its first answer (event %s, %s) holds, so a further answer is refused before any script runs, and nothing was appended",
				r.ID, r.Class, script, r.AnsweredEvent, answerText(r.AnswerOption, r.AnswerBody))
		}
	}
	return nil
}

func actScript(r item.Request, c *workflow.RequestClass) string {
	switch {
	case r.Act != nil:
		return r.Act.Script
	case c != nil && c.DeclaresAct():
		return actRow(c, r.Body).Script
	}
	return ""
}

// CLIOnlyAnswer says why r's answer can only be made with satelle request
// answer, which a satelled answer call cannot do at once: a class act script
// runs (up to its timeout) before the answer, a [review] gate, or the
// terminal proof's retype on a controlling terminal. "" when none applies.
func (k *Kernel) CLIOnlyAnswer(r item.Request, c *workflow.RequestClass) string {
	switch {
	case actScript(r, c) != "":
		return "declares act " + actScript(r, c)
	case c.DeclaresReview():
		return "declares [review]"
	case c != nil && c.ProofKind() == workflow.ProofTerminal:
		return "takes the terminal proof (it needs a controlling terminal)"
	}
	return ""
}

func acceptRefusal(r item.Request, c *workflow.RequestClass, kind, what string) error {
	var kinds []string
	for _, kind := range item.AcceptKinds {
		if item.AcceptsKind(r, kind) {
			kinds = append(kinds, kind)
		}
	}
	class := r.Class
	if r.PerRisk() {
		class += ", risk " + r.CurrentRisk()
	}
	err := fmt.Sprintf("request %s (class %s) accepts %s; %s answer is not one of them, and nothing was appended",
		r.ID, class, strings.Join(kinds, ", "), what)
	if classAccepts(c, r, kind) {
		err += fmt.Sprintf("; class %s now accepts %s, but a request keeps the kinds stamped when it opened: withdraw it (satelle request withdraw %s) and re-open it for the class's accept to apply",
			r.Class, kind, r.ID)
	}
	return errors.New(err)
}

func classAccepts(c *workflow.RequestClass, r item.Request, kind string) bool {
	if c == nil {
		return false
	}
	kinds := c.AcceptedKinds()
	if c.Accept.PerRisk() && r.PerRisk() {
		kinds = c.Accept.KindsByRisk()[r.CurrentRisk()]
	}
	return slices.Contains(kinds, kind)
}

func checkAnswerBody(r item.Request, c *workflow.RequestClass, option, text string) error {
	id := r.ID
	if (option == "") == (text == "") {
		return errors.New("give --option <option id> or --text <text>")
	}
	if option == item.RejectAll {
		return nil
	}
	if c.AnswerKind() == workflow.AnswerText {
		if option != "" {
			return fmt.Errorf("request %s (class %s) takes a free-text answer (--text) or reject (--option %s)", id, r.Class, item.RejectAll)
		}
		if strings.TrimSpace(text) == "" {
			return fmt.Errorf("request %s takes a free-text answer, and the text is empty", id)
		}
		return nil
	}
	if text != "" {
		return fmt.Errorf("request %s (class %s) takes an option (--option <option id>)", id, r.Class)
	}
	options := item.RequestOptions(r.Body)
	if len(options) == 0 {
		if option == item.Acknowledge {
			return nil
		}
		return fmt.Errorf("request %s lists no options; answer --option %s (you performed it) or --option %s", id, item.Acknowledge, item.RejectAll)
	}
	if !slices.Contains(options, option) {
		return fmt.Errorf("request %s has no option %s; its options: %s", id, option, strings.Join(append(options, item.RejectAll), ", "))
	}
	return nil
}

func (k *Kernel) AnswerRequest(id, option, text, comment, session string, version *int, retyped bool, actor string, act *item.ActOutcome) (item.Request, error) {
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
		p := item.RequestAnswered{Request: id, Option: option, Body: text, Comment: answerComment(comment), Proof: proof, Session: session, Version: answerVersion(r, version)}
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

func (k *Kernel) RelayAnswer(id, option, text, comment, source, link, session string, version *int, actor string) (item.Request, error) {
	if strings.TrimSpace(source) == "" {
		return item.Request{}, errors.New("--source is required: a label naming where the person gave the answer, such as chat, mcp or slack")
	}
	return k.requestAppend(id, item.KindRequestAnswered, actor, func(r item.Request) (any, error) {
		if _, err := k.checkAgentAnswer(r, item.AcceptRelayed, "a relayed", "relay", option, text, session, version); err != nil {
			return nil, err
		}
		return item.RequestAnswered{Request: id, Option: option, Body: text, Comment: answerComment(comment), Proof: item.AnswerProofRelayed,
			Source: source, Link: link, Session: session, Version: answerVersion(r, version)}, nil
	})
}

func (k *Kernel) IndependentAnswer(id, option, text, comment, reasoning, session string, version *int, actor string) (item.Request, error) {
	if strings.TrimSpace(reasoning) == "" {
		return item.Request{}, errors.New("--reasoning is required: the name of an attachment on the request's item that holds the reasoning")
	}
	return k.requestAppend(id, item.KindRequestAnswered, actor, func(r item.Request) (any, error) {
		if _, err := k.checkAgentAnswer(r, item.AcceptIndependent, "an independent", "independent", option, text, session, version); err != nil {
			return nil, err
		}
		ok, err := k.itemHasAttachment(r.Item, reasoning)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("request %s is on %s, which has no attachment %q; attach the reasoning to the item first", id, r.Item, reasoning)
		}
		return item.RequestAnswered{Request: id, Option: option, Body: text, Comment: answerComment(comment), Proof: item.AnswerProofIndependent,
			Reasoning: reasoning, Session: session, Version: answerVersion(r, version)}, nil
	})
}

func (k *Kernel) itemHasAttachment(itemID, name string) (bool, error) {
	_, events, err := k.load(itemID)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(item.FoldAttachments(events), func(a item.Attachment) bool { return a.Name == name }), nil
}

func answerComment(comment string) string {
	if strings.TrimSpace(comment) == "" {
		return ""
	}
	return comment
}

func answerVersion(r item.Request, version *int) int {
	if version != nil {
		return *version
	}
	return r.BodyVersion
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
	if r.Status == item.RequestStatusActioned {
		return fmt.Errorf("request %s was actioned at %s (event %s); %s", r.ID, stamp(r.ActionedAt), r.ActionedEvent, act)
	}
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
