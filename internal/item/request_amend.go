package item

import (
	"time"

	"github.com/bobmcallan/satelle/internal/ledger"
)

func FoldAmendments(rows []Request, amended []ledger.Event) []Request {
	index := make(map[string]int, len(rows))
	for i, r := range rows {
		index[r.ID] = i
	}
	bodies := map[string][]string{}
	times := map[string][]time.Time{}
	for _, e := range amended {
		var p RequestAmended
		if e.Kind != KindRequestAmended || e.Decode(&p) != nil || p.Request == "" {
			continue
		}
		i, ok := index[p.Request]
		if !ok {
			continue
		}
		r := &rows[i]
		if r.Item != e.Item {
			continue
		}
		if (r.firstAnsweredAt != nil && !e.At.Before(*r.firstAnsweredAt)) || (r.WithdrawnAt != nil && !e.At.Before(*r.WithdrawnAt)) {
			continue
		}
		if _, ok := bodies[r.ID]; !ok {
			bodies[r.ID], times[r.ID] = []string{r.Body}, []time.Time{r.OpenedAt}
		}
		bodies[r.ID], times[r.ID] = append(bodies[r.ID], p.Body), append(times[r.ID], e.At)
		at := e.At
		r.Body, r.AmendedAt = p.Body, &at
		r.Amendments++
		r.BodyVersion = r.Amendments
	}
	for i := range rows {
		r := &rows[i]
		bs := bodies[r.ID]
		if r.AnswerVersion == nil || len(bs) == 0 {
			continue
		}
		v := *r.AnswerVersion
		if v < 0 || v >= len(bs) {
			continue
		}
		r.Body, r.Amendments, r.BodyVersion, r.AmendedAt = bs[v], v, v, nil
		if v > 0 {
			at := times[r.ID][v]
			r.AmendedAt = &at
		}
	}
	return rows
}
