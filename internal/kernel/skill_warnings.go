package kernel

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/bobmcallan/satelle/internal/workflow"
)

type SkillWarning struct {
	Skill string `json:"skill"`
	File  string `json:"file"`
}

func (w SkillWarning) String() string {
	return fmt.Sprintf("%s: skill %s: named by no workflow, doctor check, [hook] inject entry, pack.toml or request class [assess] or [review] gate, and by no skill or principle one of them reaches", w.File, w.Skill)
}

var skillPath = regexp.MustCompile(`skills/([A-Za-z0-9_-]+)(?:\.md|/SKILL\.md)`)

var principlePath = regexp.MustCompile(`principles/([A-Za-z0-9_-]+)\.md`)

func skillNameFromRel(rest string) (string, bool) {
	if name, ok := strings.CutSuffix(rest, "/"+workflow.SkillFile); ok && name != "" && !strings.Contains(name, "/") {
		return name, true
	}
	if name, ok := strings.CutSuffix(rest, ".md"); ok && name != "" && !strings.Contains(name, "/") {
		return name, true
	}
	return "", false
}

func (c *Config) SkillWarnings() []SkillWarning {
	base := filepath.Base(c.Root)
	reached := c.SubstrateReach()
	names := make([]string, 0, len(c.Skills))
	for name := range c.Skills {
		if !reached[SubstrateKey{SubstrateSkill, "", name}] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	out := []SkillWarning{}
	for _, name := range names {
		file := base + "/" + SkillsDir + "/" + name + ".md"
		if c.Skills[name].IsDir() {
			file = base + "/" + SkillsDir + "/" + name + "/" + workflow.SkillFile
		}
		out = append(out, SkillWarning{Skill: name, File: file})
	}
	return out
}
