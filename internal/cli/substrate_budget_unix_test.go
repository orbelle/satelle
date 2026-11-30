//go:build unix

package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/kernel"
)

func setBudgets(t *testing.T, dir, table string) {
	t.Helper()
	p := filepath.Join(dir, ".satelle", kernel.SettingsFile)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	base, _, _ := strings.Cut(string(b), "\n[substrate]\n")
	base, _, _ = strings.Cut(base, "\n[[substrate.exception]]\n")
	writeFile(t, p, strings.TrimRight(base, "\n")+"\n\n"+table)
}

func bigSkill(t *testing.T, dir string) int64 {
	t.Helper()
	p := filepath.Join(dir, ".satelle", "skills", "big.md")
	writeFile(t, p, "---\nname: big\ndescription: a skill larger than any init ships\n---\n"+strings.Repeat("x", 50<<10)+"\n")
	return fileSize(t, p)
}

func validateOutput(t *testing.T) (string, error) {
	t.Helper()
	out, err := run(t, "", "validate")
	if err != nil {
		out += err.Error()
	}
	return out, err
}

type budgetDoc struct {
	Valid  bool                   `json:"valid"`
	Budget []kernel.BudgetFinding `json:"substrate_budget"`
	Raw    map[string]any         `json:"-"`
}

func validateJSON(t *testing.T) budgetDoc {
	t.Helper()
	out, _ := run(t, "", "validate", "--json")
	var doc budgetDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("validate --json: %v\n%s", err, out)
	}
	if err := json.Unmarshal([]byte(out), &doc.Raw); err != nil {
		t.Fatal(err)
	}
	return doc
}

func gateBytes(t *testing.T, workflow, gate string) int64 {
	t.Helper()
	for _, w := range substrateJSON(t).Workflows {
		for _, g := range w.Gates {
			if w.Name == workflow && g.Gate == gate {
				return g.Bytes
			}
		}
	}
	t.Fatalf("no gate %s %s in the report", workflow, gate)
	return 0
}

func TestValidateRefusesOverBudget(t *testing.T) {
	dir := injectFix(t, true)
	claudeInUse(t, dir)
	sat := filepath.Join(dir, ".satelle")
	skill := fileSize(t, filepath.Join(sat, "skills", "has-ok.md"))
	principle := fileSize(t, filepath.Join(sat, "principles", "shared-a.md"))
	gate := gateBytes(t, "gated", "g1")
	cases := []struct{ table, want string }{
		{fmt.Sprintf("[substrate]\nskill_bytes = %d\n", skill-1), fmt.Sprintf(".satelle/skills/has-ok.md: skill is %d bytes, over its limit of %d bytes ([substrate] skill_bytes)", skill, skill-1)},
		{fmt.Sprintf("[substrate]\nprinciple_bytes = %d\n", principle-1), fmt.Sprintf(".satelle/principles/shared-a.md: principle is %d bytes, over its limit of %d bytes ([substrate] principle_bytes)", principle, principle-1)},
		{fmt.Sprintf("[substrate]\ngate_bytes = %d\n", gate-1), fmt.Sprintf("gate gated g1: gate is %d bytes, over its limit of %d bytes ([substrate] gate_bytes)", gate, gate-1)},
		{"[substrate]\nsession_start_bytes = 1\n", "session-start claude: session-start is "},
	}
	for _, c := range cases {
		setBudgets(t, dir, c.table)
		out, err := validateOutput(t)
		if err == nil || !strings.Contains(out, c.want) || !strings.Contains(out, "is over its budgets") {
			t.Errorf("%q: validate %v, want a refusal naming %q:\n%s", c.table, err, c.want, out)
		}
		doc := validateJSON(t)
		if doc.Valid || len(doc.Budget) == 0 || doc.Budget[0].Verdict != kernel.BudgetOver {
			t.Errorf("%q: --json %+v", c.table, doc)
		}
		if _, err := run(t, "", "status"); err != nil {
			t.Errorf("%q: the kernel did not open: %v", c.table, err)
		}
	}
}

func TestValidateBudgetExceptions(t *testing.T) {
	dir := injectFix(t, true)
	skill := bigSkill(t, dir)
	exc := func(limit, bytes int64) string {
		return fmt.Sprintf("[substrate]\nskill_bytes = %d\n\n[[substrate.exception]]\nsubject = \".satelle/skills/big.md\"\nbytes = %d\n", limit, bytes)
	}
	setBudgets(t, dir, exc(skill-1, skill))
	if out, err := validateOutput(t); err != nil || !strings.Contains(out, "configuration valid") {
		t.Errorf("at its exception: %v\n%s", err, out)
	}
	setBudgets(t, dir, exc(skill-1, skill-1))
	if out, err := validateOutput(t); err == nil || !strings.Contains(out, fmt.Sprintf(".satelle/skills/big.md: skill is %d bytes, above its exception of %d bytes", skill, skill-1)) {
		t.Errorf("above its exception: %v\n%s", err, out)
	}
	setBudgets(t, dir, exc(skill+10, skill))
	out, err := validateOutput(t)
	if err != nil || !strings.Contains(out, "substrate exceptions that can be removed in ") || !strings.Contains(out, fmt.Sprintf(".satelle/skills/big.md: exception of %d bytes is removable: skill is %d bytes, within its limit of %d bytes", skill, skill, skill+10)) {
		t.Errorf("within its limit: %v\n%s", err, out)
	}
	doc := validateJSON(t)
	if !doc.Valid || len(doc.Budget) != 1 || doc.Budget[0].Verdict != kernel.BudgetRemovable {
		t.Errorf("removable --json: %+v", doc)
	}
}

func TestValidateWithoutBudgetsUnchanged(t *testing.T) {
	dir := injectFix(t, true)
	claudeInUse(t, dir)
	bigSkill(t, dir)
	if out, err := validateOutput(t); err != nil || strings.Contains(out, "budget") {
		t.Errorf("no [substrate]: %v\n%s", err, out)
	}
	doc := validateJSON(t)
	if _, ok := doc.Raw["substrate_budget"]; ok || !doc.Valid {
		t.Errorf("no [substrate]: --json %+v", doc.Raw)
	}
	setBudgets(t, dir, "[[substrate.exception]]\nsubject = \".satelle/skills/big.md\"\nbytes = 1\n")
	if out, err := validateOutput(t); err != nil || strings.Contains(out, "removable") {
		t.Errorf("exceptions without a budget: %v\n%s", err, out)
	}
}

func budgetIssues(rep doctorReport) (issues, notes []string) {
	for _, is := range rep.Issues {
		if is.Check == checkSubstrateBudgetName {
			issues = append(issues, is.Problem)
		}
	}
	for _, n := range rep.Notes {
		if strings.HasPrefix(n, checkSubstrateBudgetName+": ") {
			notes = append(notes, n)
		}
	}
	return issues, notes
}

func TestDoctorReportsOverBudget(t *testing.T) {
	dir := injectFix(t, true)
	claudeInUse(t, dir)
	skill := bigSkill(t, dir)
	rep, _, _ := doctorJSON(t)
	if is, ns := budgetIssues(rep); len(is)+len(ns) != 0 {
		t.Errorf("no [substrate]: %q %q", is, ns)
	}
	setBudgets(t, dir, fmt.Sprintf("[substrate]\nskill_bytes = %d\nsession_start_bytes = 1\n", skill-1))
	rep, _, _ = doctorJSON(t)
	issues, _ := budgetIssues(rep)
	joined := strings.Join(issues, "\n")
	for _, want := range []string{fmt.Sprintf(".satelle/skills/big.md: skill is %d bytes, over its limit", skill), "session-start claude: session-start is "} {
		if !strings.Contains(joined, want) {
			t.Errorf("doctor issues lack %q:\n%s", want, joined)
		}
	}
	setBudgets(t, dir, fmt.Sprintf("[substrate]\nskill_bytes = %d\n\n[[substrate.exception]]\nsubject = \".satelle/skills/big.md\"\nbytes = %d\n", skill-1, skill))
	rep, _, _ = doctorJSON(t)
	issues, notes := budgetIssues(rep)
	if len(issues) != 0 || len(notes) != 1 || !strings.Contains(notes[0], "held by its exception of") {
		t.Errorf("held: issues %q notes %q", issues, notes)
	}
}

func TestDoctorSessionStartSkipsBudget(t *testing.T) {
	for _, c := range doctorChecks(&doctorInput{inRepo: true, sessionStart: true}) {
		if c.name == checkSubstrateBudgetName {
			t.Fatalf("session-start doctor runs %s", c.name)
		}
	}
	found := false
	for _, c := range doctorChecks(&doctorInput{inRepo: true}) {
		found = found || c.name == checkSubstrateBudgetName
	}
	if !found {
		t.Errorf("doctor does not run %s", checkSubstrateBudgetName)
	}
}
