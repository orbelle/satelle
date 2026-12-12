package kernel

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/judgequota"
	"github.com/bobmcallan/satelle/internal/workflow"
)

const assessGateName = "assess"

type Assessment struct {
	Ran      bool
	Recorded bool
	Risk     string
	Why      string
}

func (k *Kernel) assessOpened(ctx context.Context, r item.Request, c *workflow.RequestClass, actor string) Assessment {
	out := Assessment{Ran: true}
	g := c.Assess.Gate()
	res, why := k.runRequestGate(ctx, r.Item, c, assessGateName, g, assessLead(r))
	if why != "" {
		out.Why = why
		return out
	}
	if res.Result != gate.Accept {
		out.Why = fmt.Sprintf("the gate's result was %s: %s", res.Result, firstLine(res.Notes))
		return out
	}
	risk, model := assessedRisk(res)
	if item.RiskRank(risk) < 0 {
		out.Why = fmt.Sprintf("the verdict's class %q is not a risk (%s)", risk, strings.Join(item.Risks, ", "))
		return out
	}
	_, err := k.requestAppend(r.ID, item.KindRequestAssessed, actor, func(cur item.Request) (any, error) {
		if !cur.Open() {
			return nil, fmt.Errorf("request %s is %s", cur.ID, cur.Status)
		}
		if cur.RiskBy != "" {
			return nil, fmt.Errorf("request %s was already assessed (%s by %s)", cur.ID, cur.Risk, cur.RiskBy)
		}
		kinds, _ := cur.KindsForRisk(risk)
		return item.RequestAssessed{Request: cur.ID, Risk: risk, Reason: res.Notes, By: item.AssessedByGate,
			Binding: res.Binding, Skill: g.Skill, Model: model, Accept: kinds}, nil
	})
	if err != nil {
		out.Why = err.Error()
		return out
	}
	out.Recorded, out.Risk = true, risk
	return out
}

func (k *Kernel) runRequestGate(ctx context.Context, itemID string, c *workflow.RequestClass, name string, g workflow.Gate, lead string) (gate.Result, string) {
	if k.Dispatcher == nil {
		return gate.Result{}, "no agent dispatcher is configured"
	}
	it, events, err := k.load(itemID)
	if err != nil {
		return gate.Result{}, err.Error()
	}
	run := gate.Run{
		Item: it, From: it.Status, To: it.Status,
		Workflow:     &workflow.Workflow{Name: "request class " + c.Name, Gates: map[string]workflow.Gate{name: g}},
		Skills:       k.Skills,
		Agents:       k.Agents,
		Dispatcher:   k.Dispatcher,
		Dir:          k.Dir,
		Substrate:    k.SubstrateDir(),
		CheckTimeout: k.CheckTimeout,
		Logs:         k.Logs,
		Redact:       k.Redact,
		Guard:        k.Guard,
		Lead:         lead,
		ReadOnly:     k.Settings.Dispatch.ReadBoundDirs(),
	}
	if k.QuotaFile != "" {
		run.Quota = &judgequota.Book{Path: k.QuotaFile, Now: k.Now, Cooldown: k.CapacityCooldown}
	}
	tree, err := os.MkdirTemp("", "satelle-"+name+"-tree-")
	if err != nil {
		return gate.Result{}, "the judge's empty work tree could not be made: " + err.Error()
	}
	defer os.RemoveAll(tree)
	rec, err := k.targetRecord(it, events, recordPointers, worktree{dir: tree})
	if err != nil {
		return gate.Result{}, "the item's record could not be written: " + err.Error()
	}
	defer rec.Close()
	run.Record, run.RecordDir, run.Scratch = rec.Section, rec.Dir, rec.Scratch
	run.Worktree, run.TargetEnv = tree, k.Settings.Dispatch.TargetEnv
	if d, _ := g.Bound(); d > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}
	res := run.Gate(ctx, name)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return res, fmt.Sprintf("the gate timed out after %s", g.Timeout)
	}
	return res, ""
}

func assessedRisk(res gate.Result) (string, string) {
	if len(res.Members) == 0 {
		return res.Class, res.Model
	}
	risk := ""
	models := make([]string, 0, len(res.Members))
	for _, m := range res.Members {
		models = append(models, m.Model)
		if m.Result == gate.Accept && item.RiskRank(m.Class) > item.RiskRank(risk) {
			risk = m.Class
		}
	}
	return risk, strings.Join(models, ",")
}

func assessLead(r item.Request) string {
	var b strings.Builder
	session := r.OpenedOrigin.Session
	if session == "" {
		session = "-"
	}
	fmt.Fprintf(&b, "Assess the risk of request %s (class %s) on item %s, opened by session %s.\n", r.ID, r.Class, r.Item, session)
	b.WriteString("The risk you name decides which kinds of answer the request accepts:\n")
	for _, risk := range item.Risks {
		kinds, _ := r.KindsForRisk(risk)
		fmt.Fprintf(&b, "- %s: %s\n", risk, strings.Join(kinds, ", "))
	}
	fmt.Fprintf(&b, "\nThe request's body:\n%s\n", strings.TrimRight(r.Body, "\n"))
	b.WriteString("\nAccept to record a risk, naming it in the verdict object's \"class\" as \"low\", \"medium\" or \"high\", ")
	b.WriteString("with notes giving the reason: {\"verdict\":\"accept\",\"notes\":\"...\",\"class\":\"low\"|\"medium\"|\"high\"}. ")
	b.WriteString("Reject to leave the request at high, its default.")
	return b.String()
}

func (k *Kernel) RaiseRisk(id, risk, reason, session, actor string) (item.Request, error) {
	return k.assessBy(id, risk, reason, session, actor, item.AssessedByRaise)
}

func (k *Kernel) RateRisk(id, risk, reason, session, actor string) (item.Request, error) {
	return k.assessBy(id, risk, reason, session, actor, item.AssessedByPerson)
}

func (k *Kernel) assessBy(id, risk, reason, session, actor, by string) (item.Request, error) {
	return k.requestAppend(id, item.KindRequestAssessed, actor, func(r item.Request) (any, error) {
		if err := openStatusRefusal(r); err != nil {
			return nil, err
		}
		if !r.PerRisk() {
			return nil, fmt.Errorf("request %s (class %s) was opened with accept as a list, not per risk; its risk cannot be raised or rated, and nothing was appended", r.ID, r.Class)
		}
		if strings.TrimSpace(reason) == "" {
			return nil, errors.New("--reason is required: why the request carries this risk")
		}
		if item.RiskRank(risk) < 0 {
			return nil, fmt.Errorf("risk %q is not a risk; risks: %s", risk, strings.Join(item.Risks, ", "))
		}
		verb := "raising"
		if by == item.AssessedByPerson {
			verb = "rating"
			if session != "" {
				return nil, fmt.Errorf("rating a request's risk is a person's word; a named session (%s) is an agent: rate from your own terminal with SATELLE_SESSION unset and no --session", session)
			}
		}
		if strings.TrimSpace(k.Identity) == "" {
			return nil, fmt.Errorf("%s a request's risk needs a satelle login: run satelle login", verb)
		}
		if cur := r.CurrentRisk(); by == item.AssessedByRaise && item.RiskRank(risk) <= item.RiskRank(cur) {
			return nil, fmt.Errorf("request %s is at risk %s; %s is not higher, and a raise records only a higher risk; nothing was appended", r.ID, cur, risk)
		}
		kinds, _ := r.KindsForRisk(risk)
		return item.RequestAssessed{Request: r.ID, Risk: risk, Reason: reason, By: by, Session: session, Accept: kinds}, nil
	})
}
