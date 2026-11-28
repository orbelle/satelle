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

func (c *Config) checkPartInject(p *Part, raw []string) {
	file := PartsDir + "/" + p.Name + "/" + SettingsFile
	seen := map[string]bool{}
	for _, e := range raw {
		if seen[e] {
			p.Problems = append(p.Problems, partErr("%s: hook: inject entry %s is listed twice", file, reporeg.Literal(e)))
			continue
		}
		seen[e] = true
		rel, ok := p.RuleFiles.injectable(e)
		if !ok {
			p.Problems = append(p.Problems, partErr("%s: hook: inject entry %s is not this part's %s or one of its %s/<name>.md", file, reporeg.Literal(e), ConstitutionFile, PrinciplesDir))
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

// InjectFile is one of a part's inject files: its path in the worktree and
// its committed body, the bytes the judges read.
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
	if err := k.Resolver().Refusal(it); err != nil {
		return nil, err
	}
	t := it.Target()
	rels, ok := k.PartInject[t]
	if t == reporeg.Self || !ok {
		return nil, nil
	}
	rf := k.PartRuleFiles[t]
	out := make([]InjectFile, len(rels))
	for i, rel := range rels {
		f, ok := rf.file(rel)
		if !ok {
			return nil, fmt.Errorf("inject file %s has no committed copy", reporeg.Literal(rel))
		}
		out[i] = InjectFile{Path: filepath.Join(k.SubstrateDir(), filepath.FromSlash(rel)), Body: f.Body}
	}
	return out, nil
}
