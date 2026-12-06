package kernel

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/workflow"
)

const (
	BoardOther      = "other"
	BoardUnresolved = "unresolved"
)

type BoardSettings struct {
	Phases []string `toml:"phases"`
}

func (b BoardSettings) problems() []error {
	var errs []error
	seen := map[string]bool{}
	for i, p := range b.Phases {
		switch {
		case strings.TrimSpace(p) == "":
			errs = append(errs, fmt.Errorf("%s [board] phases: entry %d is blank", config.ConfigName, i+1))
		case p == BoardOther:
			errs = append(errs, fmt.Errorf("%s [board] phases: entry %d is %q, the column for stories in no listed phase", config.ConfigName, i+1, BoardOther))
		case p == BoardUnresolved:
			errs = append(errs, fmt.Errorf("%s [board] phases: entry %d is %q, the column for items whose workflow does not resolve", config.ConfigName, i+1, BoardUnresolved))
		case seen[p]:
			errs = append(errs, fmt.Errorf("%s [board] phases: %q is listed twice", config.ConfigName, p))
		}
		seen[p] = true
	}
	return errs
}

type BoardColumn struct {
	Name  string      `json:"name"`
	Items []item.Item `json:"-"`
}

func (k *Kernel) Board(items []item.Item) []BoardColumn {
	return Board(items, k.Settings.Board.Phases, k.Resolver())
}

func Board(items []item.Item, phases []string, r Resolver) []BoardColumn {
	var names []string
	if len(phases) > 0 {
		names = slices.Clone(phases)
	} else {
		var flows []*workflow.Workflow
		for _, it := range items {
			if w, err := r.ItemWorkflow(it); err == nil && !slices.Contains(flows, w) {
				flows = append(flows, w)
			}
		}
		sort.Slice(flows, func(i, j int) bool { return flows[i].Name < flows[j].Name })
		names = workflow.BoardOrder(flows)
	}
	column := func(it item.Item, w *workflow.Workflow) string {
		st, ok := w.States[it.Status]
		if !ok {
			return BoardOther
		}
		if len(phases) == 0 {
			return it.Status
		}
		if slices.Contains(phases, st.Phase) {
			return st.Phase
		}
		return BoardOther
	}
	byName := map[string][]item.Item{}
	for _, it := range items {
		c := BoardUnresolved
		if w, err := r.ItemWorkflow(it); err == nil {
			c = column(it, w)
		}
		byName[c] = append(byName[c], it)
	}
	for _, last := range []string{BoardOther, BoardUnresolved} {
		if len(byName[last]) > 0 && !slices.Contains(names, last) {
			names = append(names, last)
		}
	}
	cols := make([]BoardColumn, 0, len(names))
	for _, n := range names {
		its := byName[n]
		sort.SliceStable(its, func(i, j int) bool { return its[i].UpdatedAt.After(its[j].UpdatedAt) })
		cols = append(cols, BoardColumn{Name: n, Items: its})
	}
	return cols
}
