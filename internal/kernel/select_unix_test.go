//go:build !windows

package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/item"
)

const selectAgents = `[agents.ra]
command = "claude"
model = "model-ra"
tools = ["Read"]
[agents.rb]
command = "claude"
model = "model-rb"
tools = ["Read"]
[agents.rc]
command = "claude"
model = "model-rc"
tools = ["Read"]
[agents.reviewer]
command = "claude"
model = "model-reviewer"
tools = ["Read"]
[agents.writer]
command = "claude"
model = "model-writer"
tools = ["Read", "Edit"]
`

const selectSettings = `[workflows]
default = "flow"
[items]
prefix = { thing = "th" }
[review]
tier_tag = "risk"
[review.select.review]
high = ["ra", "rb"]
low = ["rc"]
`

func selectKernel(t *testing.T) (*Kernel, *fakeDispatcher) {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".satelle")
	write(t, filepath.Join(root, SettingsFile), selectSettings)
	write(t, filepath.Join(root, AgentsFile), selectAgents)
	write(t, filepath.Join(root, SkillsDir, "review.md"), "Review the change.\n")
	write(t, filepath.Join(root, WorkflowsDir, "flow.toml"), `
[states.a]
start = true
hold = { rounds = 1, to = "held" }
[states.held]
park = true
resumes = true
[states.b]
[states.z]
terminal = true
[gates.review]
skill = "review"
agent = "reviewer"
[gates.other]
skill = "review"
agent = "reviewer"
[gates.later]
skill = "review"
agent = "reviewer"
[[transition]]
from = ["a"]
to = "z"
groups = [{ mode = "sequential", gates = ["review", "other"] }]
[[transition]]
from = ["a"]
to = "held"
[[transition]]
from = ["held"]
to = "@prior"
[[transition]]
from = ["a"]
to = "b"
groups = [{ gates = ["later"] }]
[[transition]]
from = ["b"]
to = "z"
`)
	if errs := Validate(root); len(errs) > 0 {
		t.Fatalf("validate: %v", errors.Join(errs...))
	}
	k, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	d := &fakeDispatcher{answers: map[string]string{"ra": accept, "rb": accept, "rc": accept, "reviewer": accept}}
	k.Dispatcher = d
	k.Git = fakeGit{changed: []string{"src/a.go"}}
	return k, d
}

func thing(t *testing.T, k *Kernel, tags ...string) item.Item {
	t.Helper()
	it, err := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("t"), Tags: &tags}, "me")
	if err != nil {
		t.Fatal(err)
	}
	return it
}

func gateRunJSON(t *testing.T, k *Kernel, id, gname string) []map[string]any {
	t.Helper()
	ev, err := k.Ledger.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, e := range ev {
		if e.Kind != gate.KindRun {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(e.Payload, &m); err != nil {
			t.Fatal(err)
		}
		if m["gate"] == gname {
			out = append(out, m)
		}
	}
	return out
}

func TestSelectPreferenceOnLedger(t *testing.T) {
	k, d := selectKernel(t)
	for _, want := range []string{"rb", "ra"} {
		it := thing(t, k, "risk:high")
		d.calls = nil
		res, err := k.TransitionPrefer(context.Background(), it.ID, "z", "me", "", map[string]string{"review": want})
		if err != nil || !res.Moved {
			t.Fatalf("prefer %s: %+v %v", want, res, err)
		}
		if !slices.Equal(d.calls, []string{"judge:" + want, "judge:reviewer"}) {
			t.Fatalf("prefer %s: calls %v", want, d.calls)
		}
		runs := gateRunJSON(t, k, it.ID, "review")
		if len(runs) != 1 {
			t.Fatalf("prefer %s: runs %v", want, runs)
		}
		run := runs[0]
		sel, _ := run["selection"].(map[string]any)
		if run["binding"] != want || run["model"] != "model-"+want || run["model_id"] != k.modelID("model-"+want) || run["tier"] != "high" ||
			sel == nil || sel["tier"] != "high" || sel["requested"] != want || sel["chosen"] != want || sel["harness"] != "claude" || sel["reason"] != gate.ReasonRequested {
			t.Fatalf("prefer %s: gate.run %v", want, run)
		}
		if other := gateRunJSON(t, k, it.ID, "other"); len(other) != 1 || other[0]["selection"] != nil {
			t.Fatalf("a gate without a slot recorded a selection: %v", other)
		}
	}
}

func TestPreferRefusedBeforeJudging(t *testing.T) {
	k, d := selectKernel(t)
	for _, c := range []struct {
		name   string
		tags   []string
		prefer map[string]string
		want   string
	}{
		{"unknown binding", []string{"risk:high"}, map[string]string{"review": "ghost"}, `"ghost" is not eligible for gate "review" at tier high`},
		{"another tier's binding", []string{"risk:high"}, map[string]string{"review": "rc"}, `"rc" is not eligible for gate "review" at tier high (eligible: ra, rb)`},
		{"gate with no slot", []string{"risk:high"}, map[string]string{"other": "ra"}, `gate "other" has no single-judge slot`},
		{"gate not on the move", []string{"risk:high"}, map[string]string{"later": "ra"}, `gate "later" is not on the move a -> z`},
		{"write-capable agent", []string{"risk:high"}, map[string]string{"review": "writer"}, `"writer" is not eligible`},
		{"no tier", nil, map[string]string{"review": "ra"}, "carries 0 risk tag(s)"},
	} {
		it := thing(t, k, c.tags...)
		d.calls = nil
		res, err := k.TransitionPrefer(context.Background(), it.ID, "z", "me", "", c.prefer)
		if err == nil || !strings.Contains(err.Error(), c.want) || res.Moved {
			t.Errorf("%s: %+v %v, want %q", c.name, res, err, c.want)
		}
		ev, rerr := k.Ledger.Read(it.ID)
		if rerr != nil {
			t.Fatal(rerr)
		}
		for _, e := range ev {
			if e.Kind == gate.KindRun || e.Kind == gate.KindStart || e.Kind == item.KindTransitioned {
				t.Errorf("%s: a refused preference appended %s", c.name, e.Kind)
			}
		}
		if len(d.calls) != 0 {
			t.Errorf("%s: dispatched %v", c.name, d.calls)
		}
	}
}

func TestSelectExhaustionNoRound(t *testing.T) {
	k, d := selectKernel(t)
	delete(d.answers, "ra")
	delete(d.answers, "rb")
	it := thing(t, k, "risk:high")
	for i := range 2 {
		res, err := k.TransitionPrefer(context.Background(), it.ID, "z", "me", "", nil)
		if err != nil || res.Moved || res.Held != nil || res.Item.Status != "a" {
			t.Fatalf("attempt %d: %v moved=%v held=%+v status=%s", i+1, err, res.Moved, res.Held, res.Item.Status)
		}
		if len(res.Rejects()) != 0 || len(res.Errors()) != 1 || !strings.Contains(res.Errors()[0].Notes, "no eligible judge could be asked") {
			t.Fatalf("attempt %d: rejects %+v errors %+v", i+1, res.Rejects(), res.Errors())
		}
	}
	_, events, err := k.load(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	w, err := k.workflowOf(it)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(rounds(w, attemptsLeaving("a", events))); n != 0 {
		t.Fatalf("exhaustion counted %d rejected rounds", n)
	}
	if h, err := k.HoldOf(it.ID); err != nil || h != nil {
		t.Fatalf("exhaustion held the item: %+v %v", h, err)
	}
}

const selectPartFlow = `[states.open]
start = true
[states.mid]
[states.closed]
terminal = true
[gates.review]
skill = "review"
agent = "reviewer"
carry = true
after = ["probe"]
[[transition]]
from = ["open"]
to = "mid"
groups = [{ mode = "sequential", gates = ["review"] }]
[[transition]]
from = ["mid"]
to = "open"
[[transition]]
from = ["mid"]
to = "closed"
`

func TestSelectSelfAndPartOverride(t *testing.T) {
	root := partReviewRoot(t, partReviewRule)
	write(t, filepath.Join(root, SettingsFile), "[workflows]\ndefault = \"flow\"\n[review]\ntier_tag = \"risk\"\n[review.select.review]\nhigh = [\"ra\", \"rb\"]\n")
	write(t, filepath.Join(root, AgentsFile), sharedAgents+selectAgents[strings.Index(selectAgents, "[agents.ra]"):strings.Index(selectAgents, "[agents.rc]")]+
		"[agents.px1]\ncommand = \"claude\"\nmodel = \"model-px1\"\ntools = [\"Read\"]\n[agents.px2]\ncommand = \"claude\"\nmodel = \"model-px2\"\ntools = [\"Read\"]\n")
	write(t, filepath.Join(root, WorkflowsDir, "flow.toml"), selectPartFlow)
	write(t, filepath.Join(root, SkillsDir, "probe.md"), "---\ntype: check\n---\n```sh\necho \"$SATELLE_GATE_CHOSEN|$SATELLE_GATE_ELIGIBLE\" >> \"$PROBE\"\n```\n")
	partSettings := filepath.Join(root, PartsDir, "x", SettingsFile)
	write(t, partSettings, partReviewRule+"[review.select.review]\nhigh = [\"px1\", \"px2\"]\n")
	probe := filepath.Join(t.TempDir(), "probe")
	t.Setenv("PROBE", probe)
	if errs := Validate(root); len(errs) > 0 {
		t.Fatalf("validate: %v", errors.Join(errs...))
	}
	k, d := openPartReview(t, root)
	if ps := k.Unresolved["x"]; len(ps) > 0 {
		t.Fatalf("x problems: %v", errors.Join(ps...))
	}
	for _, n := range []string{"ra", "rb", "px1", "px2"} {
		d.answers[n] = accept
	}
	create := func(repo string) item.Item {
		f := item.Fields{Kind: ptr("story"), Title: ptr("a"), Tags: &[]string{"risk:high"}, Workflow: ptr("flow")}
		if repo != "" {
			f.Repo = ptr(repo)
		}
		it, err := k.Create(f, "me")
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	move := func(it item.Item, to string, prefer map[string]string) TransitionResult {
		t.Helper()
		res, err := k.TransitionPrefer(context.Background(), it.ID, to, "me", "", prefer)
		if err != nil || !res.Moved {
			t.Fatalf("%s to %s: %+v %v", it.ID, to, res, err)
		}
		return res
	}
	seen := func() string {
		b, _ := os.ReadFile(probe)
		_ = os.Remove(probe)
		return strings.TrimSpace(string(b))
	}
	self := create("")
	res := move(self, "mid", map[string]string{"review": "rb"})
	if g := res.Gates[0]; g.Binding != "rb" || g.Selection == nil || !slices.Equal(g.Selection.Eligible, []string{"ra", "rb"}) {
		t.Fatalf("self: %+v", res.Gates)
	}
	if got := seen(); got != "rb|ra,rb" {
		t.Fatalf("self after-check saw %q", got)
	}
	part := create("x")
	res = move(part, "mid", map[string]string{"review": "px2"})
	if g := res.Gates[0]; g.Binding != "px2" || g.Selection == nil || !slices.Equal(g.Selection.Eligible, []string{"px1", "px2"}) {
		t.Fatalf("part: %+v", res.Gates)
	}
	if got := seen(); got != "px2|px1,px2" {
		t.Fatalf("part after-check saw %q", got)
	}
	other := create("")
	if _, err := k.TransitionPrefer(context.Background(), other.ID, "mid", "me", "", map[string]string{"review": "px2"}); err == nil || !strings.Contains(err.Error(), `"px2" is not eligible`) {
		t.Fatalf("a part binding preferred on a self story: %v", err)
	}

	move(part, "open", nil)
	res = move(part, "mid", nil)
	if g := res.Gates[0]; g.Result != gate.Carried || g.Selection == nil || g.Selection.Chosen != "px2" || g.Selection.Reason != gate.ReasonCarried {
		t.Fatalf("unchanged part slot did not carry: %+v", res.Gates)
	}
	if got := seen(); got != "px2|px1,px2" {
		t.Fatalf("carried after-check saw %q", got)
	}
	move(part, "open", nil)
	write(t, partSettings, partReviewRule+"[review.select.review]\nhigh = [\"px1\", \"rb\"]\n")
	k.Close()
	k, d = openPartReview(t, root)
	for _, n := range []string{"ra", "rb", "px1", "px2"} {
		d.answers[n] = accept
	}
	res, err := k.TransitionPrefer(context.Background(), part.ID, "mid", "me", "", nil)
	if err != nil || !res.Moved {
		t.Fatalf("re-move: %+v %v", res, err)
	}
	if g := res.Gates[0]; g.Result != gate.Accept || g.Binding != "px1" || !slices.Equal(g.Selection.Eligible, []string{"px1", "rb"}) {
		t.Fatalf("a changed part slot carried: %+v", res.Gates)
	}
}

func TestPartSelectNamesAnAgentItsCatalogLacks(t *testing.T) {
	root := partReviewRoot(t, partReviewRule+"[review.select.review]\nhigh = [\"ghost\"]\n")
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	msg := errors.Join(cfg.Unresolved()["x"]...)
	if msg == nil || !strings.Contains(msg.Error(), "repos/x/satelle.toml") || !strings.Contains(msg.Error(), `[review.select.review] high: agent "ghost" is not in the agents catalog`) {
		t.Fatalf("part problems %v", msg)
	}
}
