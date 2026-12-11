package workflow

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/item"
)

var testSkills = map[string]Skill{
	"judge":  {Name: "judge", Meta: map[string]string{}},
	"script": {Name: "script", Meta: map[string]string{"type": TypeCheck}, Script: "true\n"},
	"work":   {Name: "work", Meta: map[string]string{}},
}

func skillOf(n string) (Skill, bool) { s, ok := testSkills[n]; return s, ok }
func agentOf(n string) bool          { return n == "a1" || n == "a2" }

func parse(t *testing.T, body string) (*Workflow, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "wf.toml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return Parse(p)
}

const valid = `
[states.s0]
start = true
[states.s1]
performer = { agent = "a1", skill = "work" }
[states.hold]
park = true
resumes = true
[states.end]
terminal = true
enqueue = ["que_00000001", "que_00000002"]

[gates.g1]
skill = "judge"
panel = ["a1", "a2"]
combine = "majority"
paths = ["**/*.go"]
carry = true
[gates.g2]
skill = "script"
trigger = "script"
after = ["script"]
timeout = "30m"

[[transition]]
from = ["s0"]
to = "s1"
groups = [{ mode = "sequential", gates = ["g2", "g1"] }, { mode = "parallel", gates = ["g1", "g2"] }]
[[transition]]
from = ["*"]
to = "hold"
[[transition]]
from = ["hold"]
to = "@prior"
[[transition]]
from = ["s1"]
to = "end"
`

func TestValidWorkflow(t *testing.T) {
	w, err := parse(t, valid)
	if err != nil {
		t.Fatal(err)
	}
	if errs := w.Validate(skillOf, agentOf); len(errs) > 0 {
		t.Fatalf("unexpected problems: %v", errs)
	}
	if got := w.States["end"].Enqueue; strings.Join(got, ",") != "que_00000001,que_00000002" {
		t.Fatalf("enqueue %v", got)
	}
	if strings.Join(w.Gates["g2"].After, ",") != "script" {
		t.Fatalf("after %v", w.Gates["g2"].After)
	}
	if d, err := w.Gates["g2"].Bound(); err != nil || d != 30*time.Minute {
		t.Fatalf("g2 bound %v %v", d, err)
	}
	if d, err := w.Gates["g1"].Bound(); err != nil || d != 0 {
		t.Fatalf("g1 bound %v %v", d, err)
	}
	if w.Name != "wf" || w.StartState() != "s0" {
		t.Fatalf("name %q start %q", w.Name, w.StartState())
	}
	if tr, err := w.Find("s1", "hold", ""); err != nil || tr.From[0] != "*" {
		t.Fatalf("find wildcard: %v", err)
	}
	if _, err := w.Find("end", "hold", ""); err == nil {
		t.Fatal("terminal matched *")
	}
	if tr, err := w.Find("hold", "s1", "s1"); err != nil || tr.To != Prior {
		t.Fatalf("find prior: %v", err)
	}
	if _, err := w.Find("s0", "end", ""); err == nil {
		t.Fatal("found a transition that does not exist")
	}
	if got := w.Targets("s1", ""); strings.Join(got, ",") != "hold,end" {
		t.Fatalf("targets %v", got)
	}
}

func TestInvalidWorkflows(t *testing.T) {
	base := "[states.a]\nstart = true\n[states.z]\nterminal = true\n[[transition]]\nfrom = [\"a\"]\nto = \"z\"\n"
	cases := []struct {
		name, body, want string
	}{
		{"unknown key", base + "colour = 1\n", "unknown key transition.colour"},
		{"misspelt group", base + "[[transition]]\nfrom = [\"a\"]\nto = \"a\"\ngroup = [{ gates = [\"g\"] }]\n", "unknown key transition.group"},
		{"misspelt panels", base + "[gates.g]\nskill = \"judge\"\npanels = [\"a1\"]\n", "unknown key gates.g.panels"},
		{"no start", "[states.z]\nterminal = true\n", "exactly one start"},
		{"two starts", base + "[states.b]\nstart = true\n", "exactly one start"},
		{"no terminal", "[states.a]\nstart = true\n", "at least one terminal"},
		{"missing to", base + "[[transition]]\nfrom = [\"a\"]\nto = \"q\"\n", `to state "q" does not exist`},
		{"missing from", base + "[[transition]]\nfrom = [\"q\"]\nto = \"z\"\n", `from state "q" does not exist`},
		{"missing gate", base + "[[transition]]\nfrom = [\"a\"]\nto = \"a\"\ngroups = [{gates = [\"nope\"]}]\n", `gate "nope" is not defined`},
		{"missing skill", base + "[gates.g]\nskill = \"nope\"\nagent = \"a1\"\n", `skill "nope"`},
		{"missing agent", base + "[gates.g]\nskill = \"judge\"\nagent = \"zz\"\n", `agent "zz"`},
		{"judge without agent", base + "[gates.g]\nskill = \"judge\"\n", "neither agent nor panel"},
		{"check with agent", base + "[gates.g]\nskill = \"script\"\nagent = \"a1\"\n", "a check runs no agent"},
		{"bad combine", base + "[gates.g]\nskill = \"judge\"\npanel = [\"a1\"]\ncombine = \"most\"\n", "combine"},
		{"bad mode", base + "[gates.g]\nskill = \"script\"\n[[transition]]\nfrom = [\"a\"]\nto = \"a\"\ngroups = [{mode = \"x\", gates = [\"g\"]}]\n", `mode "x"`},
		{"prior from non-park", base + "[[transition]]\nfrom = [\"a\"]\nto = \"@prior\"\n", "only allowed from a resuming park"},
		{"prior from non-resuming park", base + "[states.p]\npark = true\n[[transition]]\nfrom = [\"a\"]\nto = \"p\"\n[[transition]]\nfrom = [\"p\"]\nto = \"@prior\"\n", "only allowed from a resuming park"},
		{"unreachable", base + "[states.island]\n", `"island" is not reachable`},
		{"terminal unreachable", "[states.a]\nstart = true\n[states.z]\nterminal = true\n", "no terminal state is reachable"},
		{"performer agent", base + "[states.b]\nperformer = { agent = \"zz\", skill = \"work\" }\n[[transition]]\nfrom = [\"a\"]\nto = \"b\"\n", "performer agent"},
		{"duplicate", base + "[[transition]]\nfrom = [\"a\"]\nto = \"z\"\n", "duplicates"},
		{"from terminal", base + "[[transition]]\nfrom = [\"z\"]\nto = \"a\"\n", "is terminal"},
		{"empty enqueue", base + "[states.e]\nenqueue = [\"\"]\n", "empty queue name"},
		{"duplicate enqueue", base + "[states.e]\nenqueue = [\"que_1\", \"que_1\"]\n", "enqueues into que_1 twice"},
		{"after missing", base + "[gates.g]\nskill = \"script\"\nafter = [\"nope\"]\n", `after "nope" is not a check skill`},
		{"after not a check", base + "[gates.g]\nskill = \"script\"\nafter = [\"judge\"]\n", `after "judge" is not a check skill`},
		{"after duplicate", base + "[gates.g]\nskill = \"script\"\nafter = [\"script\", \"script\"]\n", `after lists "script" twice`},
		{"after second not a check", base + "[gates.g]\nskill = \"script\"\nafter = [\"script\", \"judge\"]\n", `after "judge" is not a check skill`},
		{"after not a list", base + "[gates.g]\nskill = \"script\"\nafter = 3\n", `gates.g.after must be a list of check skill names, not 3: write after = ["<check skill>"]`},
		{"after list of non-strings", base + "[gates.g]\nskill = \"script\"\nafter = [\"script\", 3]\n", "gates.g.after must be a list of check skill names, not [script 3]"},
		{"after as a string", base + "[gates.g]\nskill = \"script\"\nafter = \"judge\"\n", `gates.g.after must be a list of check skill names, not the string "judge": write after = ["judge"]`},
		{"after as an empty string", base + "[gates.g]\nskill = \"script\"\nafter = \"\"\n", `gates.g.after must be a list of check skill names, not the string "": write after = ["<check skill>"]`},
		{"timeout not a duration", base + "[gates.g]\nskill = \"script\"\ntimeout = \"soon\"\n", `timeout "soon" is not a duration`},
		{"timeout zero", base + "[gates.g]\nskill = \"script\"\ntimeout = \"0s\"\n", `timeout "0s" must be positive`},
		{"timeout negative", base + "[gates.g]\nskill = \"script\"\ntimeout = \"-1m\"\n", `timeout "-1m" must be positive`},
		{"diff_max_bytes zero", base + "[gates.g]\nskill = \"judge\"\nagent = \"a1\"\ndiff_max_bytes = 0\n", "diff_max_bytes 0 must be positive"},
		{"diff_max_bytes negative", base + "[gates.g]\nskill = \"judge\"\nagent = \"a1\"\ndiff_max_bytes = -10\n", "diff_max_bytes -10 must be positive"},
		{"diff_max_bytes not an int", base + "[gates.g]\nskill = \"judge\"\nagent = \"a1\"\ndiff_max_bytes = \"500\"\n", "diff_max_bytes"},
		{"diff_max_bytes on check", base + "[gates.g]\nskill = \"script\"\ndiff_max_bytes = 500\n", `skill "script" is a check`},
		{"resumes without park", base + "[states.a2]\nresumes = true\n", "not a park state"},
		{"operator with agent", base + "[states.b]\nperformer = { operator = \"x\", agent = \"a1\" }\n[[transition]]\nfrom = [\"a\"]\nto = \"b\"\n", `state "b" performer is the operator; it takes no agent or skill`},
		{"operator with skill", base + "[states.b]\nperformer = { operator = \"x\", skill = \"work\" }\n[[transition]]\nfrom = [\"a\"]\nto = \"b\"\n", "it takes no agent or skill"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, err := parse(t, c.body)
			var msgs []string
			if err != nil {
				msgs = append(msgs, err.Error())
			} else {
				for _, e := range w.Validate(skillOf, agentOf) {
					msgs = append(msgs, e.Error())
				}
			}
			joined := strings.Join(msgs, "\n")
			if !strings.Contains(joined, c.want) {
				t.Fatalf("want %q in:\n%s", c.want, joined)
			}
		})
	}
}

func TestRules(t *testing.T) {
	r := Rules{Default: "d", Rule: []Rule{{Workflow: "w1", Category: "c"}, {Workflow: "w2", Tag: "t"}, {Workflow: "w3", Kind: "k"}}}
	for _, c := range []struct {
		it   item.Item
		want string
	}{
		{item.Item{Category: "c", Tags: []string{"t"}}, "w1"},
		{item.Item{Tags: []string{"t"}}, "w2"},
		{item.Item{Kind: "k"}, "w3"},
		{item.Item{Kind: "other"}, "d"},
	} {
		if got := r.Select(c.it); got != c.want {
			t.Fatalf("%+v: got %s want %s", c.it, got, c.want)
		}
	}
	errs := Rules{Default: "x", Rule: []Rule{{Workflow: "d"}}}.Validate(func(n string) bool { return n == "d" })
	if len(errs) != 2 {
		t.Fatalf("rule errors %v", errs)
	}
}

func TestSkills(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "c.md"), []byte("---\ntype: check\ndescription: x\n---\n# C\n\n```sh\necho hi\nexit 0\n```\n\n```sh\nnot this\n```\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "j.md"), []byte("# Judge\nRead the diff.\n"), 0o644)
	skills, err := LoadSkills(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := skills["c"]
	if !c.IsCheck() || c.Script != "echo hi\nexit 0\n" || !strings.HasPrefix(c.Body, "# C") {
		t.Fatalf("check skill %+v", c)
	}
	if skills["j"].IsCheck() || skills["j"].Body != "# Judge\nRead the diff.\n" {
		t.Fatalf("judge skill %+v", skills["j"])
	}
	os.WriteFile(filepath.Join(dir, "bad.md"), []byte("---\ntype: check\n---\nno script\n"), 0o644)
	if _, err := LoadSkills(dir); err == nil {
		t.Fatal("check without script accepted")
	}
}

func TestValidateHold(t *testing.T) {
	const states = "[states.a]\nstart = true\n[states.p]\npark = true\nresumes = true\n[states.q]\npark = true\n[states.z]\nterminal = true\n" +
		"[gates.g]\nskill = \"judge\"\nagent = \"a1\"\n" +
		"[[transition]]\nfrom = [\"a\"]\nto = \"z\"\ngroups = [{ gates = [\"g\"] }]\n" +
		"[[transition]]\nfrom = [\"p\"]\nto = \"@prior\"\n" +
		"[[transition]]\nfrom = [\"a\"]\nto = \"q\"\n"
	toP := "[[transition]]\nfrom = [\"a\"]\nto = \"p\"\n"
	hold := func(rounds int, to string) string {
		return fmt.Sprintf("[states.a.hold]\nrounds = %d\nto = %q\n", rounds, to)
	}
	valid := states + toP + hold(2, "p")
	w, err := parse(t, valid)
	if err != nil {
		t.Fatal(err)
	}
	if errs := w.Validate(skillOf, agentOf); len(errs) > 0 {
		t.Fatalf("valid hold refused: %v", errs)
	}
	if h := w.States["a"].Hold; h == nil || h.Rounds != 2 || h.To != "p" {
		t.Fatalf("hold decoded as %+v", h)
	}
	cases := []struct{ name, body, want string }{
		{"rounds zero", states + toP + hold(0, "p"), "rounds 0 must be at least 1"},
		{"to missing", states + toP + "[states.a.hold]\nrounds = 2\n", `to "" is not a park state`},
		{"to not park", states + toP + hold(2, "z"), `to "z" is not a park state`},
		{"to unknown", states + toP + hold(2, "nope"), `to "nope" is not a park state`},
		{"on a park state", states + toP + "[states.q.hold]\nrounds = 2\nto = \"p\"\n", "a terminal or park state cannot be held"},
		{"on a terminal state", states + toP + "[states.z.hold]\nrounds = 2\nto = \"p\"\n", "a terminal or park state cannot be held"},
		{"no declared move", states + hold(2, "p"), `no transition is declared from "a" to "p"`},
		{"gated move", states + "[[transition]]\nfrom = [\"a\"]\nto = \"p\"\ngroups = [{ gates = [\"g\"] }]\n" + hold(2, "p"), "carries gates; the move into a hold must be gateless"},
		{"gated wildcard move", states + "[[transition]]\nfrom = [\"*\"]\nto = \"p\"\ngroups = [{ gates = [\"g\"] }]\n" + hold(2, "p"), "carries gates"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, err := parse(t, c.body)
			if err != nil {
				t.Fatal(err)
			}
			var msgs []string
			for _, e := range w.Validate(skillOf, agentOf) {
				msgs = append(msgs, e.Error())
			}
			if joined := strings.Join(msgs, "\n"); !strings.Contains(joined, c.want) {
				t.Fatalf("want %q in:\n%s", c.want, joined)
			}
		})
	}
}

func TestOperatorPerformer(t *testing.T) {
	w, err := parse(t, `
[states.a]
start = true
[states.deploy]
performer = { operator = "deploy-record" }
[states.work]
performer = { agent = "a1", skill = "work" }
[states.z]
terminal = true
[[transition]]
from = ["a"]
to = "deploy"
[[transition]]
from = ["deploy"]
to = "work"
[[transition]]
from = ["work"]
to = "z"
`)
	if err != nil {
		t.Fatal(err)
	}
	if errs := w.Validate(skillOf, agentOf); len(errs) > 0 {
		t.Fatalf("unexpected problems: %v", errs)
	}
	if typ, ok := w.States["deploy"].Operated(); !ok || typ != "deploy-record" {
		t.Fatalf("Operated() = %q, %v", typ, ok)
	}
	if p := w.States["deploy"].Agent(); p != nil {
		t.Fatalf("an operator state has no agent performer, got %+v", p)
	}
	if _, ok := w.States["work"].Operated(); ok {
		t.Fatal("an agent state is not the operator's")
	}
	if p := w.States["work"].Agent(); p == nil || p.Agent != "a1" {
		t.Fatalf("Agent() = %+v", p)
	}
	if _, ok := w.States["a"].Operated(); ok || w.States["a"].Agent() != nil {
		t.Fatal("a state with no performer is neither")
	}
}

func TestSkillProblems(t *testing.T) {
	cases := []struct {
		name, text string
		bad        bool
	}{
		{"oldcheck", "---\ntype: skill\n---\n# Old\n\n```check\nexit 0\n```\n", true},
		{"untyped", "# Old\n\n  ```check\nexit 0\n```\n", true},
		{"check", "---\ntype: check\n---\n# C\n\n```check\nexit 0\n```\n", false},
		{"procedure", "---\ntype: skill\n---\n# Release\n\n```sh\nmake release\n```\n\n```sh\ngit tag\n```\n", false},
		{"prose", "---\ntype: skill\n---\nA check is a fenced ```check block.\n", false},
	}
	for _, c := range cases {
		s, err := ParseSkill(c.name, c.text)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		probs := s.Problems()
		if got := len(probs) > 0; got != c.bad {
			t.Errorf("%s: problems %v, want bad=%v", c.name, probs, c.bad)
			continue
		}
		if c.bad && (!strings.Contains(probs[0].Error(), "skill "+c.name) || !strings.Contains(probs[0].Error(), "not check")) {
			t.Errorf("%s: problem %q does not name the skill and its type", c.name, probs[0])
		}
	}
}

func TestSkillAfterAlways(t *testing.T) {
	cases := []struct {
		name, text, problem string
		always              bool
	}{
		{"always", "---\ntype: check\nafter: always\n---\n```sh\nexit 0\n```\n", "", true},
		{"plain", "---\ntype: check\n---\n```sh\nexit 0\n```\n", "", false},
		{"sometimes", "---\ntype: check\nafter: sometimes\n---\n```sh\nexit 0\n```\n", "the only value is always", false},
		{"prose", "---\ntype: skill\nafter: always\n---\nA procedure.\n", "is for a check", false},
	}
	for _, c := range cases {
		s, err := ParseSkill(c.name, c.text)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if s.AfterAlways() != c.always {
			t.Errorf("%s: AfterAlways = %v", c.name, s.AfterAlways())
		}
		probs := s.Problems()
		switch {
		case c.problem == "" && len(probs) > 0:
			t.Errorf("%s: unexpected %v", c.name, probs)
		case c.problem != "" && (len(probs) != 1 || !strings.Contains(probs[0].Error(), c.problem) || !strings.Contains(probs[0].Error(), "skill "+c.name)):
			t.Errorf("%s: problems %v, want %q", c.name, probs, c.problem)
		}
	}
}

func TestAfterIsAListOnly(t *testing.T) {
	base := "[states.a]\nstart = true\n[states.z]\nterminal = true\n[[transition]]\nfrom = [\"a\"]\nto = \"z\"\n[gates.g]\nskill = \"script\"\n"
	for body, want := range map[string]string{
		"after = [\"script\"]\n":            "script",
		"after = [\"script\", \"other\"]\n": "script,other",
		"after = []\n":                      "",
		"":                                  "",
	} {
		w, err := parse(t, base+body)
		if err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		if got := strings.Join(w.Gates["g"].After, ","); got != want {
			t.Errorf("%q: after %q, want %q", body, got, want)
		}
		if want == "script" {
			if errs := w.Validate(skillOf, agentOf); len(errs) > 0 {
				t.Errorf("%q: %v", body, errs)
			}
		}
	}
	for body, want := range map[string]string{
		"after = \"script\"\n": `gates.g.after must be a list of check skill names, not the string "script": write after = ["script"]`,
		"after = \"\"\n":       `gates.g.after must be a list of check skill names, not the string "": write after = ["<check skill>"]`,
	} {
		w, err := parse(t, base+body)
		if err == nil {
			t.Fatalf("%q: loaded as after %q, want refused", body, w.Gates["g"].After)
		}
		if !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "wf.toml") {
			t.Errorf("%q: error %q, want the file and %q", body, err, want)
		}
	}
}

func TestPanelKey(t *testing.T) {
	states := "[states.a]\nstart = true\n[states.z]\nterminal = true\n[[transition]]\nfrom = [\"a\"]\nto = \"z\"\n"
	w, err := parse(t, "panel = \"Drift\"\n"+states)
	if err != nil || w.PanelName() != "Drift" || len(w.Validate(skillOf, agentOf)) != 0 {
		t.Fatalf("panel = Drift: %v, panel %q, problems %v", err, w.PanelName(), w.Validate(skillOf, agentOf))
	}
	w, err = parse(t, states)
	if err != nil || w.PanelName() != "" || w.Panel != nil || len(w.Validate(skillOf, agentOf)) != 0 {
		t.Fatalf("no panel: %v, panel %q", err, w.PanelName())
	}
	w, err = parse(t, "panel = \"  \"\n"+states)
	if err != nil {
		t.Fatal(err)
	}
	if errs := w.Validate(skillOf, agentOf); len(errs) != 1 || !strings.Contains(errs[0].Error(), "panel is blank") {
		t.Fatalf("blank panel: %v", errs)
	}
}

func TestValidateWaits(t *testing.T) {
	body := func(review, park, end string) string {
		return "[states.a]\nstart = true\n[states.review]\n" + review + "\n[states.p]\npark = true\n" + park + "\n[states.z]\nterminal = true\n" + end + "\n" +
			"[[transition]]\nfrom = [\"a\"]\nto = \"review\"\n[[transition]]\nfrom = [\"review\"]\nto = \"z\"\n[[transition]]\nfrom = [\"a\"]\nto = \"p\"\n"
	}
	const review = `waits = "the reviewer's approval"`
	w, err := parse(t, body(review, "", ""))
	if err != nil {
		t.Fatal(err)
	}
	if errs := w.Validate(skillOf, agentOf); len(errs) > 0 {
		t.Fatalf("waits on an open state refused: %v", errs)
	}
	if got := w.States["review"].Waits; got != "the reviewer's approval" {
		t.Fatalf("waits decoded as %q", got)
	}
	cases := []struct{ name, body, want string }{
		{"on a terminal state", body(review, "", `waits = "x"`), `state "z" waits, but a terminal or park state`},
		{"on a park state", body(review, `waits = "x"`, ""), `state "p" waits, but a terminal or park state`},
		{"blank", body(`waits = "  "`, "", ""), `state "review" waits is blank`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, err := parse(t, c.body)
			if err != nil {
				t.Fatal(err)
			}
			var msgs []string
			for _, e := range w.Validate(skillOf, agentOf) {
				msgs = append(msgs, e.Error())
			}
			if joined := strings.Join(msgs, "\n"); !strings.Contains(joined, c.want) {
				t.Fatalf("want %q in:\n%s", c.want, joined)
			}
		})
	}
}

const editsWorkflow = `
[states.s0]
start = true
[states.plan]
performer = { agent = "a1", skill = "work" }
edits = "attachments"
[states.build]
performer = { agent = "a1", skill = "work" }
[states.review]
performer = { operator = "approval" }
[states.end]
terminal = true

[[transition]]
from = ["s0"]
to = "plan"
[[transition]]
from = ["plan"]
to = "build"
[[transition]]
from = ["build"]
to = "review"
[[transition]]
from = ["review"]
to = "end"
`

func TestStateEdits(t *testing.T) {
	w, err := parse(t, editsWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	if errs := w.Validate(skillOf, agentOf); len(errs) > 0 {
		t.Fatalf("unexpected problems: %v", errs)
	}
	for state, want := range map[string]string{"plan": EditsAttachments, "build": EditsTree, "s0": "", "review": "", "end": ""} {
		if got := w.States[state].EditScope(); got != want {
			t.Errorf("state %s EditScope = %q, want %q", state, got, want)
		}
	}
	tree := strings.Replace(editsWorkflow, `edits = "attachments"`, `edits = "tree"`, 1)
	if w, err = parse(t, tree); err != nil {
		t.Fatal(err)
	}
	if errs := w.Validate(skillOf, agentOf); len(errs) > 0 {
		t.Fatalf("edits = tree: unexpected problems: %v", errs)
	}
	if got := w.States["plan"].EditScope(); got != EditsTree {
		t.Fatalf("edits = tree: EditScope = %q", got)
	}
	for _, c := range []struct{ name, body, want string }{
		{"unknown value", strings.Replace(editsWorkflow, `edits = "attachments"`, `edits = "plan"`, 1), `state "plan" edits "plan" is not tree or attachments`},
		{"no performer", strings.Replace(editsWorkflow, "[states.s0]\nstart = true", "[states.s0]\nstart = true\nedits = \"attachments\"", 1), `state "s0" sets edits but has no agent performer`},
		{"operator state", strings.Replace(editsWorkflow, `performer = { operator = "approval" }`, "performer = { operator = \"approval\" }\nedits = \"tree\"", 1), `state "review" sets edits but has no agent performer`},
	} {
		w, err := parse(t, c.body)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		errs := w.Validate(skillOf, agentOf)
		if !strings.Contains(fmt.Sprint(errs), c.want) {
			t.Errorf("%s: problems %v do not contain %q", c.name, errs, c.want)
		}
	}
}

func TestStateEditScopeReadsOneState(t *testing.T) {
	write := func(t *testing.T, files map[string]string) string {
		t.Helper()
		dir := t.TempDir()
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	lenient := editsWorkflow + "\nbogus_key = 1\n[gates.g]\nskill = \"nowhere\"\n[[transition]]\nfrom = [\"end\"]\nto = \"s0\"\ngroups = [{ gates = [\"undefined\"] }]\n"
	dir := write(t, map[string]string{"flow.toml": lenient, "other.toml": "this is [not toml"})
	for state, want := range map[string]string{"plan": EditsAttachments, "build": EditsTree, "review": ""} {
		got, err := StateEditScope(dir, "flow", state)
		if err != nil || got != want {
			t.Errorf("state %s: got %q, %v; want %q", state, got, err, want)
		}
	}
	named := write(t, map[string]string{"x.toml": "name = \"named\"\n" + editsWorkflow})
	if got, err := StateEditScope(named, "named", "plan"); err != nil || got != EditsAttachments {
		t.Errorf("named workflow: got %q, %v", got, err)
	}
	for _, c := range []struct{ name, body, state string }{
		{"syntax error", editsWorkflow + "\n[states.broken\n", "plan"},
		{"missing state", editsWorkflow, "nowhere"},
		{"edits not a string", strings.Replace(editsWorkflow, `edits = "attachments"`, `edits = 3`, 1), "plan"},
		{"edits unknown", strings.Replace(editsWorkflow, `edits = "attachments"`, `edits = "nothing"`, 1), "plan"},
	} {
		dir := write(t, map[string]string{"flow.toml": c.body})
		if got, err := StateEditScope(dir, "flow", c.state); err == nil {
			t.Errorf("%s: got %q and no error", c.name, got)
		}
	}
	if got, err := StateEditScope(dir, "absent", "plan"); err == nil {
		t.Errorf("absent workflow: got %q and no error", got)
	}
}

func TestRulesCategories(t *testing.T) {
	r := Rules{Rule: []Rule{{Workflow: "a", Category: "x"}, {Workflow: "b", Tag: "t"}, {Workflow: "c", Category: "y"}, {Workflow: "d", Category: "x"}}}
	if got := r.Categories(); strings.Join(got, ",") != "x,y" {
		t.Errorf("Categories = %v, want [x y]", got)
	}
	if got := (Rules{}).Categories(); len(got) != 0 {
		t.Errorf("no rules: %v", got)
	}
}

const namesSkills = `
[states.s0]
start = true
[states.s1]
performer = { agent = "a1", skill = "perform" }
[states.end]
terminal = true

[gates.judged]
skill = "gate-judge"
agent = "a1"
[gates.scripted]
skill = "gate-check"
trigger = "gate-trigger"
after = ["after-one", "after-two"]
[gates.unused]
skill = "gate-unused"
agent = "a1"

[[transition]]
from = ["s0"]
to = "s1"
groups = [{ mode = "sequential", gates = ["judged", "scripted"] }]
[[transition]]
from = ["s1"]
to = "end"
`

func TestSkillNamesListsEveryNamedSkill(t *testing.T) {
	w, err := parse(t, namesSkills)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"after-one", "after-two", "gate-check", "gate-judge", "gate-trigger", "gate-unused", "perform"}
	got := w.SkillNames()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("SkillNames %v, want %v", got, want)
	}
	none := func(string) (Skill, bool) { return Skill{}, false }
	var msgs []string
	for _, e := range w.Validate(none, agentOf) {
		msgs = append(msgs, e.Error())
	}
	all := strings.Join(msgs, "\n")
	for _, name := range got {
		if !strings.Contains(all, fmt.Sprintf("%q", name)) {
			t.Errorf("Validate with no skills reports no problem naming %q:\n%s", name, all)
		}
	}
}

func TestLoadSkillsSkipsReadme(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"README.md":     "# skills\n\nNot a skill.\n",
		"a.md":          "---\nname: a\ntype: skill\ndescription: d\n---\nbody\n",
		"testdata/b.md": "---\nname: b\ntype: skill\ndescription: d\n---\nbody\n",
	}
	for rel, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := LoadSkills(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("loaded %v, want only a", got)
	}
	if _, ok := got["a"]; !ok {
		t.Fatalf("loaded %v, want a", got)
	}
}

func TestGateDiffMaxBytes(t *testing.T) {
	body := `
[states.s0]
start = true
[states.s1]
terminal = true

[gates.bounded]
skill = "judge"
agent = "a1"
diff_max_bytes = 4096

[gates.unbounded]
skill = "judge"
agent = "a1"

[[transition]]
from = ["s0"]
to = "s1"
groups = [{ gates = ["bounded", "unbounded"] }]
`
	w, err := parse(t, body)
	if err != nil {
		t.Fatal(err)
	}
	if errs := w.Validate(skillOf, agentOf); len(errs) > 0 {
		t.Fatalf("unexpected problems: %v", errs)
	}
	if limit, set := w.Gates["bounded"].DiffBound(); !set || limit != 4096 {
		t.Fatalf("bounded DiffBound = %d, %v; want 4096, true", limit, set)
	}
	if limit, set := w.Gates["unbounded"].DiffBound(); set || limit != 0 || w.Gates["unbounded"].DiffMaxBytes != nil {
		t.Fatalf("unbounded DiffBound = %d, %v (%v); want 0, false, nil", limit, set, w.Gates["unbounded"].DiffMaxBytes)
	}
	rev := Review{TierTag: "k", Panels: map[string]map[string][]string{"bounded": {"t2": {"a1", "a2"}}}}
	resolved, tier, err := rev.Resolve("bounded", w.Gates["bounded"], []string{"t2"})
	if err != nil || tier != "t2" {
		t.Fatalf("Resolve = %+v %q %v", resolved, tier, err)
	}
	if limit, set := resolved.DiffBound(); !set || limit != 4096 {
		t.Fatalf("tier-resolved DiffBound = %d, %v; want 4096, true", limit, set)
	}
}

func TestTimeoutOnJudgedGateValidates(t *testing.T) {
	body := "[states.a]\nstart = true\n[states.z]\nterminal = true\n[[transition]]\nfrom = [\"a\"]\nto = \"z\"\n" +
		"[gates.g]\nskill = \"judge\"\nagent = \"a1\"\ntimeout = \"5m\"\n"
	w, err := parse(t, body)
	if err != nil {
		t.Fatal(err)
	}
	if errs := w.Validate(skillOf, agentOf); len(errs) > 0 {
		t.Fatalf("timeout on a judged gate refused: %v", errs)
	}
}
