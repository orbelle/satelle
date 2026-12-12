//go:build !windows

package kernel

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/item"
)

const reviewTable = `
[review]
tier_tag = "risk"
[review.panels.review]
low = ["r1"]
high = ["r1", "r2"]
`

func reviewRoot(t *testing.T, settings string) string {
	t.Helper()
	root := overrideRoot(t, settings, "")
	f, err := os.OpenFile(filepath.Join(root, "agents.toml"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("[agents.r2]\ncommand = \"cursor-agent\"\nmodel = \"m2\"\ntools = [\"Read\", \"Grep\", \"Glob\"]\n"); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestReviewTierRecordedOnGateRun(t *testing.T) {
	root := reviewRoot(t, reviewTable)
	k, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	d := &fakeDispatcher{answers: map[string]string{"doer": "did it", "r1": accept, "r2": accept}}
	k.Dispatcher = d
	ctx := context.Background()
	it, err := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("t"), Tags: &[]string{"risk:high"}}, "me")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Transition(ctx, it.ID, "work", "me"); err != nil {
		t.Fatal(err)
	}
	dry, err := k.GateDry(ctx, GateDryRequest{Ref: "flow/review", Item: it.ID, From: "work", To: "closed", ShowInput: true})
	if err != nil || dry.Input == nil || dry.Input.Tier != "high" || strings.Join(dry.Input.Judges, ",") != "r1,r2" {
		t.Fatalf("dry input: %v %+v", err, dry.Input)
	}
	if _, err := k.Perform(ctx, it.ID, "me"); err != nil {
		t.Fatal(err)
	}
	if res, err := k.Transition(ctx, it.ID, "closed", "me"); err != nil || !res.Moved {
		t.Fatalf("close: %v %+v", err, res)
	}
	ev, err := k.Ledger.Read(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	var res gate.Result
	for _, e := range ev {
		if e.Kind == gate.KindRun {
			_ = e.Decode(&res)
		}
	}
	if res.Tier != "high" || res.Binding != "r1,r2" || len(res.Members) != 2 {
		t.Errorf("gate.run %+v, want tier high judged by r1 and r2", res)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	judges := map[string]bool{}
	for _, r := range d.reqs {
		if r.Binding.Name != "doer" {
			judges[r.Binding.Name] = true
		}
	}
	if len(judges) != 2 || !judges["r1"] || !judges["r2"] {
		t.Errorf("dispatched judges %v, want r1 and r2", judges)
	}
}

func TestATierRecordedMidTransitionPicksTheLaterPanel(t *testing.T) {
	root := reviewRoot(t, reviewTable)
	flow := filepath.Join(root, "workflows", "flow.toml")
	body := strings.Replace(readFile(t, flow), `groups = [{ gates = ["review"] }]`, `groups = [{ mode = "sequential", gates = ["rate", "review"] }]`, 1)
	write(t, flow, body+"[gates.rate]\nskill = \"review\"\nagent = \"rater\"\n")
	f, err := os.OpenFile(filepath.Join(root, "agents.toml"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("[agents.rater]\ncommand = \"claude\"\nmodel = \"m3\"\ntools = [\"Read\", \"Grep\", \"Glob\"]\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	k, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	for _, c := range []struct {
		tier, binding string
		judges        []string
	}{
		{"low", "r1", []string{"r1"}},
		{"high", "r1,r2", []string{"r1", "r2"}},
	} {
		t.Run(c.tier, func(t *testing.T) {
			d := &fakeDispatcher{answers: map[string]string{"doer": "did it", "rater": accept, "r1": accept, "r2": accept}}
			k.Dispatcher = d
			ctx := context.Background()
			it, err := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("t")}, "me")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := k.Transition(ctx, it.ID, "work", "me"); err != nil {
				t.Fatal(err)
			}
			if _, err := k.Perform(ctx, it.ID, "me"); err != nil {
				t.Fatal(err)
			}
			d.onDispatch = func(_ agent.Role, req agent.Request) {
				if req.Binding.Name == "rater" {
					if _, err := k.Update(it.ID, item.Fields{Tags: &[]string{"risk:" + c.tier}}, "me"); err != nil {
						t.Errorf("record the tier: %v", err)
					}
				}
			}
			if res, err := k.Transition(ctx, it.ID, "closed", "me"); err != nil || !res.Moved {
				t.Fatalf("close: %v %+v", err, res)
			}
			ev, err := k.Ledger.Read(it.ID)
			if err != nil {
				t.Fatal(err)
			}
			var review gate.Result
			for _, e := range ev {
				var res gate.Result
				if e.Kind == gate.KindRun && e.Decode(&res) == nil && res.Gate == "review" {
					review = res
				}
			}
			if review.Tier != c.tier || review.Binding != c.binding {
				t.Errorf("review gate.run %+v, want tier %s judged by %s", review, c.tier, c.binding)
			}
			d.mu.Lock()
			defer d.mu.Unlock()
			var judges []string
			for _, r := range d.reqs {
				if n := r.Binding.Name; n != "doer" && n != "rater" && !slices.Contains(judges, n) {
					judges = append(judges, n)
				}
			}
			slices.Sort(judges)
			if !slices.Equal(judges, c.judges) {
				t.Errorf("review judges %v, want %v", judges, c.judges)
			}
		})
	}
}

func TestReviewProblems(t *testing.T) {
	problems := func(rules string) string {
		var msgs []string
		for _, e := range Validate(reviewRoot(t, rules)) {
			msgs = append(msgs, e.Error())
		}
		return strings.Join(msgs, "\n")
	}
	if p := problems(reviewTable); p != "" {
		t.Errorf("a valid [review]: %q", p)
	}
	bad := "\n[review]\ntier_tag = \"risk\"\n[review.panels.review]\nlow = [\"ghost\"]\n[review.panels.nowhere]\nlow = [\"r1\"]\n"
	p := problems(bad)
	for _, w := range []string{`agent "ghost" is not in the agents catalog`, `no workflow has a gate "nowhere"`} {
		if !strings.Contains(p, w) {
			t.Errorf("validate %q lacks %q", p, w)
		}
	}
	if _, err := Open(Options{Root: reviewRoot(t, bad), Runtime: outsideRuntime(t, reviewRoot(t, bad))}); err == nil {
		t.Error("the kernel opened with a bad [review]")
	}
}

func TestReviewGateNameJudgedInOneWorkflowAndACheckInAnother(t *testing.T) {
	root := reviewRoot(t, reviewTable)
	write(t, filepath.Join(root, "skills", "probe.md"), "---\ntype: check\n---\n\n```check\nexit 0\n```\n")
	write(t, filepath.Join(root, "workflows", "other.toml"), `
[states.a]
start = true
[states.b]
terminal = true
[gates.review]
skill = "probe"
[[transition]]
from = ["a"]
to = "b"
groups = [{ gates = ["review"] }]
`)
	if p := Validate(root); len(p) != 0 {
		t.Errorf("a gate name judged in one workflow and a check in another is refused: %v", p)
	}
	write(t, filepath.Join(root, "workflows", "flow.toml"), strings.Replace(readFile(t, filepath.Join(root, "workflows", "flow.toml")), "skill = \"review\"\nagent = \"r1\"", "skill = \"probe\"", 1))
	var msgs []string
	for _, e := range Validate(root) {
		msgs = append(msgs, e.Error())
	}
	if all := strings.Join(msgs, "\n"); !strings.Contains(all, `gate "review" runs a check skill in every workflow`) {
		t.Errorf("a gate name that is a check everywhere: %q", all)
	}
}

func TestReviewUnknownKeysRefused(t *testing.T) {
	cases := []struct {
		name, extra, want, forbid string
	}{
		{"misspelt tier", "\n[review]\ntier = \"risk\"\n", "review.tier", ""},
		{"misspelt panel", "\n[review]\ntier_tag = \"risk\"\n[review.panel.review]\nlow = [\"r1\"]\n", "review.panel.review.low", ""},
		{"empty subtable", "\n[review]\ntier_tag = \"risk\"\n[review.extra]\n", "review.extra", ""},
		{"top-level reviews", "\n[reviews]\ntier_tag = \"risk\"\n", "reviews.tier_tag", ""},
		{"review alongside lenient hook", "\n[review]\ntier = \"risk\"\n[hook]\nrefreshh = false\n", "review.tier", "refreshh"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := reviewRoot(t, tc.extra)
			_, serr := LoadSettings(root)
			_, cerr := LoadConfig(root)
			_, oerr := Open(Options{Root: root, Runtime: outsideRuntime(t, root)})
			var vmsg []string
			for _, e := range Validate(root) {
				vmsg = append(vmsg, e.Error())
			}
			for fn, msg := range map[string]string{
				"LoadSettings": errText(serr),
				"LoadConfig":   errText(cerr),
				"Open":         errText(oerr),
				"Validate":     strings.Join(vmsg, "\n"),
			} {
				if msg == "" {
					t.Errorf("%s accepted %s", fn, tc.name)
					continue
				}
				if !strings.Contains(msg, SettingsFile) || !strings.Contains(msg, tc.want) {
					t.Errorf("%s error %q lacks %q and %q", fn, msg, SettingsFile, tc.want)
				}
				if tc.forbid != "" && strings.Contains(msg, tc.forbid) {
					t.Errorf("%s error %q leaked lenient key %q", fn, msg, tc.forbid)
				}
			}
		})
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
