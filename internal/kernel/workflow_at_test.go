package kernel

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

func TestCommittedWorkflow(t *testing.T) {
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	put := func(rel, body string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(".satelle/repos/x/workflows/delivery.toml", "name = \"delivery\"\n[states.intake]\nstart = true\n[states.cancelled]\nterminal = true\n[[transition]]\nfrom = [\"intake\"]\nto = \"cancelled\"\n")
	put(".satelle/workflows/planned.toml", "name = \"planned\"\n[states.one]\nstart = true\n[states.two]\nterminal = true\n[[transition]]\nfrom = [\"one\"]\nto = \"two\"\n")
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "first")
	first := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD"))
	if err := os.RemoveAll(filepath.Join(dir, ".satelle", "repos", "x")); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "second")
	second := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD"))
	statusBefore := gittest.Git(t, dir, "status", "--porcelain")
	index := filepath.Join(dir, ".git", "index")
	infoBefore, err := os.Stat(index)
	if err != nil {
		t.Fatal(err)
	}

	w, err := CommittedWorkflow(dir, first, "x/delivery")
	if err != nil {
		t.Fatal(err)
	}
	if w.Name != "x/delivery" || w.Part != "x" || !w.IsTerminal("cancelled") || w.IsTerminal("intake") {
		t.Errorf("x/delivery at the first commit: name %q part %q", w.Name, w.Part)
	}
	if w, err := CommittedWorkflow(dir, first, "planned"); err != nil || w.Name != "planned" || w.Part != "" || !w.IsTerminal("two") {
		t.Errorf("planned at the first commit: %v %v", w, err)
	}
	var missing *WorkflowNotAtCommit
	if _, err := CommittedWorkflow(dir, second, "x/delivery"); !errors.As(err, &missing) {
		t.Errorf("x/delivery after its part was removed: %v", err)
	}
	if _, err := CommittedWorkflow(dir, "HEAD", "planned"); err == nil {
		t.Error("a commit that is not an object id was read")
	}

	infoAfter, err := os.Stat(index)
	if err != nil {
		t.Fatal(err)
	}
	if !infoAfter.ModTime().Equal(infoBefore.ModTime()) {
		t.Error("the index was written")
	}
	if after := gittest.Git(t, dir, "status", "--porcelain"); after != statusBefore {
		t.Errorf("status changed: %q -> %q", statusBefore, after)
	}
}

func TestLastCommittedWorkflow(t *testing.T) {
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q")
	put := func(rel, body string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(msg string) string {
		gittest.Git(t, dir, "add", "-A")
		gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", msg)
		return strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD"))
	}
	const v1 = "name = \"delivery\"\n[states.intake]\nstart = true\n[states.cancelled]\nterminal = true\n[[transition]]\nfrom = [\"intake\"]\nto = \"cancelled\"\n"
	const v2 = "name = \"delivery\"\n[states.intake]\nstart = true\n[states.cancelled]\nterminal = true\n[states.shipped]\nterminal = true\n[[transition]]\nfrom = [\"intake\"]\nto = \"cancelled\"\n[[transition]]\nfrom = [\"intake\"]\nto = \"shipped\"\n"
	put(".satelle/repos/r/workflows/delivery.toml", v1)
	commit("v1")
	put(".satelle/repos/r/workflows/delivery.toml", v2)
	second := commit("v2")
	put("other.txt", "x\n")
	commit("elsewhere")
	if err := os.RemoveAll(filepath.Join(dir, ".satelle", "repos", "r")); err != nil {
		t.Fatal(err)
	}
	commit("part moved")
	statusBefore := gittest.Git(t, dir, "status", "--porcelain")

	w, at, err := LastCommittedWorkflow(dir, "r/delivery")
	if err != nil {
		t.Fatal(err)
	}
	if at != second || w.Name != "r/delivery" || w.Part != "r" || !w.IsTerminal("shipped") || w.IsTerminal("intake") {
		t.Errorf("last committed r/delivery: at %s (want %s), name %q part %q", at, second, w.Name, w.Part)
	}
	var none *WorkflowNotInHistory
	if _, _, err := LastCommittedWorkflow(dir, "q/delivery"); !errors.As(err, &none) || !strings.Contains(err.Error(), "history from HEAD") {
		t.Errorf("a workflow never committed: %v", err)
	}
	if after := gittest.Git(t, dir, "status", "--porcelain"); after != statusBefore {
		t.Errorf("status changed: %q -> %q", statusBefore, after)
	}
}
