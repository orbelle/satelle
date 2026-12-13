package workflow

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestReviewResolve(t *testing.T) {
	r := Review{TierTag: "k", Panels: map[string]map[string][]string{"g": {"t1": {"a"}, "t2": {"b", "c"}}}}
	agentOnly := Gate{Skill: "s", Agent: "x", Carry: true}
	panel := Gate{Skill: "s", Panel: []string{"x", "y"}, Combine: CombineAny}
	for _, c := range []struct {
		name    string
		review  Review
		gate    string
		g       Gate
		tiers   []string
		judges  string
		combine string
		tier    string
		err     bool
	}{
		{"agent-only gate takes the tier panel and all", r, "g", agentOnly, []string{"t2"}, "b,c", CombineAll, "t2", false},
		{"own combine kept", r, "g", panel, []string{"t2"}, "b,c", CombineAny, "t2", false},
		{"one-judge tier", r, "g", panel, []string{"t1"}, "a", CombineAny, "t1", false},
		{"no tier tag", r, "g", panel, nil, "x,y", CombineAny, "", false},
		{"tier with no panel", r, "g", panel, []string{"t9"}, "x,y", CombineAny, "", false},
		{"gate not named", r, "other", agentOnly, []string{"t2"}, "x", "", "", false},
		{"no review table", Review{}, "g", agentOnly, []string{"t2"}, "x", "", "", false},
		{"two tiers", r, "g", panel, []string{"t1", "t2"}, "x,y", CombineAny, "", true},
	} {
		got, tier, err := c.review.Resolve(c.gate, c.g, c.tiers)
		if (err != nil) != c.err {
			t.Errorf("%s: err %v", c.name, err)
		}
		if strings.Join(got.Judges(), ",") != c.judges || got.Combine != c.combine || tier != c.tier {
			t.Errorf("%s: judges %v combine %q tier %q, want %s %q %q", c.name, got.Judges(), got.Combine, tier, c.judges, c.combine, c.tier)
		}
		if got.Skill != c.g.Skill || got.Carry != c.g.Carry {
			t.Errorf("%s: the gate's own skill or carry changed: %+v", c.name, got)
		}
	}
	if _, _, err := r.Resolve("g", panel, []string{"t1", "t2"}); err == nil || !strings.Contains(err.Error(), "t1, t2") {
		t.Errorf("two tiers: %v", err)
	}
}

func TestReviewValidate(t *testing.T) {
	gates := func(name string) (bool, bool) {
		switch name {
		case "judged":
			return true, false
		case "checked":
			return true, true
		}
		return false, false
	}
	agents := func(n string) bool { return n == "a" || n == "b" }
	for _, c := range []struct {
		review Review
		want   string
	}{
		{Review{TierTag: "k", Panels: map[string]map[string][]string{"judged": {"t": {"a", "b"}}}}, ""},
		{Review{}, ""},
		{Review{Panels: map[string]map[string][]string{"judged": {"t": {"a"}}}}, "tier_tag is not"},
		{Review{TierTag: "  "}, "tier_tag is blank"},
		{Review{TierTag: "k:v"}, "holds ':'"},
		{Review{TierTag: "k", Panels: map[string]map[string][]string{"missing": {"t": {"a"}}}}, `no workflow has a gate "missing"`},
		{Review{TierTag: "k", Panels: map[string]map[string][]string{"checked": {"t": {"a"}}}}, "runs a check skill"},
		{Review{TierTag: "k", Panels: map[string]map[string][]string{"judged": {"t": {}}}}, "lists no agent"},
		{Review{TierTag: "k", Panels: map[string]map[string][]string{"judged": {"t": {"a", "a"}}}}, `agent "a" twice`},
		{Review{TierTag: "k", Panels: map[string]map[string][]string{"judged": {"t": {"ghost"}}}}, `agent "ghost" is not in the agents catalog`},
	} {
		var msgs []string
		for _, e := range c.review.Validate("satelle.toml", gates, agents) {
			msgs = append(msgs, e.Error())
		}
		all := strings.Join(msgs, "\n")
		if c.want == "" && all != "" || c.want != "" && !strings.Contains(all, c.want) {
			t.Errorf("%+v: problems %q, want %q", c.review, all, c.want)
		}
	}
}

func TestReviewAgents(t *testing.T) {
	r := Review{Panels: map[string]map[string][]string{"g": {"t1": {"b"}, "t2": {"a", "b"}}}}
	if got := strings.Join(r.Agents("g"), ","); got != "a,b" {
		t.Errorf("Agents = %s", got)
	}
	if got := r.Agents("other"); len(got) != 0 {
		t.Errorf("Agents of an unnamed gate = %v", got)
	}
}

func TestReviewValidateNamesTheFile(t *testing.T) {
	r := Review{Panels: map[string]map[string][]string{"g": {"t": {"a"}}}}
	errs := r.Validate("repos/x/satelle.toml", func(string) (bool, bool) { return true, false }, func(string) bool { return true })
	if len(errs) != 1 || !strings.HasPrefix(errs[0].Error(), "repos/x/satelle.toml: [review]") {
		t.Errorf("problems %v, want one under repos/x/satelle.toml", errs)
	}
}

func TestReviewWith(t *testing.T) {
	shared := Review{TierTag: "risk", Panels: map[string]map[string][]string{
		"review": {"high": {"a"}, "low": {"b"}},
		"code":   {"high": {"c"}},
	}}
	for _, c := range []struct {
		name string
		part Review
		want Review
	}{
		{"empty part keeps shared", Review{}, shared},
		{"part gate replaces every tier of it", Review{Panels: map[string]map[string][]string{"review": {"high": {"p"}}}},
			Review{TierTag: "risk", Panels: map[string]map[string][]string{"review": {"high": {"p"}}, "code": {"high": {"c"}}}}},
		{"part names a new gate", Review{TierTag: "risk", Panels: map[string]map[string][]string{"sec": {"high": {"s"}}}},
			Review{TierTag: "risk", Panels: map[string]map[string][]string{"review": {"high": {"a"}, "low": {"b"}}, "code": {"high": {"c"}}, "sec": {"high": {"s"}}}}},
	} {
		got := shared.With(c.part)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: With = %+v, want %+v", c.name, got, c.want)
		}
	}
	if got := (Review{}).With(Review{TierTag: "k", Panels: map[string]map[string][]string{"g": {"t": {"a"}}}}); got.TierTag != "k" || len(got.Panels["g"]["t"]) != 1 {
		t.Errorf("With over no shared review = %+v", got)
	}
	if len(shared.Panels["review"]) != 2 {
		t.Errorf("With changed the shared review: %+v", shared)
	}
}

func TestReviewSelectSlot(t *testing.T) {
	sel := map[string]map[string][]string{"g": {"high": {"ra", "rb"}}}
	part := Review{Select: sel}
	if part.Empty() {
		t.Fatal("a review holding only select is empty")
	}
	if got := (Review{TierTag: "risk"}).With(part); !reflect.DeepEqual(got.Select, sel) || got.Panels != nil {
		t.Fatalf("With a select-only part = %+v", got)
	}
	shared := Review{TierTag: "risk", Panels: map[string]map[string][]string{"g": {"high": {"p"}}, "h": {"high": {"q"}}}}
	got := shared.With(part)
	if _, ok := got.Panels["g"]; ok || !reflect.DeepEqual(got.Select["g"], sel["g"]) || len(got.Panels["h"]["high"]) != 1 {
		t.Fatalf("a part slot over a shared panel: %+v", got)
	}
	back := Review{TierTag: "risk", Select: sel}.With(Review{Panels: map[string]map[string][]string{"g": {"high": {"p"}}}})
	if _, ok := back.Select["g"]; ok || len(back.Panels["g"]["high"]) != 1 {
		t.Fatalf("a part panel over a shared slot: %+v", back)
	}
	if got := shared.With(Review{Panels: map[string]map[string][]string{"h": {"high": {"z"}}}}); !reflect.DeepEqual(got.Panels["g"], shared.Panels["g"]) || got.Select != nil {
		t.Fatalf("With without select changed the panels: %+v", got)
	}

	rev := Review{TierTag: "risk", Select: sel}
	g, tier, err := rev.Resolve("g", Gate{Agent: "own", Panel: []string{"x"}}, []string{"high"})
	if err != nil || tier != "high" || g.Agent != "ra" || g.Panel != nil || !slices.Equal(rev.Eligible("g", tier), []string{"ra", "rb"}) {
		t.Fatalf("resolve: %+v %q %v", g, tier, err)
	}
	if g, tier, _ := rev.Resolve("g", Gate{Agent: "own"}, []string{"low"}); g.Agent != "own" || tier != "" || rev.Eligible("g", "low") != nil {
		t.Fatalf("a tier with no slot: %+v %q", g, tier)
	}
	if !slices.Equal(rev.SelectAgents("g"), []string{"ra", "rb"}) || len(rev.Agents("g")) != 0 {
		t.Fatalf("agents %v %v", rev.SelectAgents("g"), rev.Agents("g"))
	}
	if !slices.Equal(rev.Tiers([]string{"risk:high", "x:y", "risk:high"}), []string{"high"}) {
		t.Fatalf("tiers %v", rev.Tiers([]string{"risk:high"}))
	}
}
