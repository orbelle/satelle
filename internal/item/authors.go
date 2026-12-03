package item

import (
	"slices"

	"github.com/bobmcallan/satelle/internal/ledger"
)

type Author struct {
	Principal string   `json:"principal,omitempty"`
	Identity  string   `json:"identity,omitempty"`
	Harnesses []string `json:"harnesses"`
	Roles     []string `json:"roles"`
}

func FoldAuthors(events []ledger.Event) []Author {
	out := []Author{}
	index := map[[2]string]int{}
	for _, e := range events {
		var p struct {
			Origin *ledger.Origin `json:"origin"`
		}
		if e.Decode(&p) != nil || p.Origin == nil {
			continue
		}
		o := p.Origin
		if o.Identity == "" && o.Principal == "" {
			continue
		}
		key := [2]string{o.Principal, o.Identity}
		i, ok := index[key]
		if !ok {
			i = len(out)
			index[key] = i
			out = append(out, Author{Principal: o.Principal, Identity: o.Identity, Harnesses: []string{}, Roles: []string{}})
		}
		a := &out[i]
		if o.Harness != "" && !slices.Contains(a.Harnesses, o.Harness) {
			a.Harnesses = append(a.Harnesses, o.Harness)
			slices.Sort(a.Harnesses)
		}
		if o.Role != "" && !slices.Contains(a.Roles, o.Role) {
			a.Roles = append(a.Roles, o.Role)
			slices.Sort(a.Roles)
		}
	}
	return out
}
