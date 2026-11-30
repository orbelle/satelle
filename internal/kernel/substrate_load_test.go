//go:build !windows

package kernel

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

const sizedFlow = `
[states.open]
start = true
[states.closed]
terminal = true
[gates.dchk]
skill = "dchk"
[gates.jdg]
skill = "rev"
agent = "r1"
trigger = "t"
[[transition]]
from = ["open"]
to = "closed"
groups = [{ mode = "sequential", gates = ["dchk", "jdg"] }]
`

const sizedInfra = `
[states.open]
start = true
[states.closed]
terminal = true
[gates.rev]
skill = "rev"
agent = "r1"
[[transition]]
from = ["open"]
to = "closed"
groups = [{ gates = ["rev"] }]
`

const (
	dchkSkill = "---\ntype: check\n---\n```sh\necho d\n```\n"
	dchkRef   = "reference text\n"
	dchkSh    = "#!/bin/sh\necho b\n"
	tSkill    = "---\ntype: check\n---\n```sh\necho t\n```\n"
	sharedCon = "SHARED-CONSTITUTION\n"
	sharedA   = "SHARED-PRINCIPLE-A\n"
	partCon   = "PART-X-CONSTITUTION\n"
	partP     = "PART-X-PRINCIPLE\n"
	partRev   = "PART-REV\n"
	sharedRev = "SHARED-REV\n"
)

func sizedRoot(t *testing.T) string {
	t.Helper()
	root := skillRoot(t, skillRepos)
	write(t, filepath.Join(root, WorkflowsDir, "sized.toml"), sizedFlow)
	write(t, filepath.Join(root, SkillsDir, "dchk", "SKILL.md"), dchkSkill)
	write(t, filepath.Join(root, SkillsDir, "dchk", "ref", "a.txt"), dchkRef)
	write(t, filepath.Join(root, SkillsDir, "dchk", "b.sh"), dchkSh)
	write(t, filepath.Join(root, SkillsDir, "t.md"), tSkill)
	writePartSkills(t, root, "x")
	write(t, filepath.Join(root, PartsDir, "x", SettingsFile), "[[workflows.rule]]\nworkflow = \"infra\"\ncategory = \"c\"\n")
	write(t, filepath.Join(root, PartsDir, "x", WorkflowsDir, "infra.toml"), sizedInfra)
	writeRuleFiles(t, root, map[string]string{
		ConstitutionFile: sharedCon, "principles/a.md": sharedA,
		"repos/x/constitution.md": partCon, "repos/x/principles/p.md": partP,
	})
	gittest.Git(t, filepath.Dir(root), "init", "-q", "-b", "main")
	commitAll(t, root)
	return root
}

func loadSized(t *testing.T) *Config {
	t.Helper()
	cfg, err := LoadConfig(sizedRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestSubstrateSizes(t *testing.T) {
	cfg := loadSized(t)
	got, err := cfg.SubstrateSizes()
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]SubstrateFile{}
	var order []string
	for _, f := range got {
		byPath[f.Path] = f
		order = append(order, f.Part+"|"+f.Kind+"|"+f.Name)
	}
	n := func(s ...string) int64 {
		var t int64
		for _, b := range s {
			t += int64(len(b))
		}
		return t
	}
	want := map[string]SubstrateFile{
		".satelle/skills/rev.md":           {Kind: SubstrateSkill, Name: "rev", Path: ".satelle/skills/rev.md", Files: 1, Bytes: n(sharedRev)},
		".satelle/skills/t.md":             {Kind: SubstrateSkill, Name: "t", Path: ".satelle/skills/t.md", Files: 1, Bytes: n(tSkill)},
		".satelle/skills/dchk":             {Kind: SubstrateSkill, Name: "dchk", Path: ".satelle/skills/dchk", Dir: true, Files: 3, Bytes: n(dchkSkill, dchkRef, dchkSh)},
		".satelle/principles/a.md":         {Kind: SubstratePrinciple, Name: "a", Path: ".satelle/principles/a.md", Files: 1, Bytes: n(sharedA)},
		".satelle/repos/x/skills/rev.md":   {Kind: SubstrateSkill, Name: "rev", Part: "x", Path: ".satelle/repos/x/skills/rev.md", Files: 1, Bytes: n(partRev)},
		".satelle/repos/x/principles/p.md": {Kind: SubstratePrinciple, Name: "p", Part: "x", Path: ".satelle/repos/x/principles/p.md", Files: 1, Bytes: n(partP)},
		".satelle/repos/x/skills/chk":      {Kind: SubstrateSkill, Name: "chk", Part: "x", Path: ".satelle/repos/x/skills/chk", Dir: true, Files: 1, Bytes: byPath[".satelle/repos/x/skills/chk"].Bytes},
		".satelle/skills/chk.md":           byPath[".satelle/skills/chk.md"],
		".satelle/skills/only.md":          byPath[".satelle/skills/only.md"],
		".satelle/skills/perf.md":          byPath[".satelle/skills/perf.md"],
		".satelle/repos/x/skills/perf.md":  byPath[".satelle/repos/x/skills/perf.md"],
	}
	for p, w := range want {
		if g, ok := byPath[p]; !ok || !reflect.DeepEqual(g, w) {
			t.Errorf("%s: got %+v, want %+v", p, g, w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %d entries, want %d: %v", len(got), len(want), order)
	}
	wantOrder := []string{
		"|skill|chk", "|skill|dchk", "|skill|only", "|skill|perf", "|skill|rev", "|skill|t", "|principle|a",
		"x|skill|chk", "x|skill|perf", "x|skill|rev", "x|principle|p",
	}
	if !reflect.DeepEqual(order, wantOrder) {
		t.Errorf("order %v, want %v", order, wantOrder)
	}
}

func TestGateLoads(t *testing.T) {
	cfg := loadSized(t)
	loads := map[string]GateLoad{}
	workflows := map[string]bool{}
	for _, l := range cfg.GateLoads() {
		loads[l.Workflow+"/"+l.Gate] = l
		workflows[l.Workflow] = true
		var sum int64
		for _, f := range l.Files {
			sum += f.Bytes
		}
		if sum != l.Bytes {
			t.Errorf("%s/%s: total %d, files sum to %d", l.Workflow, l.Gate, l.Bytes, sum)
		}
	}
	for w := range cfg.Workflows {
		if len(cfg.Workflows[w].Gates) > 0 && !workflows[w] {
			t.Errorf("workflow %s is not listed", w)
		}
	}

	dchk := loads["sized/dchk"]
	wantD := []GateFile{
		{Role: GateFileSkill, Path: ".satelle/skills/dchk/SKILL.md", From: GateFromShared, Bytes: int64(len(dchkSkill))},
		{Role: GateFileSkill, Path: ".satelle/skills/dchk/b.sh", From: GateFromShared, Bytes: int64(len(dchkSh))},
		{Role: GateFileSkill, Path: ".satelle/skills/dchk/ref/a.txt", From: GateFromShared, Bytes: int64(len(dchkRef))},
	}
	if dchk.Kind != GateKindCheck || !reflect.DeepEqual(dchk.Files, wantD) || dchk.Problem != "" {
		t.Errorf("check gate: %+v", dchk)
	}

	jdg := loads["sized/jdg"]
	wantJ := []GateFile{
		{Role: GateFileSkill, Path: ".satelle/skills/rev.md", From: GateFromShared, Bytes: int64(len(sharedRev))},
		{Role: GateFileTrigger, Path: ".satelle/skills/t.md", From: GateFromShared, Bytes: int64(len(tSkill))},
		{Role: GateFileConstitution, Path: ".satelle/constitution.md", From: GateFromShared, Bytes: int64(len(sharedCon))},
	}
	if jdg.Kind != GateKindJudge || !reflect.DeepEqual(jdg.Files, wantJ) || jdg.Part != "" {
		t.Errorf("judge gate: %+v", jdg)
	}

	infra := loads["x/infra/rev"]
	wantI := []GateFile{
		{Role: GateFileSkill, Path: ".satelle/repos/x/skills/rev.md", From: GateFromPart, Bytes: int64(len(partRev))},
		{Role: GateFileConstitution, Path: ".satelle/repos/x/constitution.md", From: GateFromPart, Bytes: int64(len(partCon))},
	}
	if infra.Kind != GateKindJudge || infra.Part != "x" || !reflect.DeepEqual(infra.Files, wantI) {
		t.Errorf("part judge gate: %+v", infra)
	}

	delete(cfg.Skills, "t")
	delete(cfg.Skills, "dchk")
	loads = map[string]GateLoad{}
	for _, l := range cfg.GateLoads() {
		loads[l.Workflow+"/"+l.Gate] = l
	}
	if l := loads["sized/dchk"]; l.Problem != "skill dchk is missing" || len(l.Files) != 0 || l.Bytes != 0 {
		t.Errorf("missing gate skill: %+v", l)
	}
	if l := loads["sized/jdg"]; l.Problem != "trigger t is missing" || len(l.Files) != 2 {
		t.Errorf("missing trigger: %+v", l)
	}
}
