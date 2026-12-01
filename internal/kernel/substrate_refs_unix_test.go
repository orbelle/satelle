//go:build !windows

package kernel

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

const perfFlow = `name = "perfflow"

[states.s0]
start = true
[states.work]
performer = { agent = "doer", skill = "perf" }
[states.end]
terminal = true

[[transition]]
from = ["s0"]
to = "work"
[[transition]]
from = ["work"]
to = "end"
`

func gitRoot(t *testing.T, root string) *Config {
	t.Helper()
	gittest.Git(t, filepath.Dir(root), "init", "-q", "-b", "main")
	commitAll(t, root)
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func unreferencedKeys(t *testing.T, cfg *Config) []string {
	t.Helper()
	sizes, err := cfg.SubstrateSizes()
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.UnreferencedSubstrate(sizes)
	if got == nil {
		t.Fatal("UnreferencedSubstrate is nil, want a list")
	}
	var out []string
	for _, f := range got {
		out = append(out, f.Part+"|"+f.Kind+"|"+f.Name+"|"+f.Path)
	}
	return out
}

func injectShared(t *testing.T, root, entry string) {
	t.Helper()
	settings := filepath.Join(root, SettingsFile)
	b, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	const from = "inject = ["
	if !strings.Contains(string(b), from) {
		t.Fatalf("the template satelle.toml has no %q", from)
	}
	write(t, settings, strings.Replace(string(b), from, from+"\""+entry+"\", ", 1))
}

func TestUnreferencedSubstrateRootsAndLinks(t *testing.T) {
	root := skillWarningsRoot(t)
	write(t, filepath.Join(root, WorkflowsDir, "named.toml"), skillWarningsWorkflow)
	write(t, filepath.Join(root, WorkflowsDir, "perfflow.toml"), perfFlow)
	write(t, filepath.Join(root, WorkflowsDir, "queuedflow.toml"), strings.ReplaceAll(strings.ReplaceAll(skillWarningsWorkflow, "\"named\"", "\"queuedflow\""), "skill = \"a\"", "skill = \"queued\""))
	write(t, filepath.Join(root, QueuesDir, "q.toml"), "id = \"que_00000001\"\ntitle = \"q\"\n\n[trigger]\nworkflow = \"queuedflow\"\n")
	write(t, filepath.Join(root, SkillsDir, "a.md"), "---\nname: a\ntype: check\ndescription: d\n---\n\nSee [[linked]].\n\n```sh\n# [[fenced]]\nexit 0\n```\n")
	write(t, filepath.Join(root, SkillsDir, "queued.md"), "---\nname: queued\ntype: check\ndescription: d\n---\n\n```sh\nexit 0\n```\n")
	write(t, filepath.Join(root, SkillsDir, "perf.md"), plainSkill("perf", "Read .satelle/principles/prin.md first."))
	write(t, filepath.Join(root, SkillsDir, "linked.md"), plainSkill("linked", "body"))
	write(t, filepath.Join(root, SkillsDir, "fenced.md"), plainSkill("fenced", "body"))
	write(t, filepath.Join(root, SkillsDir, "orphan-s.md"), plainSkill("orphan-s", "body"))
	write(t, filepath.Join(root, SkillsDir, "doc-check.md"), "---\nname: doc-check\ntype: check\ndescription: d\n---\n\n```sh\nexit 0\n```\n")
	write(t, filepath.Join(root, DoctorFile), "[[check]]\nskill = \"doc-check\"\nfix = \"do it\"\n")
	write(t, filepath.Join(root, PrinciplesDir, "prin.md"), "PRIN\n")
	write(t, filepath.Join(root, PrinciplesDir, "inj.md"), "INJ\n")
	write(t, filepath.Join(root, PrinciplesDir, "orphan-p.md"), "ORPHAN\n")
	injectShared(t, root, ".satelle/principles/inj.md")
	cfg := gitRoot(t, root)
	if cfg.Queues["q"] == nil || cfg.Queues["q"].Trigger == nil || cfg.Queues["q"].Trigger.Workflow != "queuedflow" {
		t.Fatalf("queue q did not load with a workflow trigger: %+v", cfg.Queues)
	}
	want := []string{
		"|skill|fenced|.satelle/skills/fenced.md",
		"|skill|orphan-s|.satelle/skills/orphan-s.md",
		"|principle|orphan-p|.satelle/principles/orphan-p.md",
	}
	if got := unreferencedKeys(t, cfg); !reflect.DeepEqual(got, want) {
		t.Fatalf("unreferenced %v, want %v", got, want)
	}
}

func TestUnreferencedSubstrateTransitive(t *testing.T) {
	root := skillWarningsRoot(t)
	write(t, filepath.Join(root, SkillsDir, "top.md"), plainSkill("top", "Then [[mid]]."))
	write(t, filepath.Join(root, SkillsDir, "mid.md"), plainSkill("mid", "Then principles/leaf.md."))
	write(t, filepath.Join(root, PrinciplesDir, "leaf.md"), "LEAF\n")
	write(t, filepath.Join(root, SkillsDir, "c1.md"), plainSkill("c1", "See [[c2]]."))
	write(t, filepath.Join(root, SkillsDir, "c2.md"), plainSkill("c2", "See [[c1]]."))
	cfg := gitRoot(t, root)
	want := []string{
		"|skill|c1|.satelle/skills/c1.md",
		"|skill|c2|.satelle/skills/c2.md",
		"|skill|mid|.satelle/skills/mid.md",
		"|skill|top|.satelle/skills/top.md",
		"|principle|leaf|.satelle/principles/leaf.md",
	}
	if got := unreferencedKeys(t, cfg); !reflect.DeepEqual(got, want) {
		t.Fatalf("unreferenced %v, want %v", got, want)
	}
}

func TestUnreferencedSubstrateSharedWorkflowReachesPartOverrides(t *testing.T) {
	root := skillRoot(t, skillRepos)
	writePartSkills(t, root, "x")
	dir := filepath.Join(root, PartsDir, "x")
	write(t, filepath.Join(dir, SkillsDir, "rev.md"), "PART-REV\nRead principles/plinked.md.\n")
	write(t, filepath.Join(dir, SkillsDir, "stray.md"), "STRAY\n")
	write(t, filepath.Join(dir, PrinciplesDir, "pstray.md"), "PSTRAY\n")
	write(t, filepath.Join(dir, PrinciplesDir, "plinked.md"), "PLINKED\n")
	cfg := gitRoot(t, root)
	if p := cfg.Parts["x"].Problems; len(p) != 0 {
		t.Fatalf("part problems: %v", p)
	}
	want := []string{
		"x|skill|stray|.satelle/repos/x/skills/stray.md",
		"x|principle|pstray|.satelle/repos/x/principles/pstray.md",
	}
	if got := unreferencedKeys(t, cfg); !reflect.DeepEqual(got, want) {
		t.Fatalf("unreferenced %v, want %v", got, want)
	}
}

const partFlow = `name = "pw"

[states.s0]
start = true
[states.work]
performer = { agent = "doer", skill = "s" }
[states.end]
terminal = true

[[transition]]
from = ["s0"]
to = "work"
[[transition]]
from = ["work"]
to = "end"
`

func TestUnreferencedSubstratePartScope(t *testing.T) {
	for name, tc := range map[string]struct {
		constitution bool
		inject       string
		shared       bool
		extra        []string
	}{
		"principle only":      {false, "[\"principles/p.md\"]", false, nil},
		"with constitution":   {true, "[\"constitution.md\", \"principles/p.md\"]", false, nil},
		"shared principle":    {false, "[\"principles/p.md\", \"principles/r.md\"]", true, nil},
		"shared not injected": {false, "[\"principles/p.md\"]", true, []string{"|principle|r|.satelle/principles/r.md"}},
	} {
		t.Run(name, func(t *testing.T) {
			root := injectPart(t, tc.constitution, "[hook]\ninject = "+tc.inject+"\n\n[[workflows.rule]]\nworkflow = \"pw\"\ncategory = \"c\"\n")
			dir := filepath.Join(root, PartsDir, "x")
			write(t, filepath.Join(dir, PrinciplesDir, "q.md"), "X Q\n")
			write(t, filepath.Join(dir, WorkflowsDir, "pw.toml"), partFlow)
			write(t, filepath.Join(root, SkillsDir, "s.md"), "SHARED S\n")
			if tc.shared {
				write(t, filepath.Join(root, PrinciplesDir, "r.md"), "SHARED R\n")
			}
			commitAll(t, root)
			cfg, err := LoadConfig(root)
			if err != nil {
				t.Fatal(err)
			}
			p := cfg.Parts["x"]
			if len(p.Problems) != 0 {
				t.Fatalf("part problems: %v", p.Problems)
			}
			if !slices.Contains(p.Inject, "repos/x/principles/p.md") {
				t.Fatalf("part inject %q does not hold the tree path of p", p.Inject)
			}
			want := append([]string{"|skill|s|.satelle/skills/s.md"}, tc.extra...)
			want = append(want, "x|principle|q|.satelle/repos/x/principles/q.md")
			if got := unreferencedKeys(t, cfg); !reflect.DeepEqual(got, want) {
				t.Fatalf("unreferenced %v, want %v", got, want)
			}
		})
	}
}
