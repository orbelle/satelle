//go:build unix

package cli

import (
	"path/filepath"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

func withOriginMain(t *testing.T, dir string) {
	t.Helper()
	gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "base")
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
}

func TestHookGateWorktreeAddFreshItem(t *testing.T) {
	f := seatedTargetFix(t)
	withOriginMain(t, f.ctl)
	withOriginMain(t, f.a)
	tmp := canonical(t.TempDir())
	id := createID(t, "story", "create", "--title", "t", "--workflow", "planned")

	wantGate(t, f.ctl, "Bash", "", "git worktree add -b "+id+" "+filepath.Join(tmp, "wt")+" origin/main", true)
	wantGate(t, tmp, "Bash", "", "git -C "+f.ctl+" worktree add -b "+id+" "+filepath.Join(tmp, "wt")+" origin/main", true)

	ida := createID(t, "story", "create", "--title", "t", "--workflow", "planned", "--repo", "a")
	wantGate(t, f.ctl, "Bash", "", "git -C "+f.a+" worktree add -b "+ida+" "+filepath.Join(tmp, "wta")+" origin/main", true)
}

func TestHookGateWorktreeAddStaleItem(t *testing.T) {
	f := seatedTargetFix(t)
	withOriginMain(t, f.ctl)
	tmp := canonical(t.TempDir())
	add := func(id string) string {
		return "git worktree add -b " + id + " " + filepath.Join(tmp, "wt") + " origin/main"
	}

	id := createID(t, "story", "create", "--title", "t", "--workflow", "planned")
	must(t, "story", "set", id, "--status", "st-plan")
	wantGate(t, f.ctl, "Bash", "", add(id), false, "past its workflow's start state", id, "satelle help edit-gate")

	id2 := createID(t, "story", "create", "--title", "t", "--workflow", "planned")
	must(t, "story", "seat", id2, "--session", "s-2")
	wantGate(t, f.ctl, "Bash", "", add(id2), false, "session s-2 is seated on "+id2)

	ida := createID(t, "story", "create", "--title", "t", "--workflow", "planned", "--repo", "a")
	wantGate(t, f.ctl, "Bash", "", add(ida), false, "targets repo a")

	wantGate(t, f.ctl, "Bash", "", add("sto_ffffffff"), false, "no item sto_ffffffff")
}
