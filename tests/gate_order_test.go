//go:build integration

package tests

import (
	"fmt"
	"slices"

	"github.com/bobmcallan/satelle/internal/workflow"
)

type gateSlot struct {
	group, index int
	parallel     bool
}

func slotOf(tr *workflow.Transition, gate string) (gateSlot, bool) {
	for g, grp := range tr.Groups {
		if i := slices.Index(grp.Gates, gate); i >= 0 {
			return gateSlot{group: g, index: i, parallel: grp.Mode == workflow.Parallel}, true
		}
	}
	return gateSlot{}, false
}

func runsBefore(tr *workflow.Transition, a, b string) bool {
	sa, okA := slotOf(tr, a)
	sb, okB := slotOf(tr, b)
	if !okA || !okB {
		return false
	}
	if sa.group != sb.group {
		return sa.group < sb.group
	}
	return !sa.parallel && sa.index < sb.index
}

func orderProblems(tr *workflow.Transition, gate string, after, before []string) []string {
	if _, ok := slotOf(tr, gate); !ok {
		return []string{fmt.Sprintf("%s is not on the transition (%v)", gate, tr.Groups)}
	}
	var out []string
	for _, a := range after {
		if _, ok := slotOf(tr, a); !ok {
			out = append(out, fmt.Sprintf("%s is not on the transition (%v)", a, tr.Groups))
		} else if runsBefore(tr, gate, a) {
			out = append(out, fmt.Sprintf("%s runs before %s, want it no earlier (%v)", gate, a, tr.Groups))
		}
	}
	for _, b := range before {
		if _, ok := slotOf(tr, b); !ok {
			out = append(out, fmt.Sprintf("%s is not on the transition (%v)", b, tr.Groups))
		} else if runsBefore(tr, b, gate) {
			out = append(out, fmt.Sprintf("%s runs before %s, want it no earlier (%v)", b, gate, tr.Groups))
		}
	}
	return out
}

func ratesBeforeProblems(tr *workflow.Transition, rater string, judges []string) []string {
	if _, ok := slotOf(tr, rater); !ok {
		return []string{fmt.Sprintf("%s is not on the transition (%v)", rater, tr.Groups)}
	}
	var out []string
	for _, j := range judges {
		if _, ok := slotOf(tr, j); ok && !runsBefore(tr, rater, j) {
			out = append(out, fmt.Sprintf("%s does not finish before %s starts, which its tier picks (%v)", rater, j, tr.Groups))
		}
	}
	return out
}

func seqGroup(gates ...string) workflow.Group {
	return workflow.Group{Mode: workflow.Sequential, Gates: gates}
}

func parGroup(gates ...string) workflow.Group {
	return workflow.Group{Mode: workflow.Parallel, Gates: gates}
}
