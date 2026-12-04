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

const BoardOther = "other"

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
		for _, w := range flows {
			for _, s := range w.StateOrder() {
				if !slices.Contains(names, s) {
					names = append(names, s)
				}
			}
		}
	}
	column := func(it item.Item, w *workflow.Workflow) string {
		if w == nil {
			if slices.Contains(names, it.Status) {
				return it.Status
			}
			return BoardOther
		}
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
		w, err := r.ItemWorkflow(it)
		if err != nil {
			w = nil
		}
		c := column(it, w)
		byName[c] = append(byName[c], it)
	}
	if len(byName[BoardOther]) > 0 && !slices.Contains(names, BoardOther) {
		names = append(names, BoardOther)
	}
	cols := make([]BoardColumn, 0, len(names))
	for _, n := range names {
		its := byName[n]
		sort.SliceStable(its, func(i, j int) bool { return its[i].UpdatedAt.After(its[j].UpdatedAt) })
		cols = append(cols, BoardColumn{Name: n, Items: its})
	}
	return cols
}
