package kernel

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

func TestLastCommittedWorkflowReadsTheParentOfTheRemovingCommit(t *testing.T) {
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	part := filepath.Join(dir, ".satelle", "repos", "x", "workflows", "delivery.toml")
	write := func(body string) {
		if err := os.MkdirAll(filepath.Dir(part), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(part, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		gittest.Git(t, dir, "add", "-A")
		gittest.Git(t, dir, "commit", "-q", "-m", "write")
	}
	if _, _, err := LastCommittedWorkflow(dir, "x/delivery"); err == nil || !strings.Contains(err.Error(), "not defined at any commit") {
		t.Errorf("no commit defines it, yet: %v", err)
	}
	write("name = \"delivery\"\n[states.intake]\nstart = true\n[states.cancelled]\nterminal = true\n[[transition]]\nfrom = [\"intake\"]\nto = \"cancelled\"\n")
	write("name = \"delivery\"\n[states.intake]\nstart = true\n[states.done]\nterminal = true\n[[transition]]\nfrom = [\"intake\"]\nto = \"done\"\n")
	last := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD"))
	if err := os.RemoveAll(filepath.Join(dir, ".satelle", "repos", "x")); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "remove the part")
	gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "later")

	w, at, err := LastCommittedWorkflow(dir, "x/delivery")
	if err != nil {
		t.Fatal(err)
	}
	if at != last {
		t.Errorf("read the definition at %s, want the parent of the removing commit %s", at, last)
	}
	if !w.IsTerminal("done") || w.IsTerminal("cancelled") || w.Part != "x" {
		t.Errorf("read an older or wrong definition: %+v", w.States)
	}
	var missing *WorkflowNotAtCommit
	if _, _, err := LastCommittedWorkflow(dir, "x/other"); err == nil || errors.As(err, &missing) {
		t.Errorf("a workflow no commit defines: %v", err)
	}
}
