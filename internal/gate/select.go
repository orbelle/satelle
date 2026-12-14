package gate

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/judgequota"
	"github.com/bobmcallan/satelle/internal/workflow"
)

const (
	ReasonRequested  = "requested"
	ReasonConfigured = "configured order"
	ReasonCarried    = "carried"
)

type Selection struct {
	Slot      string         `json:"slot"`
	Tier      string         `json:"tier"`
	Eligible  []string       `json:"eligible"`
	Requested string         `json:"requested,omitempty"`
	Chosen    string         `json:"chosen,omitempty"`
	Harness   string         `json:"harness,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	Tried     []SelectionTry `json:"tried,omitempty"`
}

type SelectionTry struct {
	Binding       string    `json:"binding"`
	Command       string    `json:"command,omitempty"`
	Model         string    `json:"model,omitempty"`
	Error         string    `json:"error"`
	Skipped       bool      `json:"skipped,omitempty"`
	QuotaUntil    time.Time `json:"quota_until,omitzero"`
	CapacityUntil time.Time `json:"capacity_until,omitzero"`
}

func (t *SelectionTry) remember(e judgequota.Entry) {
	if e.Cause == judgequota.CauseCapacity {
		t.CapacityUntil = e.Until
	} else {
		t.QuotaUntil = e.Until
	}
}

func candidates(slot []string, requested string) []string {
	out := make([]string, 0, len(slot)+1)
	if requested != "" {
		out = append(out, requested)
	}
	for _, b := range slot {
		if !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	return out
}

func (r Run) selectOne(ctx context.Context, gateName string, skill workflow.Skill, rest string, limit time.Duration, source string) Result {
	requested := r.Prefer[gateName]
	sel := &Selection{Slot: gateName, Tier: r.tier, Eligible: slices.Clone(r.slot), Requested: requested}
	if requested != "" && !slices.Contains(r.slot, requested) {
		return Result{Result: Error, Binding: requested, Selection: sel,
			Notes: fmt.Sprintf("requested judge %q is not eligible for gate %s at tier %s (eligible: %s); nothing was dispatched",
				requested, gateName, r.tier, strings.Join(r.slot, ", "))}
	}
	var unasked []string
	var spent Result
	for _, name := range candidates(r.slot, requested) {
		b, ok := r.Agents[name]
		if !ok {
			sel.Tried = append(sel.Tried, SelectionTry{Binding: name, Error: "not in the agents catalog"})
			unasked = append(unasked, fmt.Sprintf("%s is not in the agents catalog", name))
			continue
		}
		b.Name = name
		if r.Quota != nil {
			if e, skip := r.Quota.Until(name); skip {
				why := "out of quota"
				if e.Cause == judgequota.CauseCapacity {
					why = "no capacity"
				}
				t := SelectionTry{Binding: name, Command: b.Command, Model: b.Model, Skipped: true,
					Error: fmt.Sprintf("skipped: %s until %s", why, e.Until.UTC().Format(time.RFC3339))}
				t.remember(e)
				sel.Tried = append(sel.Tried, t)
				unasked = append(unasked, fmt.Sprintf("%s %s", name, t.Error))
				continue
			}
		}
		res := r.ask(ctx, b, skill, r.judgePrompt(rest, b.Brief), limit, source)
		res.TokensIn += spent.TokensIn
		res.TokensOut += spent.TokensOut
		res.dispatched += spent.dispatched
		if res.dispatchFailed && ctx.Err() == nil {
			t := SelectionTry{Binding: name, Command: res.Command, Model: res.Model, Error: res.Notes}
			if r.Quota != nil {
				if e, ok := r.Quota.Refused(name, res.Notes); ok {
					t.remember(e)
				}
			}
			sel.Tried = append(sel.Tried, t)
			unasked = append(unasked, advise(name, res))
			spent = res
			continue
		}
		if !res.dispatchFailed && !res.timedOut && r.Quota != nil {
			r.Quota.Answered(name)
		}
		sel.Chosen, sel.Harness = name, agent.Preset(b)
		switch {
		case len(sel.Tried) > 0:
			var gone []string
			for _, t := range sel.Tried {
				gone = append(gone, fmt.Sprintf("%s unavailable: %s", t.Binding, t.Error))
			}
			sel.Reason = strings.Join(gone, "; ") + "; next eligible"
		case requested != "":
			sel.Reason = ReasonRequested
		default:
			sel.Reason = ReasonConfigured
		}
		res.Selection = sel
		res.Notes = joinNotes(fmt.Sprintf("slot %s (tier %s): %s judged (%s)", gateName, r.tier, name, sel.Reason), res.Notes)
		return res
	}
	return Result{Result: Error, Binding: strings.Join(sel.Eligible, ","), Selection: sel,
		TokensIn: spent.TokensIn, TokensOut: spent.TokensOut, dispatched: spent.dispatched,
		Notes: fmt.Sprintf("slot %s (tier %s): no eligible judge could be asked; the move is refused without a verdict\n%s",
			gateName, r.tier, strings.Join(unasked, "\n"))}
}

func (r Run) selectionCarries(gateName string, p Result) bool {
	if (p.Selection != nil) != (len(r.slot) > 0) {
		return false
	}
	if p.Selection == nil {
		return r.Prefer[gateName] == ""
	}
	if !slices.Equal(p.Selection.Eligible, r.slot) {
		return false
	}
	want := r.Prefer[gateName]
	return want == "" || p.Selection.Chosen == want
}
