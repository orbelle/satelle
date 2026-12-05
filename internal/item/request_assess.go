package item

import (
	"slices"

	"github.com/bobmcallan/satelle/internal/ledger"
)

func FoldAssessments(rows []Request, assessed []ledger.Event) []Request {
	index := make(map[string]int, len(rows))
	for i, r := range rows {
		index[r.ID] = i
	}
	seen := map[string]bool{}
	for _, e := range assessed {
		var p RequestAssessed
		if e.Kind != KindRequestAssessed || e.Decode(&p) != nil || p.Request == "" {
			continue
		}
		i, ok := index[p.Request]
		if !ok {
			continue
		}
		r := &rows[i]
		if r.Item != e.Item || !r.PerRisk() || RiskRank(p.Risk) < 0 ||
			!slices.Contains([]string{AssessedByGate, AssessedByRaise, AssessedByPerson}, p.By) {
			continue
		}
		first := !seen[r.ID]
		seen[r.ID] = true
		switch p.By {
		case AssessedByGate:
			if !first {
				continue
			}
		case AssessedByRaise:
			if RiskRank(p.Risk) <= RiskRank(r.CurrentRisk()) {
				continue
			}
		}
		kinds, _ := r.KindsForRisk(p.Risk)
		r.Risk, r.RiskReason, r.RiskBy, r.Accept = p.Risk, p.Reason, p.By, kinds
	}
	return rows
}
