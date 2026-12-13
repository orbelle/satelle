//go:build integration && unix

package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTidyCheckRemovesOnlyFinishedLandedWorktrees(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not on PATH: the shipped tidy check cannot run")
	}
	s := newSandbox(t)
	s.env["SATELLE_SESSION"] = "s-tidy"
	s.git("checkout", "-q", "-B", "main")
	s.must("init")
	s.must("validate")
	s.git("add", "-A")
	s.git("commit", "-q", "-m", "base")
	s.git("push", "-q", "-u", "origin", "main")
	s.git("fetch", "-q", "origin")

	id := func(title string) string { return s.create("story", "--title", title).ID }
	f, o, st, d, u, x, mv := id("finished"), id("open"), id("seated"), id("dirty"), id("unmerged"), id("move tree"), id("moved")
	for _, it := range []string{f, d, u, x} {
		s.must("story", "set", it, "--status", "done")
	}

	root := realDir(t, t.TempDir())
	worktree := func(branch string) string {
		dir := filepath.Join(root, branch)
		s.git("worktree", "add", "-q", "-b", branch, dir, "origin/main")
		return dir
	}
	fWt, oWt, sWt, dWt, uWt, xWt := worktree(f), worktree(o), worktree(st), worktree(d), worktree(u), worktree(x)
	freeWt := worktree("feature-x")
	writeFile(t, filepath.Join(dWt, "scratch.txt"), "local\n", 0o644)
	s.at(uWt, func() {
		writeFile(t, filepath.Join(uWt, "work.txt"), "work\n", 0o644)
		s.git("add", "-A")
		s.git("commit", "-q", "-m", "unmerged work")
		s.git("push", "-q", "origin", u)
	})

	s.must("story", "seat", st, "--session", "s-tidy-seat", "--location", "local:"+sWt)
	var seated struct {
		Seats []struct {
			Location string `json:"location"`
		} `json:"seats"`
	}
	s.mustJSON(&seated, "story", "get", st)
	bound := false
	for _, seat := range seated.Seats {
		bound = bound || seat.Location == "local:"+sWt
	}
	if !bound {
		t.Fatalf("setup: %s has no seat at local:%s: %+v", st, sWt, seated.Seats)
	}

	type state struct{ head, status string }
	snap := func(dir string) state {
		var out state
		s.at(dir, func() {
			out = state{s.git("rev-parse", "HEAD"), s.git("status", "--porcelain")}
		})
		return out
	}
	freeBefore, xBefore := snap(freeWt), snap(xWt)

	s.must("-C", xWt, "story", "set", mv, "--status", "done")
	if got := s.get(mv).Status; got != "done" {
		t.Fatalf("%s is %s after the move, want done", mv, got)
	}
	var notes string
	for _, g := range s.gateRuns(mv) {
		if g.Gate == "tidy" {
			if g.Result != "accept" {
				t.Errorf("tidy gate result %q, want accept", g.Result)
			}
			notes = g.Notes
		}
	}
	for _, want := range []string{
		"removed " + fWt + " (no commits off origin/main); deleted branch " + f,
		"kept " + oWt + ": " + o + " is backlog, not done or cancelled",
		"kept " + sWt + ": " + st + " is seated there",
		"kept " + dWt + ": its items are finished, but it has local changes",
		"kept " + uWt + ": its items are finished, but it has commits not on origin/main",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("tidy notes lack %q:\n%s", want, notes)
		}
	}
	for _, untouched := range []string{freeWt, xWt} {
		if strings.Contains(notes, " "+untouched+":") || strings.Contains(notes, "removed "+untouched) {
			t.Errorf("tidy notes name %s:\n%s", untouched, notes)
		}
	}

	if _, err := os.Stat(fWt); !os.IsNotExist(err) {
		t.Errorf("%s still exists: %v", fWt, err)
	}
	if b := s.git("branch", "--list", f); strings.TrimSpace(b) != "" {
		t.Errorf("branch %s still exists: %q", f, b)
	}
	for _, kept := range []string{oWt, sWt, dWt, uWt, xWt, freeWt} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("%s was removed: %v", kept, err)
		}
	}
	for _, b := range []string{o, st, d, u, x, "feature-x"} {
		if strings.TrimSpace(s.git("branch", "--list", b)) == "" {
			t.Errorf("branch %s was deleted", b)
		}
	}
	if got := snap(freeWt); got != freeBefore {
		t.Errorf("the worktree naming no item changed: %+v, was %+v", got, freeBefore)
	}
	if got := snap(xWt); got != xBefore {
		t.Errorf("the worktree the move ran from changed: %+v, was %+v", got, xBefore)
	}
}

func TestTidyCheckWithNoItemTidiesNothing(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not on PATH: the shipped tidy check cannot run")
	}
	src, err := filepath.Abs("../internal/kernel/template/skills/satelle-tidy-check/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	_, block, ok := strings.Cut(string(b), "```sh\n")
	block, _, closed := strings.Cut(block, "```")
	if !ok || !closed {
		t.Fatal("the shipped SKILL.md has no sh block")
	}
	cmd := exec.Command("sh", "-c", block)
	cmd.Dir = t.TempDir()
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "SATELLE_SKILL_DIR=" + filepath.Dir(src)}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the tidy block exited non-zero: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "no item or no git work tree: nothing tidied") {
		t.Errorf("tidy block output:\n%s", out)
	}
}

func TestTidyCheckKeepsEveryWorktreeWithoutOriginMain(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not on PATH: the shipped tidy check cannot run")
	}
	s := newSandbox(t)
	s.env["SATELLE_SESSION"] = "s-tidy-nomain"
	s.git("checkout", "-q", "-B", "main")
	s.must("init")
	s.write(".satelle/workflows/default.toml", tidyAfterUnorigin)
	s.write(".satelle/skills/unorigin.md", unoriginCheck)
	s.must("validate")
	s.publish()

	f := s.create("story", "--title", "finished").ID
	mv := s.create("story", "--title", "moved").ID
	s.must("story", "set", f, "--status", "done")

	fWt := filepath.Join(realDir(t, t.TempDir()), f)
	s.git("worktree", "add", "-q", "-b", f, fWt, "main")
	s.at(fWt, func() {
		writeFile(t, filepath.Join(fWt, "work.txt"), "work\n", 0o644)
		s.git("add", "-A")
		s.git("commit", "-q", "-m", "work on no remote")
	})

	writeFile(t, filepath.Join(strings.TrimSpace(s.git("rev-parse", "--absolute-git-dir")), "unorigin"), "", 0o644)
	s.must("story", "set", mv, "--status", "done")
	if out := s.git("remote"); strings.TrimSpace(out) != "" {
		t.Fatalf("the move left remotes %q, want origin removed before tidy ran", out)
	}
	var notes string
	for _, g := range s.gateRuns(mv) {
		if g.Gate == "tidy" {
			if g.Result != "accept" {
				t.Errorf("tidy gate result %q, want accept", g.Result)
			}
			notes = g.Notes
		}
	}
	want := "kept " + fWt + ": its items are finished, but origin/main names no commit here"
	if !strings.Contains(notes, want) {
		t.Errorf("tidy notes lack %q:\n%s", want, notes)
	}
	if _, err := os.Stat(fWt); err != nil {
		t.Errorf("%s was removed with no origin/main to judge it against: %v", fWt, err)
	}
	if strings.TrimSpace(s.git("branch", "--list", f)) == "" {
		t.Errorf("branch %s, whose commit is on no remote, was deleted", f)
	}
}

const tidyAfterUnorigin = `name = "default"

[states.backlog]
start = true

[states.done]
terminal = true

[gates.unorigin]
skill = "unorigin"

[gates.tidy]
skill = "satelle-tidy-check"

[[transition]]
from = ["backlog"]
to = "done"
groups = [{ mode = "sequential", gates = ["unorigin", "tidy"] }]
`

const unoriginCheck = "---\ntype: check\n---\n```sh\nmarker=\"$(git rev-parse --absolute-git-dir)/unorigin\"\nif [ -e \"$marker\" ]; then\n  git remote remove origin && rm -f \"$marker\" && echo \"origin removed after the move proved it\"\nelse\n  echo \"origin kept\"\nfi\n```\n"
