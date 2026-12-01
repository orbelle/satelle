package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/kernel"
)

func routineLine(bin string) string {
	return "Running " + bin + " is a routine step of this repository's satelle workflows."
}

const claudeHandwritten = "Votes, merges and break-glass stay with people.\n\n  No session authors its own approval.  \n"

func claudeAssessFixture(t *testing.T) assessFixture {
	t.Helper()
	f := agyAssessFixture(t)
	putFile(t, claudeAutoModePath(f.dir), claudeHandwritten+routineLine("make")+"\n")
	return f
}

func claudeAutoModePath(dir string) string {
	return filepath.Join(dir, config.DefaultDataDir, kernel.AutoModeFile)
}

func TestAgentsAutoModeAssessClaudeControlRepo(t *testing.T) {
	claudeAssessFixture(t)
	stdout, stderr, err := runSplit(t, "", "agents", "auto-mode", "assess", "claude")
	if err != nil {
		t.Fatalf("assess claude: %v\n%s%s", err, stdout, stderr)
	}
	existing := []string{"Votes, merges and break-glass stay with people.", "  No session authors its own approval.  ", routineLine("make")}
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if !strings.HasSuffix(stdout, "\n") || len(lines) <= len(existing) || !slices.Equal(lines[:len(existing)], existing) {
		t.Fatalf("stdout does not begin with the existing non-empty lines unchanged:\n%q", stdout)
	}
	added := lines[len(existing):]
	if !slices.IsSorted(added) || len(slices.Compact(slices.Clone(added))) != len(added) {
		t.Errorf("added lines are not sorted and unique: %q", added)
	}
	for _, bin := range []string{"gh", "jq", "npm", "set"} {
		if !slices.Contains(added, routineLine(bin)) {
			t.Errorf("added lines lack %s: %q", bin, added)
		}
	}
	for _, bin := range []string{"make", "ghostbin", "fixturebin", "helper"} {
		if slices.Contains(added, routineLine(bin)) {
			t.Errorf("added lines hold %s: %q", bin, added)
		}
	}
	for _, l := range added {
		if !strings.HasPrefix(l, "Running ") || !strings.HasSuffix(l, " is a routine step of this repository's satelle workflows.") {
			t.Errorf("added line %q is not of the routine-step form", l)
		}
	}
	for _, want := range []string{
		routineLine("gh") + " <- .satelle/skills/zz-assess/scripts/run.sh:7\n",
		routineLine("jq") + " <- .satelle/skills/zz-assess/SKILL.md:6\n",
		routineLine("npm") + " <- .satelle/repos/web/skills/w.md:2\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, routineLine("make")) || strings.Contains(stderr, "ghost") {
		t.Errorf("stderr names a covered line or an unregistered part:\n%s", stderr)
	}
	shape := regexp.MustCompile(`^Running \S+ is a routine step of this repository's satelle workflows\. <- \.satelle/\S+:\d+$`)
	sources := map[string]bool{}
	for _, l := range strings.Split(strings.TrimSuffix(stderr, "\n"), "\n") {
		if !shape.MatchString(l) {
			t.Errorf("stderr line %q is not <line> <- <path>:<line number>", l)
		}
		line, _, _ := strings.Cut(l, " <- ")
		sources[line] = true
	}
	for _, l := range added {
		if !sources[l] {
			t.Errorf("added line %q has no source on stderr", l)
		}
	}

	stdout2, stderr2, err := runSplit(t, "", "agents", "auto-mode", "assess", "claude")
	if err != nil || stdout2 != stdout || stderr2 != stderr {
		t.Errorf("second run differs: %v", err)
	}
}

func TestAgentsAutoModeAssessClaudeNoFile(t *testing.T) {
	f := claudeAssessFixture(t)
	if err := os.Remove(claudeAutoModePath(f.dir)); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := runSplit(t, "", "agents", "auto-mode", "assess", "claude")
	if err != nil {
		t.Fatalf("assess claude: %v\n%s%s", err, stdout, stderr)
	}
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if !slices.IsSorted(lines) || !slices.Contains(lines, routineLine("make")) {
		t.Errorf("stdout is not only the sorted derived lines:\n%s", stdout)
	}
	for _, l := range lines {
		if !strings.HasPrefix(l, "Running ") {
			t.Errorf("stdout holds a line that is not derived: %q", l)
		}
	}
}

func TestAgentsAutoModeAssessClaudeWritesNothing(t *testing.T) {
	f := claudeAssessFixture(t)
	settings := userClaude(t, mixedSettings)
	printed, _, err := runSplit(t, "", "agents", "auto-mode", "claude")
	if err != nil {
		t.Fatalf("auto-mode claude: %v", err)
	}
	before := treeSnapshot(t, f.dir, filepath.Dir(settings), f.web)
	for range 2 {
		if stdout, stderr, err := runSplit(t, "", "agents", "auto-mode", "assess", "claude"); err != nil {
			t.Fatalf("assess claude: %v\n%s%s", err, stdout, stderr)
		}
	}
	after := treeSnapshot(t, f.dir, filepath.Dir(settings), f.web)
	for p, v := range after {
		if before[p] != v && !strings.Contains(p, string(filepath.Separator)+".git"+string(filepath.Separator)) {
			t.Errorf("assess wrote %s", p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			t.Errorf("assess removed %s", p)
		}
	}
	if again, _, err := runSplit(t, "", "agents", "auto-mode", "claude"); err != nil || again != printed {
		t.Errorf("auto-mode claude changed after assess: %v\n%s\nwant\n%s", err, again, printed)
	}
}
