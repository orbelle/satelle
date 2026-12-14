//go:build !windows

package gate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/judgequota"
	"github.com/bobmcallan/satelle/internal/workflow"
)

type systemRecorder struct {
	*fakeDispatcher
	mu     sync.Mutex
	system map[string]string
}

func (s *systemRecorder) Dispatch(ctx context.Context, role agent.Role, req agent.Request) (agent.Result, error) {
	s.mu.Lock()
	s.system[req.Binding.Name] = req.System
	s.mu.Unlock()
	return s.fakeDispatcher.Dispatch(ctx, role, req)
}

func slotRun(slot []string, gate workflow.Gate) (Run, *fakeDispatcher, *systemRecorder) {
	if gate.Skill == "" {
		gate = workflow.Gate{Skill: "judge", Agent: "y1"}
	}
	r, d := setup([]workflow.Group{{Mode: workflow.Sequential, Gates: []string{"review"}}}, map[string]workflow.Gate{"review": gate})
	for _, n := range []string{"ra", "rb", "rc", "rx"} {
		r.Agents[n] = agent.Binding{Name: n, Command: "claude", Model: "model-" + n}
		d.answers[n] = yes
	}
	r.Review = workflow.Review{TierTag: "risk", Select: map[string]map[string][]string{"review": {"high": slot, "low": {"ra"}}}}
	r.Item.Tags = []string{"risk:high"}
	rec := &systemRecorder{fakeDispatcher: d, system: map[string]string{}}
	r.Dispatcher = rec
	return r, d, rec
}

func withFallback(r Run, from, to string) {
	b := r.Agents[from]
	b.Fallback = to
	r.Agents[from] = b
}

func TestSelectPreferredBindingJudges(t *testing.T) {
	for _, want := range []string{"rb", "ra"} {
		r, d, rec := slotRun([]string{"ra", "rb"}, workflow.Gate{})
		r.Prefer = map[string]string{"review": want}
		rs, pass := r.Execute(context.Background())
		if !pass || len(rs) != 1 || rs[0].Result != Accept {
			t.Fatalf("prefer %s: %v %+v", want, pass, rs)
		}
		if !slices.Equal(d.calls, []string{want}) || rec.system[want] != "judge it" {
			t.Fatalf("prefer %s: calls %v system %q", want, d.calls, rec.system[want])
		}
		got := rs[0]
		s := got.Selection
		b := r.Agents[want]
		if got.Binding != want || got.Tier != "high" || got.Command != b.Command || got.Model != b.Model || s == nil ||
			s.Requested != want || s.Chosen != want || s.Tier != "high" || s.Harness != agent.Preset(b) || s.Harness == "" ||
			s.Reason != ReasonRequested || !slices.Equal(s.Eligible, []string{"ra", "rb"}) || len(got.Members) != 0 || got.FallbackFrom != nil {
			t.Fatalf("prefer %s: %+v selection %+v", want, got, s)
		}
	}
}

func TestSelectNoPreferenceConfiguredOrder(t *testing.T) {
	r, d, _ := slotRun([]string{"rb", "ra"}, workflow.Gate{})
	rs, _ := r.Execute(context.Background())
	if !slices.Equal(d.calls, []string{"rb"}) || rs[0].Binding != "rb" || rs[0].Selection.Reason != ReasonConfigured || rs[0].Selection.Requested != "" {
		t.Fatalf("calls %v %+v %+v", d.calls, rs[0], rs[0].Selection)
	}
}

func TestSelectSkipsQuotaToNextEligible(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	book := judgequota.Book{Path: judgequota.Path(t.TempDir()), Now: func() time.Time { return now }}
	if _, ok := book.Refused("ra", quotaRefusal); !ok {
		t.Fatal("the quota refusal was not remembered")
	}
	r, d, _ := slotRun([]string{"ra", "rb"}, workflow.Gate{})
	r.Quota = &book
	rs, _ := r.Execute(context.Background())
	s := rs[0].Selection
	if rs[0].Result != Accept || !slices.Equal(d.calls, []string{"rb"}) || s == nil || s.Chosen != "rb" || len(s.Tried) != 1 {
		t.Fatalf("calls %v %+v %+v", d.calls, rs[0], s)
	}
	if tr := s.Tried[0]; tr.Binding != "ra" || !tr.Skipped || tr.QuotaUntil.IsZero() || !strings.HasPrefix(s.Reason, "ra unavailable: skipped: out of quota") ||
		!strings.HasSuffix(s.Reason, "next eligible") {
		t.Fatalf("tried %+v reason %q", s.Tried, s.Reason)
	}
	b, _ := json.Marshal(rs[0])
	if !strings.Contains(string(b), `"quota_until"`) || !strings.Contains(string(b), `"skipped":true`) || strings.Contains(string(b), "fallback_from") {
		t.Fatalf("ledger record %s", b)
	}
}

func TestSelectDispatchFailureToNextEligible(t *testing.T) {
	r, d, _ := slotRun([]string{"ra", "rb"}, workflow.Gate{})
	d.errs = map[string]error{"ra": errors.New("not signed in")}
	rs, _ := r.Execute(context.Background())
	s := rs[0].Selection
	if rs[0].Result != Accept || !slices.Equal(d.calls, []string{"ra", "rb"}) || s.Chosen != "rb" || len(s.Tried) != 1 ||
		!strings.Contains(s.Tried[0].Error, "not signed in") || s.Tried[0].Skipped || rs[0].FallbackFrom != nil {
		t.Fatalf("calls %v %+v %+v", d.calls, rs[0], s)
	}
}

func TestSelectFallbackDoesNotReorder(t *testing.T) {
	r, d, _ := slotRun([]string{"ra", "rb", "rc"}, workflow.Gate{})
	withFallback(r, "ra", "rc")
	d.errs = map[string]error{"ra": errors.New("down")}
	rs, _ := r.Execute(context.Background())
	if !slices.Equal(d.calls, []string{"ra", "rb"}) || rs[0].Binding != "rb" || len(rs[0].Selection.Tried) != 1 {
		t.Fatalf("one down: calls %v %+v", d.calls, rs[0].Selection)
	}
	r, d, _ = slotRun([]string{"ra", "rb", "rc"}, workflow.Gate{})
	withFallback(r, "ra", "rc")
	d.errs = map[string]error{"ra": errors.New("down"), "rb": errors.New("down")}
	rs, _ = r.Execute(context.Background())
	var tried []string
	for _, x := range rs[0].Selection.Tried {
		tried = append(tried, x.Binding)
	}
	if !slices.Equal(d.calls, []string{"ra", "rb", "rc"}) || rs[0].Binding != "rc" || !slices.Equal(tried, []string{"ra", "rb"}) {
		t.Fatalf("two down: calls %v tried %v", d.calls, tried)
	}
}

func TestSelectIgnoresOutOfSetFallback(t *testing.T) {
	r, d, _ := slotRun([]string{"ra"}, workflow.Gate{})
	withFallback(r, "ra", "rx")
	d.errs = map[string]error{"ra": errors.New("down")}
	rs, pass := r.Execute(context.Background())
	if pass || rs[0].Result != Error || slices.Contains(d.calls, "rx") {
		t.Fatalf("calls %v %+v", d.calls, rs[0])
	}
}

func TestSelectRejectIsFinal(t *testing.T) {
	r, d, _ := slotRun([]string{"ra", "rb"}, workflow.Gate{})
	d.answers["ra"] = no
	rs, _ := r.Execute(context.Background())
	if rs[0].Result != Reject || rs[0].Binding != "ra" || len(d.calls) != 1 {
		t.Fatalf("reject: calls %v %+v", d.calls, rs[0])
	}
	r, d, _ = slotRun([]string{"ra", "rb"}, workflow.Gate{})
	d.answers["ra"] = "no verdict here"
	rs, _ = r.Execute(context.Background())
	if rs[0].Binding != "ra" || len(d.calls) != 1 || rs[0].Result == Accept {
		t.Fatalf("no verdict: calls %v %+v", d.calls, rs[0])
	}
	r, d, _ = slotRun([]string{"ra", "rb"}, workflow.Gate{Skill: "judge", Agent: "y1", Timeout: "50ms"})
	r.Dispatcher = &blockingDispatcher{fakeDispatcher: d, block: map[string]bool{"ra": true}}
	rs, _ = r.Execute(context.Background())
	if rs[0].Result != Error || rs[0].Binding != "ra" || !slices.Equal(d.calls, []string{"ra"}) {
		t.Fatalf("timeout: calls %v %+v", d.calls, rs[0])
	}
}

func TestSelectOutOfTierAtDispatch(t *testing.T) {
	r, d, _ := slotRun([]string{"ra", "rb"}, workflow.Gate{})
	r.Prefer = map[string]string{"review": "rb"}
	r.Item.Tags = []string{"risk:low"}
	rs, pass := r.Execute(context.Background())
	if pass || rs[0].Result != Error || len(d.calls) != 0 || !strings.Contains(rs[0].Notes, "not eligible") {
		t.Fatalf("out of tier: calls %v %+v", d.calls, rs[0])
	}
	r.Item.Tags = []string{"risk:mid"}
	rs, pass = r.Execute(context.Background())
	if pass || rs[0].Result != Error || len(d.calls) != 0 || !strings.Contains(rs[0].Notes, "no single-judge slot") {
		t.Fatalf("no slot at tier: calls %v %+v", d.calls, rs[0])
	}
}

func TestSelectExhaustedIsError(t *testing.T) {
	r, d, _ := slotRun([]string{"ra", "rb"}, workflow.Gate{})
	d.errs = map[string]error{"ra": errors.New("down a"), "rb": errors.New("down b")}
	rs, pass := r.Execute(context.Background())
	if pass || rs[0].Result != Error || rs[0].Result == Reject || !strings.Contains(rs[0].Notes, "no eligible judge could be asked") ||
		!strings.Contains(rs[0].Notes, "ra (model model-ra") || !strings.Contains(rs[0].Notes, "rb (model model-rb") || len(rs[0].Selection.Tried) != 2 {
		t.Fatalf("%v %+v", pass, rs[0])
	}
}

func TestSelectCarry(t *testing.T) {
	prior := func(sel *Selection) []Result {
		return []Result{{Transition: "s0->s1", Gate: "review", Result: Accept, Coverage: "cov:", Tier: "high", Binding: "ra", Selection: sel}}
	}
	gate := workflow.Gate{Skill: "judge", Agent: "y1", Carry: true}
	for _, c := range []struct {
		name    string
		slot    []string
		prefer  string
		sel     *Selection
		cov     string
		carried bool
		judge   string
	}{
		{"same", []string{"ra", "rb"}, "", &Selection{Eligible: []string{"ra", "rb"}, Chosen: "ra"}, "", true, ""},
		{"preferred another", []string{"ra", "rb"}, "rb", &Selection{Eligible: []string{"ra", "rb"}, Chosen: "ra"}, "", false, "rb"},
		{"preferred the same", []string{"ra", "rb"}, "ra", &Selection{Eligible: []string{"ra", "rb"}, Chosen: "ra"}, "", true, ""},
		{"list changed", []string{"ra", "rc"}, "", &Selection{Eligible: []string{"ra", "rb"}, Chosen: "ra"}, "", false, "ra"},
		{"coverage changed", []string{"ra", "rb"}, "", &Selection{Eligible: []string{"ra", "rb"}, Chosen: "ra"}, "cov:other", false, "ra"},
		{"no prior selection", []string{"ra", "rb"}, "", nil, "", false, "ra"},
	} {
		r, d, _ := slotRun(c.slot, gate)
		r.Prior = prior(c.sel)
		if c.cov != "" {
			r.Prior[0].Coverage = c.cov
		}
		if c.prefer != "" {
			r.Prefer = map[string]string{"review": c.prefer}
		}
		rs, _ := r.Execute(context.Background())
		got := rs[0]
		if c.carried {
			if got.Result != Carried || len(d.calls) != 0 || got.Selection == nil || got.Selection.Reason != ReasonCarried || got.Selection.Chosen != "ra" || got.Binding != "ra" {
				t.Errorf("%s: want carried, got %+v %+v calls %v", c.name, got, got.Selection, d.calls)
			}
			continue
		}
		if got.Result != Accept || !slices.Equal(d.calls, []string{c.judge}) {
			t.Errorf("%s: want judged by %s, got %s calls %v", c.name, c.judge, got.Result, d.calls)
		}
	}
	r, d := setup([]workflow.Group{{Mode: workflow.Sequential, Gates: []string{"review"}}}, map[string]workflow.Gate{"review": gate})
	r.Prior = prior(&Selection{Eligible: []string{"ra"}, Chosen: "ra"})
	r.Prior[0].Tier = ""
	if rs, _ := r.Execute(context.Background()); rs[0].Result != Accept || !slices.Equal(d.calls, []string{"y1"}) {
		t.Errorf("a slot accept carried into a fixed-judge gate: %+v calls %v", rs[0], d.calls)
	}
}

const selectionProbe = `printf '%s|%s|%s|%s\n' "$SATELLE_GATE_TIER" "$SATELLE_GATE_REQUESTED" "$SATELLE_GATE_CHOSEN" "$SATELLE_GATE_ELIGIBLE" >> "$PROBE"
cat >> "$PROBE"; echo >> "$PROBE"
[ "$SATELLE_GATE_CHOSEN" != "$REFUSE" ]`

func TestSelectVisibleToAfterCheck(t *testing.T) {
	probe := filepath.Join(t.TempDir(), "probe")
	t.Setenv("PROBE", probe)
	t.Setenv("REFUSE", "nobody")
	run := func(prior []Result, prefer string) Result {
		r, _, _ := slotRun([]string{"ra", "rb"}, workflow.Gate{Skill: "judge", Agent: "y1", Carry: true, After: []string{"probe"}})
		r.Skills["probe"] = checkSkill(selectionProbe)
		r.Dir, r.Prior = t.TempDir(), prior
		if prefer != "" {
			r.Prefer = map[string]string{"review": prefer}
		}
		rs, _ := r.Execute(context.Background())
		return rs[0]
	}
	read := func() string {
		b, _ := os.ReadFile(probe)
		_ = os.Remove(probe)
		return string(b)
	}
	judged := run(nil, "rb")
	out := read()
	if judged.Result != Accept || !strings.HasPrefix(out, "high|rb|rb|ra,rb\n") || !strings.Contains(out, `"selection":{"slot":"review","tier":"high","eligible":["ra","rb"],"requested":"rb","chosen":"rb"`) {
		t.Fatalf("judged: %+v\n%s", judged, out)
	}
	carried := run([]Result{{Transition: "s0->s1", Gate: "review", Result: Accept, Coverage: "cov:", Tier: "high", Binding: "rb", Selection: judged.Selection}}, "")
	out = read()
	if carried.Result != Carried || !strings.HasPrefix(out, "high||rb|ra,rb\n") || !strings.Contains(out, `"reason":"carried"`) {
		t.Fatalf("carried: %+v\n%s", carried, out)
	}
	t.Setenv("REFUSE", "rb")
	if refused := run(nil, "rb"); refused.Result != Reject {
		t.Fatalf("a check could not refuse the effective choice: %+v", refused)
	}
	read()
}

func TestNoSelectUnchanged(t *testing.T) {
	probe := filepath.Join(t.TempDir(), "probe")
	t.Setenv("PROBE", probe)
	t.Setenv("REFUSE", "nobody")
	envProbe := `env | grep '^SATELLE_GATE_' | sort >> "$PROBE"; cat >> "$PROBE"`
	r, d := fallbackRun(workflow.Gate{Skill: "judge", Agent: "dead", After: []string{"probe"}}, map[string]string{"dead": "y1"})
	d.errs = map[string]error{"dead": errors.New("down")}
	r.Skills["probe"] = checkSkill(envProbe)
	r.Dir = t.TempDir()
	r.Review = workflow.Review{TierTag: "risk", Select: map[string]map[string][]string{"other": {"high": {"y2"}}}}
	r.Item.Tags = []string{"risk:high"}
	rs, _ := r.Execute(context.Background())
	b, _ := json.Marshal(rs[0])
	if rs[0].Result != Accept || rs[0].Binding != "y1" || rs[0].FallbackFrom == nil || rs[0].FallbackFrom.Binding != "dead" || rs[0].Selection != nil || strings.Contains(string(b), "selection") {
		t.Fatalf("fixed judge with fallback: %s", b)
	}
	r, d = setup([]workflow.Group{{Mode: workflow.Sequential, Gates: []string{"g"}}}, map[string]workflow.Gate{"g": {Skill: "judge", Agent: "y1", After: []string{"probe"}}})
	r.Skills["probe"] = checkSkill(envProbe)
	r.Dir = t.TempDir()
	r.Review = workflow.Review{TierTag: "risk", Panels: map[string]map[string][]string{"g": {"high": {"y1", "y2", "n1"}}}}
	r.Item.Tags = []string{"risk:high"}
	tierPanel := workflow.Gate{Skill: "judge", Agent: "y1", Combine: workflow.CombineMost, After: []string{"probe"}}
	r.Workflow.Gates["g"] = tierPanel
	rs, _ = r.Execute(context.Background())
	b, _ = json.Marshal(rs[0])
	if rs[0].Result != Accept || len(rs[0].Members) != 3 || !sameSet(d.calls, []string{"y1", "y2", "n1"}) || strings.Contains(string(b), "selection") {
		t.Fatalf("tier panel: calls %v %s", d.calls, b)
	}
	got, _ := os.ReadFile(probe)
	for _, v := range []string{"SATELLE_GATE_TIER", "SATELLE_GATE_REQUESTED", "SATELLE_GATE_CHOSEN", "SATELLE_GATE_ELIGIBLE", `"selection"`} {
		if strings.Contains(string(got), v) {
			t.Errorf("a gate without the opt-in exposed %s to its after-check:\n%s", v, got)
		}
	}
	if !strings.Contains(string(got), "SATELLE_GATE_BINDING=") {
		t.Fatalf("the probe did not run:\n%s", got)
	}
}
