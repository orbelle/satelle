package kernel

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/workflow"
)

const (
	SubstrateSkill       = "skill"
	SubstratePrinciple   = "principle"
	GateFileSkill        = "skill"
	GateFileTrigger      = "trigger"
	GateFileConstitution = ConstitutionFile
	GateFromPart         = "part"
	GateFromShared       = "shared"
	GateKindCheck        = "check"
	GateKindJudge        = "judge"
)

type SubstrateFile struct {
	Kind   string           `json:"kind"`
	Name   string           `json:"name"`
	Part   string           `json:"part,omitempty"`
	Path   string           `json:"path"`
	Dir    bool             `json:"dir,omitempty"`
	Files  int              `json:"files"`
	Bytes  int64            `json:"bytes"`
	Shadow *SubstrateShadow `json:"shadow,omitempty"`
}

type GateFile struct {
	Role  string `json:"role"`
	Path  string `json:"path"`
	From  string `json:"from"`
	Bytes int64  `json:"bytes"`
}

type GateLoad struct {
	Workflow string     `json:"workflow"`
	Part     string     `json:"part,omitempty"`
	Gate     string     `json:"gate"`
	Kind     string     `json:"kind,omitempty"`
	Files    []GateFile `json:"files"`
	Bytes    int64      `json:"bytes"`
	Problem  string     `json:"problem,omitempty"`
}

func (c *Config) controlTree() string { return filepath.Dir(c.Root) }

func (c *Config) treePath(p string) string {
	if rel, err := filepath.Rel(c.controlTree(), p); err == nil && filepath.IsLocal(rel) {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(p)
}

func (c *Config) rulePath(f ruleFile) string {
	return path.Join(filepath.Base(c.Root), f.Path)
}

type skillFile struct {
	path  string
	bytes int64
}

func skillFiles(s workflow.Skill) ([]skillFile, error) {
	if !s.IsDir() {
		info, err := os.Stat(s.Path)
		if err != nil {
			return nil, fmt.Errorf("skill %s: %w", reporeg.Literal(s.Name), err)
		}
		return []skillFile{{path: s.Path, bytes: info.Size()}}, nil
	}
	var out []skillFile
	err := filepath.WalkDir(s.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out = append(out, skillFile{path: p, bytes: info.Size()})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("skill %s: %w", reporeg.Literal(s.Name), err)
	}
	return out, nil
}

func (c *Config) skillSizes(part string, skills map[string]workflow.Skill) ([]SubstrateFile, error) {
	var out []SubstrateFile
	for _, n := range sortedKeys(skills) {
		s := skills[n]
		files, err := skillFiles(s)
		if err != nil {
			return nil, err
		}
		e := SubstrateFile{Kind: SubstrateSkill, Name: n, Part: part, Path: c.treePath(s.Path), Files: len(files)}
		if s.IsDir() {
			e.Path, e.Dir = c.treePath(s.Dir), true
		}
		for _, f := range files {
			e.Bytes += f.bytes
		}
		out = append(out, e)
	}
	return out, nil
}

func (c *Config) principleSizes(part string, rf RuleFiles) []SubstrateFile {
	var out []SubstrateFile
	for _, n := range sortedKeys(rf.Principles) {
		f := rf.Principles[n]
		out = append(out, SubstrateFile{Kind: SubstratePrinciple, Name: n, Part: part, Path: c.rulePath(f), Files: 1, Bytes: int64(len(f.Body))})
	}
	return out
}

func (c *Config) SubstrateSizes() ([]SubstrateFile, error) {
	type scope struct {
		part   string
		skills map[string]workflow.Skill
		rules  RuleFiles
	}
	scopes := []scope{{"", c.Skills, c.RuleFiles}}
	for _, x := range sortedKeys(c.Parts) {
		scopes = append(scopes, scope{x, c.Parts[x].Skills, c.Parts[x].RuleFiles})
	}
	var out []SubstrateFile
	for _, s := range scopes {
		sk, err := c.skillSizes(s.part, s.skills)
		if err != nil {
			return nil, err
		}
		out = append(out, sk...)
		out = append(out, c.principleSizes(s.part, s.rules)...)
	}
	return out, nil
}

func (c *Config) skillFrom(part, name string) string {
	if p := c.Parts[part]; part != "" && p != nil {
		if _, ok := p.Skills[name]; ok {
			return GateFromPart
		}
	}
	return GateFromShared
}

func (c *Config) gateSkillFiles(part, name, role string) ([]GateFile, workflow.Skill, string) {
	s, ok := c.skillOf(part, name)
	if !ok {
		return nil, s, fmt.Sprintf("%s %s is missing", role, reporeg.Literal(name))
	}
	files, err := skillFiles(s)
	if err != nil {
		return nil, s, err.Error()
	}
	from := c.skillFrom(part, name)
	out := make([]GateFile, len(files))
	for i, f := range files {
		out[i] = GateFile{Role: role, Path: c.treePath(f.path), From: from, Bytes: f.bytes}
	}
	return out, s, ""
}

func (c *Config) GateLoads() []GateLoad {
	partRules := c.PartRuleFiles()
	var out []GateLoad
	for _, wn := range sortedKeys(c.Workflows) {
		w := c.Workflows[wn]
		for _, gn := range sortedKeys(w.Gates) {
			g := w.Gates[gn]
			l := GateLoad{Workflow: wn, Part: w.Part, Gate: gn, Files: []GateFile{}}
			var problems []string
			files, skill, problem := c.gateSkillFiles(w.Part, g.Skill, GateFileSkill)
			if problem != "" {
				l.Problem = problem
				out = append(out, l)
				continue
			}
			l.Files = append(l.Files, files...)
			if g.Trigger != "" {
				tf, _, tp := c.gateSkillFiles(w.Part, g.Trigger, GateFileTrigger)
				if tp != "" {
					problems = append(problems, tp)
				}
				l.Files = append(l.Files, tf...)
			}
			if skill.IsCheck() {
				l.Kind = GateKindCheck
			} else {
				l.Kind = GateKindJudge
				target := w.Part
				if target == "" {
					target = reporeg.Self
				}
				if rf := ruleFilesFor(c.RuleFiles, partRules, target); rf.Constitution != nil {
					from := GateFromShared
					if p, ok := partRules[w.Part]; ok && w.Part != "" && p.Constitution != nil {
						from = GateFromPart
					}
					l.Files = append(l.Files, GateFile{Role: GateFileConstitution, Path: c.rulePath(*rf.Constitution), From: from, Bytes: int64(len(rf.Constitution.Body))})
				}
			}
			for _, f := range l.Files {
				l.Bytes += f.Bytes
			}
			l.Problem = strings.Join(problems, "; ")
			out = append(out, l)
		}
	}
	return out
}
