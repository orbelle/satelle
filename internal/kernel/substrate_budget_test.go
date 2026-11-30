package kernel

import (
	"strings"
	"testing"
)

func i64(n int64) *int64 { return &n }

func onlyFinding(t *testing.T, fs []BudgetFinding) BudgetFinding {
	t.Helper()
	if len(fs) != 1 {
		t.Fatalf("findings %+v, want one", fs)
	}
	return fs[0]
}

func TestSubstrateBudgetOver(t *testing.T) {
	cases := []struct {
		kind, subject, key string
		set                func(*SubstrateSettings)
	}{
		{SubstrateSkill, ".satelle/skills/a.md", "skill_bytes", func(s *SubstrateSettings) { s.SkillBytes = i64(100) }},
		{SubstratePrinciple, ".satelle/principles/p.md", "principle_bytes", func(s *SubstrateSettings) { s.PrincipleBytes = i64(100) }},
		{SubstrateGate, "gate gated g1", "gate_bytes", func(s *SubstrateSettings) { s.GateBytes = i64(100) }},
		{SubstrateSessionStart, "session-start claude", "session_start_bytes", func(s *SubstrateSettings) { s.SessionStartBytes = i64(100) }},
	}
	for _, c := range cases {
		var s SubstrateSettings
		c.set(&s)
		if fs := s.Check([]SubstrateMeasure{{c.kind, c.subject, 100}}); len(fs) != 0 {
			t.Errorf("%s at its limit: %+v, want nothing", c.kind, fs)
		}
		f := onlyFinding(t, s.Check([]SubstrateMeasure{{c.kind, c.subject, 101}}))
		if f.Verdict != BudgetOver || !f.Refused() {
			t.Errorf("%s one byte over: %+v", c.kind, f)
		}
		want := c.subject + ": " + c.kind + " is 101 bytes, over its limit of 100 bytes ([substrate] " + c.key + ")"
		if f.String() != want {
			t.Errorf("%q, want %q", f.String(), want)
		}
	}
}

func TestSubstrateBudgetExceptions(t *testing.T) {
	s := SubstrateSettings{SkillBytes: i64(100), Exceptions: []SubstrateException{{".satelle/skills/a.md", 150}}}
	at := []SubstrateMeasure{{SubstrateSkill, ".satelle/skills/a.md", 150}}
	if f := onlyFinding(t, s.Check(at)); f.Verdict != BudgetExcepted || f.Refused() || !strings.Contains(f.String(), "held by its exception of 150 bytes") {
		t.Errorf("at its exception: %+v %q", f, f.String())
	}
	below := []SubstrateMeasure{{SubstrateSkill, ".satelle/skills/a.md", 149}}
	if f := onlyFinding(t, s.Check(below)); f.Verdict != BudgetExcepted || f.Refused() {
		t.Errorf("below its exception: %+v", f)
	}
	above := []SubstrateMeasure{{SubstrateSkill, ".satelle/skills/a.md", 151}}
	f := onlyFinding(t, s.Check(above))
	if f.Verdict != BudgetAboveException || !f.Refused() {
		t.Errorf("above its exception: %+v", f)
	}
	if want := ".satelle/skills/a.md: skill is 151 bytes, above its exception of 150 bytes ([[substrate.exception]]); its limit is 100 bytes ([substrate] skill_bytes)"; f.String() != want {
		t.Errorf("%q, want %q", f.String(), want)
	}
	within := []SubstrateMeasure{{SubstrateSkill, ".satelle/skills/a.md", 100}}
	f = onlyFinding(t, s.Check(within))
	if f.Verdict != BudgetRemovable || f.Refused() {
		t.Errorf("within its limit: %+v", f)
	}
	if want := ".satelle/skills/a.md: exception of 150 bytes is removable: skill is 100 bytes, within its limit of 100 bytes"; f.String() != want {
		t.Errorf("%q, want %q", f.String(), want)
	}
	f = onlyFinding(t, s.Check(nil))
	if f.Verdict != BudgetRemovable || !strings.HasSuffix(f.String(), "it names no file or load the substrate report measures") {
		t.Errorf("unmeasured: %+v %q", f, f.String())
	}
	unset := SubstrateSettings{PrincipleBytes: i64(10), Exceptions: []SubstrateException{{".satelle/skills/a.md", 150}}}
	f = onlyFinding(t, unset.Check(at))
	if f.Verdict != BudgetRemovable || !strings.HasSuffix(f.String(), "[substrate] skill_bytes is not set") {
		t.Errorf("kind without a budget: %+v %q", f, f.String())
	}
}

func TestSubstrateBudgetDisabled(t *testing.T) {
	ms := []SubstrateMeasure{{SubstrateSkill, "a", 1 << 30}, {SubstrateSessionStart, "session-start claude", 1 << 30}}
	if fs := (SubstrateSettings{}).Check(ms); len(fs) != 0 {
		t.Errorf("no budgets: %+v", fs)
	}
	onlyExc := SubstrateSettings{Exceptions: []SubstrateException{{"a", 1}}}
	if onlyExc.Enabled() || len(onlyExc.Check(ms)) != 0 {
		t.Errorf("exceptions alone enforce something")
	}
}

func TestSubstrateSettingsLoad(t *testing.T) {
	st, err := loadRepoSettings(t, "[substrate]\nskill_bytes = 10\nsession_start_bytes = 20\n[[substrate.exception]]\nsubject = \".satelle/skills/a.md\"\nbytes = 30\n")
	if err != nil {
		t.Fatal(err)
	}
	s := st.Substrate
	if s.SkillBytes == nil || *s.SkillBytes != 10 || s.SessionStartBytes == nil || *s.SessionStartBytes != 20 || s.PrincipleBytes != nil || s.GateBytes != nil {
		t.Errorf("limits %+v", s)
	}
	if len(s.Exceptions) != 1 || s.Exceptions[0] != (SubstrateException{".satelle/skills/a.md", 30}) {
		t.Errorf("exceptions %+v", s.Exceptions)
	}
	st, err = loadRepoSettings(t, "")
	if err != nil || st.Substrate.Enabled() {
		t.Errorf("absent [substrate]: %+v %v, want no budget compiled in", st.Substrate, err)
	}
}

func TestSubstrateSettingsProblems(t *testing.T) {
	cases := map[string]string{
		"[substrate]\nskill_bytes = 0\n":                        "[substrate] skill_bytes = 0 is not a positive byte count",
		"[substrate]\ngate_bytes = -5\n":                        "[substrate] gate_bytes = -5 is not a positive byte count",
		"[[substrate.exception]]\nbytes = 3\n":                  "[[substrate.exception]] 1: names no subject",
		"[[substrate.exception]]\nsubject = \"a\"\nbytes = 0\n": "[[substrate.exception]] 1 (a): bytes = 0 is not a positive byte count",
		"[[substrate.exception]]\nsubject = \"a\"\nbytes = 1\n[[substrate.exception]]\nsubject = \"a\"\nbytes = 2\n": "[[substrate.exception]] a is listed twice",
		"[substrate]\nskill_byte = 1\n": "unknown key substrate.skill_byte",
	}
	for body, want := range cases {
		_, err := loadRepoSettings(t, body)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", body, err, want)
		}
	}
}
