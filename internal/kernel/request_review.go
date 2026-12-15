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

func (k *Kernel) reviewChecks(ctx context.Context, c *workflow.RequestClass, s reviewSubject) error {
	names := c.ReviewChecks()
	if len(names) == 0 {
		return nil
	}
	it, err := k.Get(s.Item)
	if err != nil {
		return err
	}
	bound := k.CheckTimeout
	if d, err := c.Review.Gate().Bound(); err == nil && d > 0 {
		bound = d
	}
	for _, name := range names {
		sk, ok := k.Skills[name]
		if !ok {
			return fmt.Errorf("request class %q's [review] check %s could not be run: no check skill %q is in skills/; the %s was refused and nothing was appended",
				c.Name, name, name, s.Verb)
		}
		env := gate.CheckEnv{
			Item: s.Item, From: it.Status, To: it.Status,
			Substrate: k.SubstrateDir(), SkillDir: sk.Dir, Redact: k.Redact,
			Request: &gate.CheckRequest{ID: s.Request, Class: c.Name, Addressee: s.Addressee, Body: s.Text},
		}
		code, out, err := gate.RunCheckCode(ctx, sk.Script, k.Dir, env, bound)
		if err != nil {
			return fmt.Errorf("request class %q's [review] check %s could not be run: %v; the %s was refused and nothing was appended",
				c.Name, name, err, s.Verb)
		}
		if code != 0 {
			return fmt.Errorf("request class %q's [review] check %s refused the %s (exit %d); nothing was appended:\n%s",
				c.Name, name, s.Verb, code, strings.TrimRight(out, "\n"))
		}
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
