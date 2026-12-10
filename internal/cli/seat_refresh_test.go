//go:build unix

package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/help"
)

type seatRefreshFixture struct {
	dir, origin, upstream string
}

func newSeatRefreshFixture(t *testing.T) seatRefreshFixture {
	t.Helper()
	dir := isolate(t)
	must(t, "init")
	writePlanWorkflow(t, dir)
	must(t, "validate")
	tempRootsOverride = []string{filepath.Join(canonical(t.TempDir()), "temp")}
	t.Cleanup(func() { tempRootsOverride = nil })
	base := canonical(t.TempDir())
	f := seatRefreshFixture{dir: dir, origin: filepath.Join(base, "origin.git"), upstream: filepath.Join(base, "upstream")}
	gittest.Git(t, base, "init", "-q", "--bare", f.origin)
	gittest.Git(t, dir, "remote", "add", "origin", f.origin)
	gittest.Git(t, dir, "push", "-q", "origin", "HEAD:refs/heads/main")
	gittest.Git(t, dir, "fetch", "-q", "origin", "main")
	gittest.Git(t, base, "clone", "-q", "-b", "main", f.origin, f.upstream)
	return f
}

func (f seatRefreshFixture) advance(t *testing.T, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		gittest.Git(t, f.upstream, "commit", "-q", "--allow-empty", "-m", "upstream")
	}
	gittest.Git(t, f.upstream, "push", "-q", "origin", "HEAD:refs/heads/main")
	gittest.Git(t, f.dir, "fetch", "-q", "origin", "main")
}

func (f seatRefreshFixture) worktree(t *testing.T, id string) string {
	t.Helper()
	wt := filepath.Join(canonical(t.TempDir()), "wt")
	gittest.Git(t, f.dir, "worktree", "add", "-q", "-b", id, wt, "origin/main")
	return wt
}

func TestSeatRefreshIdleWorktree(t *testing.T) {
	for _, state := range []string{"st-plan", "st-one"} {
		t.Run(state, func(t *testing.T) {
			f := newSeatRefreshFixture(t)
			id := createID(t, "story", "create", "--title", "stale", "--workflow", "planned")
			if state != "st-one" {
				must(t, "story", "set", id, "--status", state)
			}
			wt := f.worktree(t, id)
			f.advance(t, 2)

			merge := "git -C " + wt + " merge --ff-only origin/main"
			out := must(t, "story", "seat", id, "--location", "local:"+wt, "--session", "s-r")
			for _, want := range []string{"2 commits behind origin/main", merge, "satelle story seat " + id + " --base origin/main --session s-r"} {
				if !strings.Contains(out, want) {
					t.Errorf("seat output lacks %q:\n%s", want, out)
				}
			}
			if deny, why := hookGate(t, f.dir, "s-r", "Bash", "", merge); deny {
				t.Fatalf("the idle refresh was denied at %s: %s", state, why)
			}
			if deny, _ := hookGate(t, f.dir, "s-r", "Bash", "", "git -C "+wt+" pull --ff-only"); !deny {
				t.Errorf("pull in the worktree was allowed at %s", state)
			}
			gittest.Git(t, f.dir, strings.Fields(merge)[1:]...)
			up := gittest.Git(t, f.dir, "rev-parse", "origin/main")
			if head := gittest.Git(t, wt, "rev-parse", "HEAD"); head != up {
				t.Fatalf("worktree at %s, want origin/main %s", head, up)
			}
			gittest.Git(t, f.dir, "merge", "-q", "--ff-only", "origin/main")
			out = must(t, "story", "seat", id, "--location", "local:"+wt, "--base", "origin/main", "--session", "s-r")
			if !strings.Contains(out, "(base "+up[:7]) || strings.Contains(out, "behind origin/main") {
				t.Errorf("re-seat after the refresh:\n%s", out)
			}
		})
	}
}

func TestSeatRefreshWorktreeWithWork(t *testing.T) {
	f := newSeatRefreshFixture(t)
	id := createID(t, "story", "create", "--title", "worked", "--workflow", "planned")
	must(t, "story", "set", id, "--status", "st-plan")
	wt := f.worktree(t, id)
	gittest.Git(t, wt, "commit", "-q", "--allow-empty", "-m", "own work")
	f.advance(t, 2)

	merge := "git -C " + wt + " merge --ff-only origin/main"
	out := must(t, "story", "seat", id, "--location", "local:"+wt, "--session", "s-w")
	if !strings.Contains(out, "its base is 2 commits behind origin/main") || strings.Contains(out, "merge --ff-only") {
		t.Errorf("seat output for a worktree with work:\n%s", out)
	}
	before := gittest.Git(t, wt, "rev-parse", "HEAD")
	if deny, why := hookGate(t, f.dir, "s-w", "Bash", "", merge); !deny || !strings.Contains(why, "commits origin/main lacks") {
		t.Fatalf("the merge of a worktree with work at an attachments-only state: deny %v, reason %s", deny, why)
	}
	if head := gittest.Git(t, wt, "rev-parse", "HEAD"); head != before {
		t.Fatalf("worktree moved to %s", head)
	}
}

func TestSeatRefreshUnrelatedRepositoryDenied(t *testing.T) {
	f := newSeatRefreshFixture(t)
	id := createID(t, "story", "create", "--title", "fenced", "--workflow", "planned")
	must(t, "story", "set", id, "--status", "st-plan")

	base := canonical(t.TempDir())
	origin, other, up := filepath.Join(base, "o.git"), filepath.Join(base, "other"), filepath.Join(base, "up")
	gittest.Git(t, base, "init", "-q", "--bare", origin)
	newGitRepo(t, other)
	gittest.Git(t, other, "remote", "add", "origin", origin)
	gittest.Git(t, other, "push", "-q", "origin", "HEAD:refs/heads/main")
	gittest.Git(t, other, "fetch", "-q", "origin", "main")
	otherWT := filepath.Join(base, "other-wt")
	gittest.Git(t, other, "worktree", "add", "-q", "-b", id, otherWT, "origin/main")
	gittest.Git(t, base, "clone", "-q", "-b", "main", origin, up)
	gittest.Git(t, up, "commit", "-q", "--allow-empty", "-m", "upstream")
	gittest.Git(t, up, "push", "-q", "origin", "HEAD:refs/heads/main")
	gittest.Git(t, other, "fetch", "-q", "origin", "main")

	must(t, "story", "seat", id, "--location", "local:"+otherWT, "--session", "s-o")
	before := gittest.Git(t, otherWT, "rev-parse", "HEAD")
	if deny, why := hookGate(t, f.dir, "s-o", "Bash", "", "git -C "+otherWT+" merge --ff-only origin/main"); !deny || !strings.Contains(why, "this session holds no seat at "+otherWT) {
		t.Fatalf("the merge of an unrelated repository's worktree: deny %v, reason %s", deny, why)
	}
	if head := gittest.Git(t, otherWT, "rev-parse", "HEAD"); head != before {
		t.Fatalf("the other worktree moved to %s", head)
	}
}

func TestSeatRefreshHelpNamesTheException(t *testing.T) {
	for name, body := range map[string]string{
		"edit-gate": topicBody(t, "edit-gate"),
		"workflows": topicBody(t, "workflows"),
		"seat":      seatCmd("story").Long,
	} {
		text := strings.Join(strings.Fields(body), " ")
		for _, want := range []string{"merge --ff-only origin/main", "idle", "any state", "every other tree write"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s help lacks %q", name, want)
			}
		}
	}
}

func topicBody(t *testing.T, name string) string {
	t.Helper()
	top, ok := help.Get(name)
	if !ok {
		t.Fatalf("no help topic %s", name)
	}
	return top.Body
}
