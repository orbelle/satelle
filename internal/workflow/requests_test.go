package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeClass(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name+".toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRequestClasses(t *testing.T) {
	dir := t.TempDir()
	if cs, err := LoadRequestClasses(filepath.Join(dir, "missing")); err != nil || len(cs) != 0 {
		t.Fatalf("a missing directory: %v %v", cs, err)
	}
	writeClass(t, dir, "decision", "title = \"Decision\"\n[roles]\nops = [\"ada@example.com\"]\n")
	cs, err := LoadRequestClasses(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := cs["decision"]
	if c == nil || c.Title != "Decision" || len(c.Validate()) != 0 || c.Members("ops")[0] != "ada@example.com" {
		t.Fatalf("class %+v", c)
	}
	writeClass(t, dir, "bad", "title = \"x\"\nunknown = 1\n")
	if cs, err := LoadRequestClasses(dir); err == nil || cs["decision"] == nil {
		t.Errorf("an unknown key: %v (the other class must still load)", err)
	}
}

func TestRequestClassValidate(t *testing.T) {
	for body, want := range map[string]string{
		"title = \"\"\n":                           "title is required",
		"title = \"x\"\n[roles]\nops = []\n":       "ops has no members",
		"title = \"x\"\n[roles]\nops = [\"\"]\n":   "ops has an empty member",
		"title = \"x\"\n[roles]\n\"\" = [\"a\"]\n": "empty role name",
	} {
		dir := t.TempDir()
		writeClass(t, dir, "c", body)
		c, err := ParseRequestClass(filepath.Join(dir, "c.toml"))
		if err != nil {
			t.Fatal(err)
		}
		if errs := c.Validate(); len(errs) == 0 || !strings.Contains(errs[0].Error(), want) {
			t.Errorf("%q: %v, want %q", body, errs, want)
		}
	}
	dir := t.TempDir()
	writeClass(t, dir, "Bad_Name", "title = \"x\"\n")
	c, _ := ParseRequestClass(filepath.Join(dir, "Bad_Name.toml"))
	if errs := c.Validate(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "lower-case") {
		t.Errorf("a bad name: %v", errs)
	}
}

func TestRequestClassAddressee(t *testing.T) {
	c := &RequestClass{Name: "decision", Roles: map[string][]string{"ops": {"ada@example.com"}}}
	if a, err := c.Addressee([]string{"ada@example.com"}, ""); err != nil || a.Identities()[0] != "ada@example.com" {
		t.Errorf("identities: %v %v", a, err)
	}
	if a, err := c.Addressee(nil, "ops"); err != nil || a.Role() != "ops" {
		t.Errorf("role: %v %v", a, err)
	}
	for _, bad := range []struct {
		to   []string
		role string
		want string
	}{
		{[]string{"a"}, "ops", "not both"},
		{nil, "", "needs an addressee"},
		{nil, "nope", "declared roles: ops"},
		{[]string{" "}, "", "empty"},
	} {
		if _, err := c.Addressee(bad.to, bad.role); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%v %q: %v, want %q", bad.to, bad.role, err, bad.want)
		}
	}
}

func TestRequestClassProofAndAnswer(t *testing.T) {
	dir := t.TempDir()
	writeClass(t, dir, "strict", "title = \"Strict\"\nproof = \"terminal\"\nanswer = \"text\"\n")
	writeClass(t, dir, "plain", "title = \"Plain\"\n")
	cs, err := LoadRequestClasses(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c := cs["strict"]; c.ProofKind() != ProofTerminal || c.AnswerKind() != AnswerText || len(c.Validate()) != 0 {
		t.Errorf("strict: %s %s %v", c.ProofKind(), c.AnswerKind(), c.Validate())
	}
	if c := cs["plain"]; c.ProofKind() != ProofUnverified || c.AnswerKind() != AnswerOption || len(c.Validate()) != 0 {
		t.Errorf("plain: %s %s %v", c.ProofKind(), c.AnswerKind(), c.Validate())
	}
	for body, want := range map[string]string{
		"title = \"x\"\nproof = \"sso\"\n":   "proofs: terminal, unverified",
		"title = \"x\"\nanswer = \"vote\"\n": "answers: option, text",
	} {
		writeClass(t, dir, "odd", body)
		c, err := ParseRequestClass(filepath.Join(dir, "odd.toml"))
		if err != nil {
			t.Fatal(err)
		}
		errs := c.Validate()
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), want) {
			t.Errorf("%q: %v, want one error naming %q", body, errs, want)
		}
	}
}

func TestRequestClassActShape(t *testing.T) {
	for body, want := range map[string]string{
		"title = \"x\"\n[act]\nscript = \"../x.sh\"\n":                         "is not a path under .satelle",
		"title = \"x\"\n[act]\nscript = \"/abs.sh\"\n":                         "is not a path under .satelle",
		"title = \"x\"\n[act]\nscript = \"\"\n":                                "script is required",
		"title = \"x\"\n[act]\nscript = \"s.sh\"\nparams = [\"pr\", \"pr\"]\n": "names \"pr\" twice",
		"title = \"x\"\n[act]\nscript = \"s.sh\"\nparams = [\"Pr Number\"]\n":  "lower-case",
	} {
		dir := t.TempDir()
		writeClass(t, dir, "c", body)
		c, err := ParseRequestClass(filepath.Join(dir, "c.toml"))
		if err != nil {
			t.Fatal(err)
		}
		if errs := c.Validate(); len(errs) == 0 || !strings.Contains(errs[0].Error(), want) {
			t.Errorf("%q: %v, want %q", body, errs, want)
		}
	}
	dir := t.TempDir()
	writeClass(t, dir, "c", "title = \"x\"\n[act]\nscript = \"scripts/pr-vote.sh\"\nparams = [\"pr\", \"vote\"]\n")
	c, err := ParseRequestClass(filepath.Join(dir, "c.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if errs := c.Validate(); len(errs) != 0 || !c.DeclaresAct() || c.Act.Script != "scripts/pr-vote.sh" {
		t.Errorf("a valid act: %+v %v", c.Act, errs)
	}
}

func TestRequestClassAccept(t *testing.T) {
	dir := t.TempDir()
	writeClass(t, dir, "agents", "title = \"Agents\"\naccept = [\"relayed\", \"independent\"]\n")
	c, err := ParseRequestClass(filepath.Join(dir, "agents.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if errs := c.Validate(); len(errs) != 0 {
		t.Errorf("a valid accept: %v", errs)
	}
	if got := c.AcceptedKinds(); strings.Join(got, ",") != "relayed,independent" {
		t.Errorf("AcceptedKinds %v", got)
	}
	writeClass(t, dir, "plain", "title = \"Plain\"\n")
	if c, _ := ParseRequestClass(filepath.Join(dir, "plain.toml")); strings.Join(c.AcceptedKinds(), ",") != "person,relayed" {
		t.Errorf("no accept key gives %v, want person,relayed", c.AcceptedKinds())
	}
	for _, body := range []string{"accept = [\"bot\"]", "accept = []", "accept = [\"person\", \"person\"]"} {
		writeClass(t, dir, "odd", "title = \"Odd\"\n"+body+"\n")
		c, err := ParseRequestClass(filepath.Join(dir, "odd.toml"))
		if err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		errs := c.Validate()
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), c.File) || !strings.Contains(errs[0].Error(), "person, relayed, independent") {
			t.Errorf("%s: %v", body, errs)
		}
	}
}

const perRiskAccept = "[accept]\nlow = [\"person\", \"relayed\", \"independent\"]\nmedium = [\"person\", \"relayed\"]\nhigh = [\"person\"]\n"

func parseClass(t *testing.T, body string) *RequestClass {
	t.Helper()
	dir := t.TempDir()
	writeClass(t, dir, "risky", body)
	c, err := ParseRequestClass(filepath.Join(dir, "risky.toml"))
	if err != nil {
		t.Fatalf("%q: %v", body, err)
	}
	return c
}

func TestRequestClassAcceptPerRisk(t *testing.T) {
	c := parseClass(t, "title = \"Risky\"\n"+perRiskAccept)
	if errs := c.Validate(); len(errs) != 0 {
		t.Fatalf("a valid per-risk accept: %v", errs)
	}
	if !c.Accept.PerRisk() || strings.Join(c.AcceptedKinds(), ",") != "person" {
		t.Errorf("PerRisk %v, AcceptedKinds %v", c.Accept.PerRisk(), c.AcceptedKinds())
	}
	by := c.Accept.KindsByRisk()
	if strings.Join(by["low"], ",") != "person,relayed,independent" || strings.Join(by["medium"], ",") != "person,relayed" || strings.Join(by["high"], ",") != "person" {
		t.Errorf("KindsByRisk %v", by)
	}
	by["high"][0] = "relayed"
	by["low"] = nil
	if again := c.Accept.KindsByRisk(); again["high"][0] != "person" || len(again["low"]) != 3 {
		t.Errorf("mutating KindsByRisk changed the class: %v", again)
	}
	list := parseClass(t, "title = \"List\"\naccept = [\"person\", \"relayed\"]\n")
	if errs := list.Validate(); len(errs) != 0 || list.Accept.PerRisk() || list.Accept.KindsByRisk() != nil {
		t.Errorf("the list form: %v %v", errs, list.Accept.KindsByRisk())
	}
	var none *AcceptPolicy
	if none.KindsByRisk() != nil || strings.Join(none.AcceptedKinds(), ",") != "person,relayed" {
		t.Errorf("no accept key: %v", none.AcceptedKinds())
	}
}

func TestRequestClassAcceptPerRiskRefusals(t *testing.T) {
	for body, want := range map[string]string{
		"[accept]\nlow = [\"person\"]\nhigh = [\"person\"]\n":                                                      "accept table lacks medium; a per-risk accept names low, medium, high",
		perRiskAccept + "critical = [\"person\"]\n":                                                                "accept table key \"critical\" is not a risk; risks: low, medium, high",
		"[accept]\nlow = []\nmedium = [\"person\"]\nhigh = [\"person\"]\n":                                         "accept.low is empty",
		"[accept]\nlow = [\"person\"]\nmedium = [\"person\"]\nhigh = [\"bot\"]\n":                                  "accept.high \"bot\" is not an answer kind",
		"[accept]\nlow = [\"person\"]\nmedium = [\"person\", \"person\"]\nhigh = [\"person\"]\n":                   "accept.medium lists \"person\" more than once",
		"[accept]\nlow = [\"person\", \"relayed\"]\nmedium = [\"person\"]\nhigh = [\"person\", \"relayed\"]\n":     "accept.high lists relayed, which accept.medium does not; high's kinds must be a subset of medium's, and medium's of low's",
		"[accept]\nlow = [\"person\", \"relayed\"]\nmedium = [\"person\", \"independent\"]\nhigh = [\"person\"]\n": "accept.medium lists independent, which accept.low does not",
		"[assess]\nskill = \"assess-risk\"\nagent = \"judge\"\n":                                                   "[assess] needs a per-risk accept",
		"accept = [\"person\"]\n[assess]\nskill = \"assess-risk\"\nagent = \"judge\"\n":                            "[assess] needs a per-risk accept",
		perRiskAccept + "[assess]\nskill = \"assess-risk\"\nagent = \"judge\"\ntimeout = \"soon\"\n":               "[assess] timeout \"soon\" is not a positive duration",
		perRiskAccept + "[assess]\nskill = \"assess-risk\"\nagent = \"judge\"\ntimeout = \"0s\"\n":                 "[assess] timeout \"0s\" is not a positive duration",
		"[review]\nskill = \"review-request\"\nagent = \"judge\"\ntimeout = \"soon\"\n":                            "[review] timeout \"soon\" is not a positive duration",
		"[review]\nskill = \"review-request\"\nagent = \"judge\"\ntimeout = \"0s\"\n":                              "[review] timeout \"0s\" is not a positive duration",
	} {
		c := parseClass(t, "title = \"Risky\"\n"+body)
		errs := c.Validate()
		if len(errs) == 0 {
			t.Errorf("%q: accepted, want %q", body, want)
			continue
		}
		found := false
		for _, err := range errs {
			found = found || (strings.Contains(err.Error(), want) && strings.Contains(err.Error(), c.File))
		}
		if !found {
			t.Errorf("%q: %v, want one naming the file and %q", body, errs, want)
		}
	}
	dir := t.TempDir()
	writeClass(t, dir, "scalar", "title = \"S\"\naccept = \"person\"\n")
	if _, err := ParseRequestClass(filepath.Join(dir, "scalar.toml")); err == nil || !strings.Contains(err.Error(), "a table [accept] with low, medium and high") {
		t.Errorf("a scalar accept: %v", err)
	}
	writeClass(t, dir, "paths", "title = \"P\"\n"+perRiskAccept+"[assess]\nskill = \"s\"\nagent = \"a\"\npaths = [\"x\"]\n")
	if _, err := ParseRequestClass(filepath.Join(dir, "paths.toml")); err == nil || !strings.Contains(err.Error(), "assess.paths") {
		t.Errorf("an [assess] paths key: %v", err)
	}
}

func TestRequestClassValidateAssess(t *testing.T) {
	skills := map[string]Skill{
		"assess-risk": {Name: "assess-risk", Meta: map[string]string{}},
		"lint":        {Name: "lint", Meta: map[string]string{"type": "check"}},
	}
	skill := func(n string) (Skill, bool) { s, ok := skills[n]; return s, ok }
	agent := func(n string) bool { return n == "judge" || n == "j2" }
	ok := parseClass(t, "title = \"R\"\n"+perRiskAccept+"[assess]\nskill = \"assess-risk\"\npanel = [\"judge\", \"j2\"]\ntimeout = \"5m\"\n")
	if errs := append(ok.Validate(), ok.ValidateAssess(skill, agent)...); len(errs) != 0 {
		t.Fatalf("a valid [assess]: %v", errs)
	}
	if g := ok.Assess.Gate(); g.Combine != CombineAll || len(g.Judges()) != 2 {
		t.Errorf("Gate() %+v", g)
	}
	if errs := parseClass(t, "title = \"R\"\n").ValidateAssess(skill, agent); len(errs) != 0 {
		t.Errorf("no [assess]: %v", errs)
	}
	for assess, want := range map[string]string{
		"skill = \"missing\"\nagent = \"judge\"\n":                           "skill \"missing\" is not in skills/",
		"skill = \"lint\"\n":                                                 "skill \"lint\" is a check; an assessment is judged by an agent",
		"skill = \"assess-risk\"\nagent = \"judge\"\npanel = [\"j2\"]\n":     "names both agent and panel",
		"skill = \"assess-risk\"\nagent = \"stranger\"\n":                    "agent \"stranger\" is not in the agents catalog",
		"skill = \"assess-risk\"\npanel = [\"judge\"]\ncombine = \"some\"\n": "combine \"some\" is not",
		"skill = \"assess-risk\"\n":                                          "names neither agent nor panel",
	} {
		c := parseClass(t, "title = \"R\"\n"+perRiskAccept+"[assess]\n"+assess)
		errs := c.ValidateAssess(skill, agent)
		found := false
		for _, err := range errs {
			found = found || (strings.Contains(err.Error(), want) && strings.Contains(err.Error(), c.File) && strings.Contains(err.Error(), "[assess]"))
		}
		if !found {
			t.Errorf("%q: %v, want %q", assess, errs, want)
		}
	}
}

func TestRequestClassValidateReview(t *testing.T) {
	skills := map[string]Skill{
		"review-request": {Name: "review-request", Meta: map[string]string{}},
		"lint":           {Name: "lint", Meta: map[string]string{"type": "check"}},
	}
	skill := func(n string) (Skill, bool) { s, ok := skills[n]; return s, ok }
	agent := func(n string) bool { return n == "judge" || n == "j2" }
	ok := parseClass(t, "title = \"R\"\naccept = [\"person\"]\n[review]\nskill = \"review-request\"\nagent = \"judge\"\ntimeout = \"5m\"\n")
	if errs := append(ok.Validate(), ok.ValidateReview(skill, agent)...); len(errs) != 0 {
		t.Fatalf("a valid [review] on a list-form accept: %v", errs)
	}
	if !ok.DeclaresReview() || ok.Review.Gate().Agent != "judge" {
		t.Errorf("review %+v", ok.Review)
	}
	if c := parseClass(t, "title = \"R\"\n"); c.DeclaresReview() || len(c.ValidateReview(skill, agent)) != 0 {
		t.Errorf("no [review] declared or problems: %v", c.ValidateReview(skill, agent))
	}
	for review, want := range map[string]string{
		"skill = \"missing\"\nagent = \"judge\"\n":                                       "skill \"missing\" is not in skills/",
		"skill = \"lint\"\n":                                                             "skill \"lint\" is a check; a review is judged by an agent",
		"skill = \"review-request\"\nagent = \"judge\"\npanel = [\"j2\"]\n":              "names both agent and panel",
		"skill = \"review-request\"\nagent = \"stranger\"\n":                             "agent \"stranger\" is not in the agents catalog",
		"skill = \"review-request\"\npanel = [\"judge\"]\ncombine = \"some\"\n":          "combine \"some\" is not",
		"skill = \"review-request\"\n":                                                   "names neither agent nor panel",
		"checks = [\"missing\"]\nskill = \"review-request\"\nagent = \"judge\"\n":        "checks \"missing\" is not in skills/",
		"checks = [\"\"]\n":                                                              "checks entry 0 names no skill",
		"checks = [\"review-request\"]\nskill = \"review-request\"\nagent = \"judge\"\n": "checks \"review-request\" is not a check skill",
		"checks = [\"lint\"]\nagent = \"judge\"\n":                                       "names agent or panel but no skill",
		"checks = []\n": "skill \"\" is not in skills/",
	} {
		c := parseClass(t, "title = \"R\"\n[review]\n"+review)
		errs := c.ValidateReview(skill, agent)
		found := false
		for _, err := range errs {
			found = found || (strings.Contains(err.Error(), want) && strings.Contains(err.Error(), c.File) && strings.Contains(err.Error(), "[review]"))
		}
		if !found {
			t.Errorf("%q: %v, want %q", review, errs, want)
		}
	}
	checksOnly := parseClass(t, "title = \"R\"\n[review]\nchecks = [\"lint\"]\n")
	if errs := append(checksOnly.Validate(), checksOnly.ValidateReview(skill, agent)...); len(errs) != 0 {
		t.Errorf("a checks-only [review]: %v", errs)
	}
	if checksOnly.JudgesReview() || !checksOnly.DeclaresReview() || strings.Join(checksOnly.ReviewChecks(), ",") != "lint" {
		t.Errorf("checks-only: judges %v, declares %v, checks %v", checksOnly.JudgesReview(), checksOnly.DeclaresReview(), checksOnly.ReviewChecks())
	}
	both := parseClass(t, "title = \"R\"\n[review]\nchecks = [\"lint\"]\nskill = \"review-request\"\nagent = \"judge\"\n")
	if errs := both.ValidateReview(skill, agent); len(errs) != 0 || !both.JudgesReview() {
		t.Errorf("checks and a judge: %v, judges %v", errs, both.JudgesReview())
	}
	var none *RequestClass
	if none.JudgesReview() || none.ReviewChecks() != nil {
		t.Errorf("a nil class judges or has checks")
	}
}

func TestRequestClassAssessRefusesChecks(t *testing.T) {
	c := parseClass(t, "title = \"R\"\n"+perRiskAccept+"[assess]\nskill = \"assess-risk\"\nagent = \"judge\"\nchecks = [\"x\"]\n")
	found := false
	for _, err := range c.Validate() {
		found = found || (strings.Contains(err.Error(), "[assess] does not take checks") && strings.Contains(err.Error(), c.File))
	}
	if !found {
		t.Errorf("[assess] checks: %v", c.Validate())
	}
}

func TestRequestClassBlocks(t *testing.T) {
	if c := parseClass(t, "title = \"Hold\"\nblocks = true\n"); !c.DeclaresBlocking() || len(c.Validate()) != 0 {
		t.Errorf("blocks = true: %+v %v", c, c.Validate())
	}
	if c := parseClass(t, "title = \"Plain\"\n"); c.DeclaresBlocking() {
		t.Errorf("no blocks key declares blocking")
	}
	var none *RequestClass
	if none.DeclaresBlocking() {
		t.Errorf("a nil class declares blocking")
	}
	dir := t.TempDir()
	writeClass(t, dir, "odd", "title = \"Odd\"\nblocks = \"yes\"\n")
	if _, err := LoadRequestClasses(dir); err == nil || !strings.Contains(err.Error(), filepath.Join(dir, "odd.toml")) {
		t.Errorf("a non-bool blocks: %v, want an error naming the file", err)
	}
}
