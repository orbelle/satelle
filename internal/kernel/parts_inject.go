package kernel

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

func (r RuleFiles) injectable(entry string) (string, bool) {
	if entry == ConstitutionFile && r.Constitution != nil {
		return r.Constitution.Path, true
	}
	rest, ok := strings.CutPrefix(entry, PrinciplesDir+"/")
	if !ok {
		return "", false
	}
	stem, ok := strings.CutSuffix(rest, ".md")
	if !ok {
		return "", false
	}
	f, ok := r.Principles[stem]
	return f.Path, ok
}

const substratePrefix = ".satelle/"

func (c *Config) partInjectable(p *Part, e string) (string, bool) {
	if rel, ok := p.RuleFiles.injectable(e); ok {
		return rel, true
	}
	return c.RuleFiles.injectable(e)
}

func (c *Config) partRelative(p *Part, e string) (string, bool) {
	rest, stripped := e, false
	for _, pre := range []string{"./", substratePrefix, PartsDir + "/" + p.Name + "/"} {
		if r, ok := strings.CutPrefix(rest, pre); ok {
			rest, stripped = r, true
		}
	}
	if !stripped {
		return "", false
	}
	if _, ok := c.partInjectable(p, rest); !ok {
		return "", false
	}
	return rest, true
}

func (c *Config) checkPartInject(p *Part, raw []string) {
	file := PartsDir + "/" + p.Name + "/" + SettingsFile
	seen := map[string]bool{}
	for _, e := range raw {
		if seen[e] {
			p.Problems = append(p.Problems, partErr("%s: hook: inject entry %s is listed twice", file, reporeg.Literal(e)))
			continue
		}
		seen[e] = true
		rel, ok := c.partInjectable(p, e)
		if !ok {
			hint := fmt.Sprintf("entries are relative to the part, as %s or %s/<name>.md", ConstitutionFile, PrinciplesDir)
			if fix, ok := c.partRelative(p, e); ok {
				hint = "write it relative to the part, as " + reporeg.PathLiteral(fix)
			}
			p.Problems = append(p.Problems, partErr("%s: hook: inject entry %s is not this part's %s or one of its %s/<name>.md, nor the shared .satelle/ one; %s", file, reporeg.Literal(e), ConstitutionFile, PrinciplesDir, hint))
			continue
		}
		p.Inject = append(p.Inject, rel)
	}
}

func (c *Config) PartInject() map[string][]string {
	var out map[string][]string
	for x, p := range c.Parts {
		if len(p.Problems) > 0 || p.Inject == nil {
			continue
		}
		if out == nil {
			out = map[string][]string{}
		}
		out[x] = p.Inject
	}
	return out
}

type InjectFile struct {
	Path string
	Body []byte
}

func (r RuleFiles) file(rel string) (ruleFile, bool) {
	if r.Constitution != nil && r.Constitution.Path == rel {
		return *r.Constitution, true
	}
	for _, f := range r.Principles {
		if f.Path == rel {
			return f, true
		}
	}
	return ruleFile{}, false
}

func (k *Kernel) InjectFor(it item.Item) ([]InjectFile, error) {
	return partInjectFor(k.Resolver(), k.PartInject, k.RuleFiles, k.PartRuleFiles, k.SubstrateDir(), it)
}

func (c *Config) InjectFor(it item.Item) ([]InjectFile, error) {
	return partInjectFor(c.Resolver(), c.PartInject(), c.RuleFiles, c.PartRuleFiles(), substrateDir(c.Root), it)
}

func partInjectFor(res Resolver, inject map[string][]string, shared RuleFiles, partRules map[string]RuleFiles, substrate string, it item.Item) ([]InjectFile, error) {
	it = res.Item(it)
	if err := res.Refusal(it); err != nil {
		return nil, err
	}
	t := it.Target()
	rels, ok := inject[t]
	if t == reporeg.Self || !ok {
		return nil, nil
	}
	rf := ruleFilesFor(shared, partRules, t)
	out := make([]InjectFile, len(rels))
	for i, rel := range rels {
		f, ok := rf.file(rel)
		if !ok {
			return nil, fmt.Errorf("inject file %s has no committed copy", reporeg.Literal(rel))
		}
		out[i] = InjectFile{Path: filepath.Join(substrate, filepath.FromSlash(rel)), Body: f.Body}
	}
	return out, nil
}
