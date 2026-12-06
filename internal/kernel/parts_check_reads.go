package kernel

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/substrate"
	"github.com/bobmcallan/satelle/internal/workflow"
)

type PartCheckRead struct {
	Repo  string `json:"repo"`
	Skill string `json:"skill"`
	File  string `json:"file"`
	Line  int    `json:"line"`
	Path  string `json:"path"`
	Use   string `json:"use,omitempty"`
}

func (r PartCheckRead) String() string {
	end := ` read the control substrate through "$` + config.SubstrateDirEnv + `"`
	if r.Use != "" {
		end = " use " + r.Use + " to read the control substrate (" + config.SubstrateDirEnv + ")"
	}
	how := "relative to its working directory, which for a part check is the target repository's worktree"
	if strings.HasPrefix(r.Path, "$") {
		how = "through a shell variable, which for a part check can name the target repository's worktree"
	}
	return fmt.Sprintf("%s/%s/%s:%d: check skill %s reads %s %s;%s",
		PartsDir, reporeg.Literal(r.Repo), reporeg.PathLiteral(r.File), r.Line, reporeg.Literal(r.Skill), reporeg.PathLiteral(r.Path), how, end)
}

var messageCommands = map[string]bool{"echo": true, "printf": true}

func partCheckReads(x string, skills map[string]workflow.Skill, partDir string, files map[string][]byte) []PartCheckRead {
	var out []PartCheckRead
	for _, n := range sortedKeys(skills) {
		s := skills[n]
		if !s.IsCheck() {
			continue
		}
		rel, err := filepath.Rel(partDir, s.Path)
		if err != nil {
			continue
		}
		key := filepath.ToSlash(rel)
		b, ok := files[key]
		if !ok {
			continue
		}
		for _, l := range workflow.CheckScriptArgs(string(b)) {
			for _, a := range l.Args {
				if messageCommands[a.Command] {
					continue
				}
				p, rest, ok := substrate.RelativePath(a.Text)
				if !ok {
					p, rest, ok = substrate.VariablePath(a.Text)
				}
				if !ok {
					continue
				}
				use, _ := substrate.SubstrateUse(rest)
				out = append(out, PartCheckRead{Repo: x, Skill: n, File: key, Line: l.Line, Path: p, Use: use})
			}
		}
	}
	return out
}

func (c *Config) PartCheckReads() []PartCheckRead {
	var out []PartCheckRead
	for _, x := range sortedKeys(c.Parts) {
		out = append(out, c.Parts[x].CheckReads...)
	}
	return out
}
