package kernel

import (
	"context"
	"fmt"
	"strings"

	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/workflow"
)

const reviewGateName = "review"

const (
	reviewOpening   = "opening"
	reviewAmendment = "amendment"
	reviewNote      = "note"
)

type reviewSubject struct {
	Verb      string
	Item      string
	ItemTitle string
	Request   string
	Session   string
	Addressee item.Addressee
	Current   string
	Text      string
}

func (k *Kernel) reviewChange(ctx context.Context, c *workflow.RequestClass, s reviewSubject) error {
	g := c.Review.Gate()
	res, why := k.runRequestGate(ctx, s.Item, c, reviewGateName, g, reviewLead(c, s))
	if why == "" && res.Result != gate.Accept && res.Result != gate.Reject {
		why = fmt.Sprintf("the gate's result was %s: %s", res.Result, strings.TrimSpace(res.Notes))
	}
	if why != "" {
		return fmt.Errorf("request class %q's [review] gate (skill %s, %s) could not be run: %s; the %s was refused and nothing was appended, so no request reaches a person unreviewed",
			c.Name, g.Skill, reviewJudges(g), why, s.Verb)
	}
	if res.Result == gate.Reject {
		binding := res.Binding
		if binding == "" {
			binding = reviewJudges(g)
		}
		return fmt.Errorf("request class %q's [review] gate (skill %s, %s) refused the %s; nothing was appended:\n%s",
			c.Name, g.Skill, binding, s.Verb, strings.TrimRight(res.Notes, "\n"))
	}
	return nil
}

func reviewJudges(g workflow.Gate) string {
	if len(g.Panel) > 0 {
		return "panel " + strings.Join(g.Panel, ", ")
	}
	return "agent " + g.Agent
}

func reviewLead(c *workflow.RequestClass, s reviewSubject) string {
	var b strings.Builder
	session := s.Session
	if session == "" {
		session = "-"
	}
	switch s.Verb {
	case reviewAmendment:
		fmt.Fprintf(&b, "Review the new body that session %s is about to give request %s (class %s) on item %s, addressed to %s.\n", session, s.Request, c.Name, s.Item, s.Addressee)
		fmt.Fprintf(&b, "\nThe request's current body:\n%s\n", strings.TrimRight(s.Current, "\n"))
		fmt.Fprintf(&b, "\nThe new body:\n%s\n", strings.TrimRight(s.Text, "\n"))
	case reviewNote:
		fmt.Fprintf(&b, "Review the note that session %s is about to add to request %s (class %s) on item %s, addressed to %s.\n", session, s.Request, c.Name, s.Item, s.Addressee)
		fmt.Fprintf(&b, "\nThe request's body:\n%s\n", strings.TrimRight(s.Current, "\n"))
		fmt.Fprintf(&b, "\nThe note:\n%s\n", strings.TrimRight(s.Text, "\n"))
	default:
		fmt.Fprintf(&b, "Review the request that session %s is about to open on item %s (class %s, %q), addressed to %s.\n", session, s.Item, c.Name, s.ItemTitle, s.Addressee)
		fmt.Fprintf(&b, "\nThe request's body:\n%s\n", strings.TrimRight(s.Text, "\n"))
	}
	b.WriteString("\nJudge it as your skill directs. Accept to let it through: {\"verdict\":\"accept\",\"notes\":\"...\"}. ")
	b.WriteString("Reject to refuse it, with notes saying why: satelle prints them to whoever tried it and appends nothing.")
	return b.String()
}
