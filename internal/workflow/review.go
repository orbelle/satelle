package workflow

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/bobmcallan/satelle/internal/item"
)

type Review struct {
	TierTag string                         `toml:"tier_tag"`
	Panels  map[string]map[string][]string `toml:"panels"`
	Select  map[string]map[string][]string `toml:"select"`
}

func (r Review) Resolve(name string, g Gate, tiers []string) (Gate, string, error) {
	panels, isPanel := r.Panels[name]
	slots, isSlot := r.Select[name]
	if r.TierTag == "" || (!isPanel && !isSlot) || len(tiers) == 0 {
		return g, "", nil
	}
	if len(tiers) > 1 {
		return g, "", fmt.Errorf("item carries more than one %s tag (%s); [review] picks one panel or slot per tier", r.TierTag, strings.Join(tiers, ", "))
	}
	if slot, ok := slots[tiers[0]]; ok && len(slot) > 0 {
		out := g
		out.Agent = slot[0]
		out.Panel = nil
		return out, tiers[0], nil
	}
	panel, ok := panels[tiers[0]]
	if !ok {
		return g, "", nil
	}
	out := g
	out.Agent = ""
	out.Panel = slices.Clone(panel)
	if out.Combine == "" {
		out.Combine = CombineAll
	}
	return out, tiers[0], nil
}

func (r Review) Tiers(tags []string) []string {
	var tiers []string
	if r.TierTag == "" {
		return nil
	}
	for _, t := range tags {
		if k, v, ok := item.TagKV(t); ok && k == r.TierTag && !slices.Contains(tiers, v) {
			tiers = append(tiers, v)
		}
	}
	return tiers
}

func (r Review) Eligible(name, tier string) []string {
	if r.TierTag == "" || tier == "" {
		return nil
	}
	return slices.Clone(r.Select[name][tier])
}

func (r Review) Agents(name string) []string {
	return union(r.Panels[name])
}

func (r Review) SelectAgents(name string) []string {
	return union(r.Select[name])
}

func union(tiers map[string][]string) []string {
	var out []string
	for _, list := range tiers {
		for _, a := range list {
			if !slices.Contains(out, a) {
				out = append(out, a)
			}
		}
	}
	sort.Strings(out)
	return out
}

func (r Review) Empty() bool {
	return r.TierTag == "" && len(r.Panels) == 0 && len(r.Select) == 0
}

func (r Review) With(part Review) Review {
	if part.Empty() {
		return r
	}
	out := Review{TierTag: r.TierTag}
	if part.TierTag != "" {
		out.TierTag = part.TierTag
	}
	out.Panels = merged(r.Panels, part.Panels, part.Select)
	out.Select = merged(r.Select, part.Select, part.Panels)
	return out
}

func merged(shared, part, other map[string]map[string][]string) map[string]map[string][]string {
	out := map[string]map[string][]string{}
	for g, tiers := range shared {
		if _, moved := other[g]; !moved {
			out[g] = tiers
		}
	}
	for g, tiers := range part {
		out[g] = tiers
	}
	if len(out) == 0 && len(shared)+len(part) == 0 {
		return nil
	}
	return out
}

func (r Review) Validate(file string, gate func(name string) (found, check bool), agent AgentLookup) []error {
	var errs []error
	tag := strings.TrimSpace(r.TierTag)
	switch {
	case len(r.Panels) > 0 && tag == "":
		errs = append(errs, fmt.Errorf("%s: [review] panels are set but tier_tag is not", file))
	case len(r.Select) > 0 && tag == "":
		errs = append(errs, fmt.Errorf("%s: [review] select is set but tier_tag is not", file))
	case r.TierTag != "" && tag == "":
		errs = append(errs, fmt.Errorf("%s: [review] tier_tag is blank", file))
	case strings.Contains(tag, ":"):
		errs = append(errs, fmt.Errorf("%s: [review] tier_tag %q holds ':', which separates a tag's key from its value", file, r.TierTag))
	}
	errs = append(errs, validateTiers(file, "panels", r.Panels, gate, agent)...)
	errs = append(errs, validateTiers(file, "select", r.Select, gate, agent)...)
	for _, gname := range sortedNames(r.Select) {
		if _, both := r.Panels[gname]; both {
			errs = append(errs, fmt.Errorf("%s: gate %q is under both [review.panels.%s] and [review.select.%s]; a gate is a panel or a single-judge slot, not both", file, gname, gname, gname))
		}
	}
	return errs
}

func validateTiers(file, kind string, m map[string]map[string][]string, gate func(name string) (found, check bool), agent AgentLookup) []error {
	var errs []error
	for _, gname := range sortedNames(m) {
		found, check := gate(gname)
		if !found {
			errs = append(errs, fmt.Errorf("%s: [review.%s.%s]: no workflow has a gate %q", file, kind, gname, gname))
		} else if check {
			errs = append(errs, fmt.Errorf("%s: [review.%s.%s]: gate %q runs a check skill in every workflow that has it, which dispatches no agent", file, kind, gname, gname))
		}
		tiers := make([]string, 0, len(m[gname]))
		for t := range m[gname] {
			tiers = append(tiers, t)
		}
		sort.Strings(tiers)
		for _, tier := range tiers {
			list := m[gname][tier]
			if len(list) == 0 {
				errs = append(errs, fmt.Errorf("%s: [review.%s.%s] %s lists no agent", file, kind, gname, tier))
			}
			var seen []string
			for _, a := range list {
				if slices.Contains(seen, a) {
					errs = append(errs, fmt.Errorf("%s: [review.%s.%s] %s lists agent %q twice", file, kind, gname, tier, a))
					continue
				}
				seen = append(seen, a)
				if !agent(a) {
					errs = append(errs, fmt.Errorf("%s: [review.%s.%s] %s: agent %q is not in the agents catalog", file, kind, gname, tier, a))
				}
			}
		}
	}
	return errs
}

func sortedNames(m map[string]map[string][]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
