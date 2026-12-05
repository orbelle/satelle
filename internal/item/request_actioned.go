package item

import "github.com/bobmcallan/satelle/internal/ledger"

type RequestActioned struct {
	Request string `json:"request"`
	Answer  string `json:"answer"`
	Session string `json:"session"`
}

func RequestAnswerEvents(r Request, answered []ledger.Event) []string {
	var out []string
	for _, e := range answered {
		if p, _, ok := decodeAnswered(e); ok && p.Request == r.ID && e.Item == r.Item {
			out = append(out, e.ID)
		}
	}
	return out
}
