package cli

import (
	"context"
	"path"

	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

const checkSubstrateBudgetName = "substrate-budget"

func substrateBudget(r repo, cfg *kernel.Config) ([]kernel.BudgetFinding, error) {
	budgets := cfg.Settings.Substrate
	if !budgets.Enabled() {
		return nil, nil
	}
	rep, err := buildSubstrateReport(targetView{control: r, Tree: r.Tree, Target: reporeg.Self}, cfg)
	if err != nil {
		return nil, err
	}
	var ms []kernel.SubstrateMeasure
	for _, f := range append(append([]kernel.SubstrateFile{}, rep.Skills...), rep.Principles...) {
		ms = append(ms, kernel.SubstrateMeasure{Kind: f.Kind, Subject: f.Path, Bytes: f.Bytes})
	}
	for _, w := range rep.Workflows {
		for _, g := range w.Gates {
			if g.Kind == "" {
				continue
			}
			ms = append(ms, kernel.SubstrateMeasure{Kind: kernel.SubstrateGate, Subject: kernel.SubstrateGate + " " + w.Name + " " + g.Gate, Bytes: g.Bytes})
		}
	}
	for _, h := range rep.SessionStart.Harnesses {
		ms = append(ms, kernel.SubstrateMeasure{Kind: kernel.SubstrateSessionStart, Subject: kernel.SubstrateSessionStart + " " + h.Harness, Bytes: int64(h.Bytes)})
	}
	return budgets.Check(ms), nil
}

func refusedBudget(fs []kernel.BudgetFinding) []kernel.BudgetFinding {
	var out []kernel.BudgetFinding
	for _, f := range fs {
		if f.Refused() {
			out = append(out, f)
		}
	}
	return out
}

func checkSubstrateBudget(ctx context.Context, in *doctorInput) ([]doctorIssue, []string) {
	if in.cfg == nil || in.cfgErr != nil || len(in.cfg.Problems()) > 0 || !in.cfg.Settings.Substrate.Enabled() {
		return nil, nil
	}
	if ctx.Err() != nil {
		return []doctorIssue{{Kind: kindNotChecked, Check: checkSubstrateBudgetName, Problem: errUnchecked.Error()}}, nil
	}
	found, err := substrateBudget(in.r, in.cfg)
	if err != nil {
		return []doctorIssue{{Kind: kindSubstrateBudgetUnreadable, Check: checkSubstrateBudgetName, Problem: err.Error(), Fix: "satelle validate", Resolve: resolveFixItem}}, nil
	}
	settings := path.Join(".satelle", kernel.SettingsFile)
	var issues []doctorIssue
	var notes []string
	for _, f := range found {
		switch f.Verdict {
		case kernel.BudgetOver:
			issues = append(issues, doctorIssue{Kind: kindSubstrateBudgetOver, Check: checkSubstrateBudgetName, Problem: f.String(),
				Fix: "trim the file or load below its limit through a story, or raise [substrate] " + f.Key + " in " + settings, Resolve: resolveFixItem})
		case kernel.BudgetAboveException:
			issues = append(issues, doctorIssue{Kind: kindSubstrateBudgetExceptionGrown, Check: checkSubstrateBudgetName, Problem: f.String(),
				Fix: "trim it back to its exception's size or below through a story; an exception may only shrink", Resolve: resolveFixItem})
		case kernel.BudgetExcepted:
			notes = append(notes, checkSubstrateBudgetName+": "+f.String())
		default:
			notes = append(notes, checkSubstrateBudgetName+": "+f.String()+"; remove the entry from "+settings)
		}
	}
	return issues, notes
}
