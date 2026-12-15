package kernel

import (
	"path"
	"path/filepath"
	"strings"

	"github.com/bobmcallan/satelle/internal/substrate"
	"github.com/bobmcallan/satelle/internal/workflow"
)

type SubstrateKey struct {
	Kind string
	Part string
	Name string
}

func (c *Config) partHas(part, kind, name string) bool {
	if part == "" {
		if kind == SubstrateSkill {
			_, ok := c.Skills[name]
			return ok
		}
		_, ok := c.RuleFiles.Principles[name]
		return ok
	}
	p := c.Parts[part]
	if p == nil {
		return false
	}
	if kind == SubstrateSkill {
		_, ok := p.Skills[name]
		return ok
	}
	_, ok := p.RuleFiles.Principles[name]
	return ok
}

func (c *Config) servedFrom(part, kind, name string) (SubstrateKey, bool) {
	if kind == SubstrateSkill {
		if _, ok := c.skillOf(part, name); !ok {
			return SubstrateKey{}, false
		}
		if c.skillFrom(part, name) == GateFromPart {
			return SubstrateKey{kind, part, name}, true
		}
		return SubstrateKey{kind, "", name}, true
	}
	if _, ok := c.principleOf(part, name); !ok {
		return SubstrateKey{}, false
	}
	if part != "" && c.partHas(part, kind, name) {
		return SubstrateKey{kind, part, name}, true
	}
	return SubstrateKey{kind, "", name}, true
}

func (c *Config) served(scope, kind, name string) []SubstrateKey {
	if scope != "" {
		if k, ok := c.servedFrom(scope, kind, name); ok {
			return []SubstrateKey{k}
		}
		return nil
	}
	var out []SubstrateKey
	if c.partHas("", kind, name) {
		out = append(out, SubstrateKey{kind, "", name})
	}
	for _, x := range sortedKeys(c.Parts) {
		if c.partHas(x, kind, name) {
			out = append(out, SubstrateKey{kind, x, name})
		}
	}
	return out
}

func (c *Config) substrateBody(k SubstrateKey) string {
	if k.Kind == SubstrateSkill {
		if k.Part == "" {
			return c.Skills[k.Name].Body
		}
		return c.Parts[k.Part].Skills[k.Name].Body
	}
	if k.Part == "" {
		return string(c.RuleFiles.Principles[k.Name].Body)
	}
	return string(c.Parts[k.Part].RuleFiles.Principles[k.Name].Body)
}

func (c *Config) SubstrateReach() map[SubstrateKey]bool {
	reached := map[SubstrateKey]bool{}
	var queue []SubstrateKey
	mark := func(keys ...SubstrateKey) {
		for _, k := range keys {
			if !reached[k] {
				reached[k] = true
				queue = append(queue, k)
			}
		}
	}
	workflowRoots := func(w *workflow.Workflow) {
		for _, name := range w.SkillNames() {
			mark(c.served(w.Part, SubstrateSkill, name)...)
		}
	}
	for _, wn := range sortedKeys(c.Workflows) {
		workflowRoots(c.Workflows[wn])
	}
	for _, qn := range sortedKeys(c.Queues) {
		q := c.Queues[qn]
		if q.Trigger == nil || q.Trigger.Workflow == "" {
			continue
		}
		if w, ok := c.Workflows[q.Trigger.Workflow]; ok {
			workflowRoots(w)
		}
	}
	for _, ch := range c.Doctor.Checks {
		mark(c.served("", SubstrateSkill, ch.Skill)...)
	}
	for _, rn := range sortedKeys(c.RequestClasses) {
		rc := c.RequestClasses[rn]
		if rc.Assess != nil {
			mark(c.served("", SubstrateSkill, rc.Assess.Skill)...)
		}
		if rc.Review != nil {
			mark(c.served("", SubstrateSkill, rc.Review.Skill)...)
			for _, name := range rc.Review.Checks {
				mark(c.served("", SubstrateSkill, name)...)
			}
		}
	}
	base := filepath.Base(c.Root)
	for _, p := range c.Settings.Hook.Inject {
		clean := path.Clean(filepath.ToSlash(p))
		if rest, ok := strings.CutPrefix(clean, base+"/"+SkillsDir+"/"); ok {
			if name, ok := skillNameFromRel(rest); ok && c.partHas("", SubstrateSkill, name) {
				mark(SubstrateKey{SubstrateSkill, "", name})
			}
		}
		if rest, ok := strings.CutPrefix(clean, base+"/"+PrinciplesDir+"/"); ok {
			if name, ok := strings.CutSuffix(rest, ".md"); ok && c.partHas("", SubstratePrinciple, name) {
				mark(SubstrateKey{SubstratePrinciple, "", name})
			}
		}
	}
	for _, x := range sortedKeys(c.Parts) {
		p := c.Parts[x]
		for _, rel := range p.Inject {
			for _, n := range sortedKeys(p.RuleFiles.Principles) {
				if p.RuleFiles.Principles[n].Path == rel {
					mark(SubstrateKey{SubstratePrinciple, x, n})
				}
			}
			for _, n := range sortedKeys(c.RuleFiles.Principles) {
				if c.RuleFiles.Principles[n].Path == rel {
					mark(SubstrateKey{SubstratePrinciple, "", n})
				}
			}
		}
	}
	if shipped, err := ShippedFiles(); err == nil {
		for _, f := range shipped {
			if rest, ok := strings.CutPrefix(f, SkillsDir+"/"); ok {
				if name, ok := skillNameFromRel(rest); ok && c.partHas("", SubstrateSkill, name) {
					mark(SubstrateKey{SubstrateSkill, "", name})
				}
			}
			if rest, ok := strings.CutPrefix(f, PrinciplesDir+"/"); ok {
				if name, ok := strings.CutSuffix(rest, ".md"); ok && c.partHas("", SubstratePrinciple, name) {
					mark(SubstrateKey{SubstratePrinciple, "", name})
				}
			}
		}
	}
	for _, entry := range sortedKeys(c.Packs) {
		mark(c.served("", SubstrateSkill, entry)...)
		for _, member := range c.Packs[entry].Skills {
			mark(c.served("", SubstrateSkill, member)...)
		}
	}
	for len(queue) > 0 {
		k := queue[0]
		queue = queue[1:]
		body := c.substrateBody(k)
		for _, m := range skillPath.FindAllStringSubmatch(body, -1) {
			mark(c.served(k.Part, SubstrateSkill, m[1])...)
		}
		for _, m := range principlePath.FindAllStringSubmatch(body, -1) {
			mark(c.served(k.Part, SubstratePrinciple, m[1])...)
		}
		for _, name := range substrate.Links(body) {
			mark(c.served(k.Part, SubstrateSkill, name)...)
			mark(c.served(k.Part, SubstratePrinciple, name)...)
		}
	}
	return reached
}

func (c *Config) UnreferencedSubstrate(files []SubstrateFile) []SubstrateFile {
	reached := c.SubstrateReach()
	out := []SubstrateFile{}
	for _, f := range files {
		if !reached[SubstrateKey{f.Kind, f.Part, f.Name}] {
			out = append(out, f)
		}
	}
	return out
}
