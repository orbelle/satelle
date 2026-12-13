//go:build integration

package tests

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/bobmcallan/satelle/internal/substratetest"
	"github.com/bobmcallan/satelle/internal/workflow"
)

func TestAnUntieredItemIsJudgedByTheHighTierPanel(t *testing.T) {
	t.Run("this substrate", func(t *testing.T) {
		assertUntieredIsHigh(t, substratetest.Root(t))
	})
	t.Run("fixture: distinct panels per gate", func(t *testing.T) {
		a, b := judges("code-ac", "high", 2), judges("security", "high", 3)
		assertUntieredIsHigh(t, writeTierFixture(t, "fixture-tier", map[string]map[string][]string{
			"code-ac":  {"low": a[:1], "high": a},
			"security": {"low": judges("security", "low", 1), "high": b},
		}))
	})
	t.Run("fixture: other names and sizes", func(t *testing.T) {
		assertUntieredIsHigh(t, writeTierFixture(t, "fixture-grade", map[string]map[string][]string{
			"code-ac":  {"high": judges("code-ac", "top", 1), "medium": judges("code-ac", "medium", 1)},
			"security": {"high": judges("security", "top", 1), "low": judges("security", "low", 2)},
		}))
	})
}

func judges(gate, tier string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("judge-%s-%s-%d", gate, tier, i)
	}
	return out
}

func assertUntieredIsHigh(t *testing.T, root string) {
	t.Helper()
	var cfg struct {
		Review workflow.Review `toml:"review"`
	}
	if _, err := toml.DecodeFile(filepath.Join(root, "satelle.toml"), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Review.TierTag == "" {
		t.Fatal("[review] declares no tier_tag")
	}
	routes, err := workflow.Load(filepath.Join(root, "workflows"))
	if err != nil {
		t.Fatal(err)
	}
	var gates []string
	for _, gate := range slices.Sorted(maps.Keys(cfg.Review.Panels)) {
		if len(cfg.Review.Panels[gate]["high"]) > 0 {
			gates = append(gates, gate)
		}
	}
	if len(gates) == 0 {
		t.Fatal("[review.panels] declares no gate with a high tier")
	}
	tag := cfg.Review.TierTag
	for _, gate := range gates {
		tiers := cfg.Review.Panels[gate]
		high := tiers["high"]
		judged := 0
		for _, wf := range slices.Sorted(maps.Keys(routes)) {
			g, ok := routes[wf].Gates[gate]
			if !ok || len(g.Judges()) == 0 {
				continue
			}
			judged++
			if !slices.Equal(g.Judges(), high) {
				t.Errorf("%s gates.%s judges %v, want %v so an item with no %s tag is never judged more lightly", wf, gate, g.Judges(), high, tag)
			}
			resolved, tier, err := cfg.Review.Resolve(gate, g, nil)
			if err != nil || tier != "" || !slices.Equal(resolved.Judges(), high) {
				t.Errorf("%s gates.%s with no %s tag resolves to %v (tier %q, err %v), want %v", wf, gate, tag, resolved.Judges(), tier, err, high)
			}
			for _, name := range slices.Sorted(maps.Keys(tiers)) {
				want := tiers[name]
				resolved, tier, err := cfg.Review.Resolve(gate, g, []string{name})
				if err != nil || tier != name || !slices.Equal(resolved.Judges(), want) {
					t.Errorf("%s gates.%s at %s:%s resolves to %v (tier %q, err %v), want %v", wf, gate, tag, name, resolved.Judges(), tier, err, want)
				}
			}
		}
		if judged == 0 {
			t.Errorf("no workflow judges gate %s, which [review.panels.%s] declares", gate, gate)
		}
	}
}

func writeTierFixture(t *testing.T, tag string, panels map[string]map[string][]string) string {
	t.Helper()
	root := t.TempDir()
	quoted := func(names []string) string {
		q := make([]string, len(names))
		for i, n := range names {
			q[i] = strconv.Quote(n)
		}
		return "[" + strings.Join(q, ", ") + "]"
	}
	var cfg, flow strings.Builder
	fmt.Fprintf(&cfg, "[review]\ntier_tag = %q\n", tag)
	flow.WriteString("name = \"flow\"\n[states.work]\nstart = true\nperformer = { agent = \"fixture-performer\", skill = \"look\" }\n[states.done]\nterminal = true\n")
	gates := slices.Sorted(maps.Keys(panels))
	for _, gate := range gates {
		fmt.Fprintf(&cfg, "\n[review.panels.%s]\n", gate)
		for _, tier := range slices.Sorted(maps.Keys(panels[gate])) {
			fmt.Fprintf(&cfg, "%s = %s\n", tier, quoted(panels[gate][tier]))
		}
		fmt.Fprintf(&flow, "\n[gates.%s]\nskill = \"look\"\npanel = %s\ncombine = \"all\"\n", gate, quoted(panels[gate]["high"]))
	}
	fmt.Fprintf(&flow, "\n[[transition]]\nfrom = [\"work\"]\nto = \"done\"\ngroups = [{ gates = %s }]\n", quoted(gates))
	writeFile(t, filepath.Join(root, "satelle.toml"), cfg.String(), 0o644)
	writeFile(t, filepath.Join(root, "workflows", "flow.toml"), flow.String(), 0o644)
	return root
}

func TestRiskAssessRatesBeforeTheJudgesItPicks(t *testing.T) {
	root := substratetest.Root(t)
	var cfg struct {
		Review workflow.Review `toml:"review"`
	}
	if _, err := toml.DecodeFile(filepath.Join(root, "satelle.toml"), &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Review.Panels) == 0 {
		t.Fatal("[review.panels] names no gate a tier picks")
	}
	routes, err := workflow.Load(filepath.Join(root, "workflows"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		wf, from, to string
		after        []string
		judged       bool
	}{
		{"delivery", "plan", "in_progress", nil, true},
		{"chore", "backlog", "in_progress", []string{"story-review"}, false},
	} {
		w, ok := routes[c.wf]
		if !ok {
			t.Errorf("no workflow %s", c.wf)
			continue
		}
		g, ok := w.Gates["risk-assess"]
		if !ok {
			t.Fatalf("%s has no risk-assess gate", c.wf)
		}
		if !slices.Contains(g.After, "satelle-risk-tier-record") {
			t.Errorf("%s gates.risk-assess after %v lacks satelle-risk-tier-record", c.wf, g.After)
		}
		tr, err := w.Find(c.from, c.to, "")
		if err != nil {
			t.Errorf("%s %s -> %s: %v", c.wf, c.from, c.to, err)
			continue
		}
		var picked []string
		for _, grp := range tr.Groups {
			for _, gate := range grp.Gates {
				if _, ok := cfg.Review.Panels[gate]; ok {
					picked = append(picked, gate)
				}
			}
		}
		if c.judged && len(picked) == 0 {
			t.Errorf("%s %s -> %s holds no gate [review.panels] names (%v)", c.wf, c.from, c.to, tr.Groups)
		}
		problems := append(ratesBeforeProblems(tr, "risk-assess", picked), orderProblems(tr, "risk-assess", c.after, nil)...)
		for _, p := range problems {
			t.Errorf("%s %s -> %s: %s", c.wf, c.from, c.to, p)
		}
	}
	checks := seqGroup("tree-unchanged", "plan-touches", "plan-format")
	for _, f := range []struct {
		name   string
		groups []workflow.Group
		ok     bool
	}{
		{"a group ahead of the parallel judges", []workflow.Group{checks, seqGroup("binary-scope", "risk-assess"), parGroup("security", "plan-review")}, true},
		{"binary-scope among the judges", []workflow.Group{checks, seqGroup("risk-assess"), parGroup("binary-scope", "security", "plan-review")}, true},
		{"binary-scope after risk-assess", []workflow.Group{checks, seqGroup("risk-assess", "binary-scope"), parGroup("security", "plan-review")}, true},
		{"one sequential group, judges last", []workflow.Group{seqGroup("tree-unchanged", "plan-touches", "plan-format", "binary-scope", "risk-assess", "security", "plan-review")}, true},
		{"in the judges' parallel group", []workflow.Group{checks, parGroup("binary-scope", "risk-assess", "security", "plan-review")}, false},
		{"after a judge in its sequential group", []workflow.Group{checks, seqGroup("security", "risk-assess"), parGroup("plan-review")}, false},
		{"in a group after the judges", []workflow.Group{checks, parGroup("security", "plan-review"), seqGroup("risk-assess")}, false},
		{"absent", []workflow.Group{checks, parGroup("security", "plan-review")}, false},
	} {
		tr := &workflow.Transition{From: []string{"plan"}, To: "in_progress", Groups: f.groups}
		if got := ratesBeforeProblems(tr, "risk-assess", []string{"security", "code-ac"}); (len(got) == 0) != f.ok {
			t.Errorf("fixture %s: problems %v, want passing %v", f.name, got, f.ok)
		}
	}
}

func riskRecordScript(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(substratetest.Root(t), "skills", "satelle-risk-tier-record.md"))
	if err != nil {
		t.Fatal(err)
	}
	body := string(b)
	start := strings.Index(body, "```sh\n")
	end := strings.LastIndex(body, "```")
	if start < 0 || end <= start {
		t.Fatal("satelle-risk-tier-record.md has no sh block")
	}
	p := filepath.Join(t.TempDir(), "record.sh")
	writeFile(t, p, body[start+len("```sh\n"):end], 0o755)
	return p
}

func riskTags(s *sandbox, id string) []string {
	var tags []string
	for _, tag := range s.get(id).Tags {
		if strings.HasPrefix(tag, "risk:") {
			tags = append(tags, tag)
		}
	}
	return tags
}

func TestRiskTierRecordWritesOneRiskTag(t *testing.T) {
	script := riskRecordScript(t)
	s := newSandbox(t)
	s.must("init")
	cfg, err := os.ReadFile(filepath.Join(s.dir, ".satelle", "satelle.toml"))
	if err != nil {
		t.Fatal(err)
	}
	s.write(".satelle/satelle.toml", string(cfg)+"\n[review]\ntier_tag = \"risk\"\n")
	id := s.create("story", "--title", "rate me", "--tag", "keep:me").ID
	s.env["SATELLE_ITEM"] = id
	for _, c := range []struct{ name, stdin, want string }{
		{"low", `{"result":"accept","notes":"TIER: low\nCOMPLEXITY: low - one fixture line changes\nIMPACT: low - only the test item's tags change"}`, "risk:low"},
		{"high replaces low", `{"result":"accept","notes":"TIER: high\nwhy"}`, "risk:high"},
		{"back to low", `{"result":"accept","notes":"TIER: low\nCOMPLEXITY: low - one fixture line changes\nIMPACT: low - only the test item's tags change"}`, "risk:low"},
		{"a later line cannot rate", `{"result":"accept","notes":"see the plan\nTIER: low"}`, "risk:high"},
		{"the first line only", `{"result":"accept","notes":"TIER: high\nquoted: TIER: low"}`, "risk:high"},
		{"a panel member's first line", `{"result":"accept","notes":"panel (all): 1 of 1 accept","members":[{"notes":"TIER: low\nCOMPLEXITY: low - one fixture line changes\nIMPACT: low - only the test item's tags change"}]}`, "risk:low"},
		{"unreadable", `{"result":"accept","notes":""}`, "risk:high"},
		{"not json", "garbage", "risk:high"},
	} {
		r := s.exec("bash", c.stdin, script)
		if r.code != 0 {
			t.Fatalf("%s: exit %d, want 0 (the rating never refuses)\n%s%s", c.name, r.code, r.out, r.err)
		}
		if got := riskTags(s, id); !slices.Equal(got, []string{c.want}) {
			t.Fatalf("%s: risk tags %v, want [%s]\n%s", c.name, got, c.want, r.out)
		}
		if !slices.Contains(s.get(id).Tags, "keep:me") {
			t.Fatalf("%s: the item lost its other tags: %v", c.name, s.get(id).Tags)
		}
	}
	s.env["SATELLE_ITEM"] = "sto_00000000"
	if r := s.exec("bash", `{"result":"accept","notes":"TIER: low"}`, script); r.code == 0 {
		t.Fatalf("an item whose tags cannot be read was not refused:\n%s%s", r.out, r.err)
	}
}
