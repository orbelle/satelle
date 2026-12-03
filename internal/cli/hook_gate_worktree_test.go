//go:build unix

package cli

import (
	"path/filepath"
	"strings"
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

func TestHookGateWorktreeAddBranchPrefix(t *testing.T) {
	f := seatedTargetFix(t)
	withOriginMain(t, f.ctl)
	withOriginMain(t, f.a)
	tmp := canonical(t.TempDir())
	id := createID(t, "story", "create", "--title", "t", "--workflow", "planned")
	ida := createID(t, "story", "create", "--title", "t", "--workflow", "planned", "--repo", "a")
	add := "git worktree add -b feature/" + id + " " + filepath.Join(tmp, "wt") + " origin/main"

	wantGate(t, f.ctl, "Bash", "", add, false, "feature/"+id+" is not an item id", "satelle help edit-gate")

	withBranchPrefixes(t, f.ctl, `["feature/", "hotfix/", "bad-"]`)
	wantGate(t, f.ctl, "Bash", "", add, true)
	wantGate(t, f.ctl, "Bash", "", "git worktree add -b hotfix/"+id+" "+filepath.Join(tmp, "wt")+" origin/main", true)
	wantGate(t, f.ctl, "Bash", "", "git worktree add -b "+id+" "+filepath.Join(tmp, "wt")+" origin/main", true)
	wantGate(t, f.ctl, "Bash", "", "git -C "+f.a+" worktree add -b feature/"+ida+" "+filepath.Join(tmp, "wta")+" origin/main", true)

	for _, row := range []struct{ branch, want string }{
		{"bugfix/" + id, "is neither an item id nor a configured [repo] branch_prefixes prefix"},
		{"feature/" + id + "x", "followed by " + id + "x, not an item id"},
		{"feature/" + ida, "targets repo a"},
		{"feature/sto_ffffffff", "no item sto_ffffffff"},
		{"bad-" + id, "branch prefix bad- in [repo] branch_prefixes is not a safe ref fragment"},
	} {
		wantGate(t, f.ctl, "Bash", "", "git worktree add -b "+row.branch+" "+filepath.Join(tmp, "wt")+" origin/main", false, row.want)
	}
}

func TestStorySeatOnPrefixedWorktree(t *testing.T) {
	f := seatedTargetFix(t)
	withOriginMain(t, f.ctl)
	withOriginMain(t, f.a)
	withBranchPrefixes(t, f.ctl, `["feature/"]`)
	tmp := canonical(t.TempDir())
	for _, repo := range []string{"", "a"} {
		args := []string{"story", "create", "--title", "t", "--workflow", "planned"}
		checkout := f.ctl
		if repo != "" {
			args = append(args, "--repo", repo)
			checkout = f.a
		}
		idP, idI := createID(t, args...), createID(t, args...)
		p, i := filepath.Join(tmp, "p"+repo), filepath.Join(tmp, "i"+repo)
		addP := "git -C " + checkout + " worktree add -b feature/" + idP + " " + p + " origin/main"
		addI := "git -C " + checkout + " worktree add -b " + idI + " " + i + " origin/main"
		wantGate(t, f.ctl, "Bash", "", addP, true)
		wantGate(t, f.ctl, "Bash", "", addI, true)
		gittest.Git(t, f.ctl, strings.Fields(addP)[1:]...)
		gittest.Git(t, f.ctl, strings.Fields(addI)[1:]...)
		must(t, "story", "seat", idP, "--location", "local:"+p, "--base", "origin/main", "--session", "s-p"+repo)
		must(t, "story", "seat", idI, "--location", "local:"+i, "--base", "origin/main", "--session", "s-i"+repo)

		k := openTestKernel(t)
		sp, err := k.Cache.Seats("", idP)
		if err != nil || len(sp) != 1 {
			t.Fatalf("seats on %s: %+v %v", idP, sp, err)
		}
		si, err := k.Cache.Seats("", idI)
		if err != nil || len(si) != 1 {
			t.Fatalf("seats on %s: %+v %v", idI, si, err)
		}
		gp, gi := sp[0], si[0]
		origin := gittest.Git(t, checkout, "rev-parse", "origin/main")
		if gp.Base != origin || gp.Base != gi.Base || gp.BaseRef != gi.BaseRef {
			t.Errorf("repo %q: prefixed seat base %s %s, bare seat base %s %s; want both at origin/main %s", repo, gp.Base, gp.BaseRef, gi.Base, gi.BaseRef, origin)
		}
		if strings.ReplaceAll(gp.Location, p, i) != gi.Location || strings.ReplaceAll(gp.Checkout, p, i) != gi.Checkout {
			t.Errorf("repo %q: prefixed seat %+v, bare seat %+v; want them recorded alike", repo, gp, gi)
		}
	}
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
	wantGate(t, f.ctl, "Bash", "", add(id), true)
	for _, s := range []string{"st-build", "st-done"} {
		must(t, "story", "set", id, "--status", s)
	}
	wantGate(t, f.ctl, "Bash", "", add(id), false, "item "+id+" is in terminal state", "satelle help edit-gate")

	id2 := createID(t, "story", "create", "--title", "t", "--workflow", "planned")
	must(t, "story", "seat", id2, "--session", "s-2")
	wantGate(t, f.ctl, "Bash", "", add(id2), false, "session s-2 is seated on "+id2)

	ida := createID(t, "story", "create", "--title", "t", "--workflow", "planned", "--repo", "a")
	wantGate(t, f.ctl, "Bash", "", add(ida), false, "targets repo a")

	wantGate(t, f.ctl, "Bash", "", add("sto_ffffffff"), false, "no item sto_ffffffff")
}

func TestHookGateRegisteredFetchThenWorktree(t *testing.T) {
	f := seatedTargetFix(t)
	withOriginMain(t, f.a)
	tmp := canonical(t.TempDir())
	ida := createID(t, "story", "create", "--title", "t", "--workflow", "planned", "--repo", "a")

	fetch := "git -C " + f.a + " fetch origin main"
	wantGate(t, f.ctl, "Bash", "", fetch, true)
	wantGate(t, f.ctl, "Bash", "", "git -C "+f.a+" worktree add -b "+ida+" "+filepath.Join(tmp, "wta")+" origin/main", true)

	wantGate(t, f.ctl, "Bash", "", "git -C "+f.a+" pull --ff-only", false, "only git -C "+f.a+" fetch origin main is")
	wantGate(t, f.ctl, "Bash", "", "git -C "+f.a+" fetch --prune origin main", false, "another repository's working tree")

	seatOnTarget(t, "b", "st-build")
	wantGate(t, f.ctl, "Bash", "", fetch, false, "repo b at")
}
