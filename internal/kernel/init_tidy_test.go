package kernel

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestInitShipsTidyCheck(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".satelle")
	if err := Init(root); err != nil {
		t.Fatalf("Init: %v", err)
	}
	for _, rel := range []string{"skills/satelle-tidy-check/SKILL.md", "skills/satelle-tidy-check/scripts/tidy.py"} {
		got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("init did not write %s: %v", rel, err)
		}
		want, err := Shipped(rel)
		if err != nil || string(got) != string(want) {
			t.Errorf("%s is not the shipped file (%v)", rel, err)
		}
	}
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	wf := cfg.Workflows["default"]
	if wf == nil {
		t.Fatal("no default workflow")
	}
	gated := false
	for _, tr := range wf.Transitions {
		if tr.To != "done" || !slices.Contains(tr.From, "backlog") {
			continue
		}
		for _, g := range tr.Groups {
			if slices.Contains(g.Gates, "tidy") {
				gated = true
			}
		}
	}
	if !gated {
		t.Errorf("the starter backlog → done move runs no tidy gate: %+v", wf.Transitions)
	}
	if g, ok := wf.Gates["tidy"]; !ok || g.Skill != "satelle-tidy-check" {
		t.Errorf("gate tidy = %+v (%v), want skill satelle-tidy-check", g, ok)
	}
	if s, ok := cfg.Skills["satelle-tidy-check"]; !ok || !s.IsCheck() {
		t.Errorf("skill satelle-tidy-check = %+v (%v), want a check skill", s, ok)
	}
	if errs := Validate(root); len(errs) != 0 {
		t.Errorf("Validate: %v", errs)
	}
}
