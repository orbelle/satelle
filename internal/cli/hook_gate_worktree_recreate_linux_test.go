//go:build linux

package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/seatlife"
)

func pastStart(t *testing.T, repo string, states ...string) string {
	t.Helper()
	args := []string{"story", "create", "--title", "t", "--workflow", "planned"}
	if repo != "" {
		args = append(args, "--repo", repo)
	}
	id := createID(t, args...)
	for _, s := range append([]string{"st-plan"}, states...) {
		must(t, "story", "set", id, "--status", s)
	}
	return id
}

func goneSeat(t *testing.T, id, session, location string) {
	t.Helper()
	must(t, "story", "seat", id, "--session", session, "--location", location)
	if err := seatlife.Own(config.GlobalDir(), session, killedProc(t)); err != nil {
		t.Fatal(err)
	}
}

func unverifiedSeat(t *testing.T, id, session, location string) {
	t.Helper()
	must(t, "story", "seat", id, "--session", session, "--location", location)
	if err := seatlife.Forget(config.GlobalDir(), session); err != nil {
		t.Fatal(err)
	}
}

func seatSessions(t *testing.T, id string) []string {
	t.Helper()
	var out []string
	for _, s := range seatsOn(t, id) {
		out = append(out, s.Session)
	}
	slices.Sort(out)
	return out
}

func TestHookGateWorktreeRecreateOnBranch(t *testing.T) {
	f := seatedTargetFix(t)
	withOriginMain(t, f.ctl)
	withOriginMain(t, f.a)
	tmp := canonical(t.TempDir())

	id := pastStart(t, "")
	gittest.Git(t, f.ctl, "branch", id, "origin/main")
	wantGate(t, f.ctl, "Bash", "", "git worktree add "+filepath.Join(tmp, "wt")+" "+id, true)
	wantGate(t, tmp, "Bash", "", "git -C "+f.ctl+" worktree add "+filepath.Join(tmp, "wt")+" "+id, true)

	ida := pastStart(t, "a")
	gittest.Git(t, f.a, "branch", ida, "origin/main")
	wantGate(t, f.ctl, "Bash", "", "git -C "+f.a+" worktree add "+filepath.Join(tmp, "wta")+" "+ida, true)

	withBranchPrefixes(t, f.ctl, `["feature/"]`)
	id2 := pastStart(t, "")
	gittest.Git(t, f.ctl, "branch", "feature/"+id2, "origin/main")
	wantGate(t, f.ctl, "Bash", "", "git worktree add "+filepath.Join(tmp, "wt2")+" feature/"+id2, true)

	idg := pastStart(t, "")
	gittest.Git(t, f.ctl, "branch", idg, "origin/main")
	goneSeat(t, idg, "s-gone", "local:"+filepath.Join(tmp, "old"))
	wantGate(t, f.ctl, "Bash", "", "git worktree add "+filepath.Join(tmp, "wtg")+" "+idg, true)

	idl := pastStart(t, "")
	gittest.Git(t, f.ctl, "branch", idl, "origin/main")
	left := filepath.Join(tmp, "leftover")
	if err := os.Mkdir(left, 0o755); err != nil {
		t.Fatal(err)
	}
	goneSeat(t, idl, "s-left", "local:"+left)
	wantGate(t, f.ctl, "Bash", "", "git worktree add "+filepath.Join(tmp, "wtl")+" "+idl, true)
}

func TestHookGateWorktreeRecreateNewBranch(t *testing.T) {
	f := seatedTargetFix(t)
	withOriginMain(t, f.ctl)
	withBranchPrefixes(t, f.ctl, `["feature/"]`)
	tmp := canonical(t.TempDir())
	id := pastStart(t, "", "st-build")
	add := func(b string) string {
		return "git worktree add -b " + b + " " + filepath.Join(tmp, "wt") + " origin/main"
	}
	wantGate(t, f.ctl, "Bash", "", add(id), true)
	wantGate(t, f.ctl, "Bash", "", add("feature/"+id), true)
	gittest.Git(t, f.ctl, "branch", "feature/"+id, "origin/main")
	wantGate(t, f.ctl, "Bash", "", add(id), false, "item branch feature/"+id+" already exists", "git worktree add <path> feature/"+id, "satelle help edit-gate")
}

func TestHookGateWorktreeRecreateRefused(t *testing.T) {
	f := seatedTargetFix(t)
	withOriginMain(t, f.ctl)
	tmp := canonical(t.TempDir())
	wt := filepath.Join(tmp, "wt")
	onBranch := func(id string) string { return "git worktree add " + wt + " " + id }
	item := func(states ...string) string {
		id := pastStart(t, "", states...)
		gittest.Git(t, f.ctl, "branch", id, "origin/main")
		return id
	}

	live := item()
	unverifiedSeat(t, live, "s-2", "local:"+filepath.Join(tmp, "gone2"))
	wantGate(t, f.ctl, "Bash", "", onBranch(live), false, "session s-2 holds a live seat on "+live, "unverified", "satelle help edit-gate")

	far := item()
	must(t, "story", "seat", far, "--session", "s-3", "--location", "remote:n1")
	wantGate(t, f.ctl, "Bash", "", onBranch(far), false, "session s-3 holds a live seat", "elsewhere")

	held := filepath.Join(tmp, "held")
	gittest.Git(t, f.ctl, "worktree", "add", "-q", "-b", "held-branch", held, "origin/main")
	still := item()
	goneSeat(t, still, "s-gone", "local:"+held)
	wantGate(t, f.ctl, "Bash", "", onBranch(still), false, "records local:"+held+", which still exists as a git work tree", "satelle story seat "+still, "satelle help edit-gate")

	broken := item()
	bdir := brokenGitFile(t, filepath.Join(tmp, "broken"))
	goneSeat(t, broken, "s-broken", "local:"+bdir)
	wantGate(t, f.ctl, "Bash", "", onBranch(broken), false, "cannot confirm is gone", "remove "+bdir)

	t.Run("unreadable .git", func(t *testing.T) {
		un := item()
		udir := unreadableGitDir(t, filepath.Join(tmp, "unread"))
		goneSeat(t, un, "s-unread", "local:"+udir)
		wantGate(t, f.ctl, "Bash", "", onBranch(un), false, "cannot confirm is gone")
	})

	done := item("st-build", "st-done")
	wantGate(t, f.ctl, "Bash", "", onBranch(done), false, "terminal state")
	doneBare := pastStart(t, "", "st-build", "st-done")
	wantGate(t, f.ctl, "Bash", "", "git worktree add -b "+doneBare+" "+wt+" origin/main", false, "terminal state")

	free := item()
	wantGate(t, f.ctl, "Bash", "", "git worktree add "+wt+" other", false, "other is not an item id")
	wantGate(t, f.ctl, "Bash", "", "git worktree add -b "+free+" "+wt+" origin/main", false, "branch "+free+" already exists")
	missing := pastStart(t, "")
	wantGate(t, f.ctl, "Bash", "", onBranch(missing), false, "branch "+missing+" does not exist")
	for _, row := range []struct{ cmd, want string }{
		{"git worktree add --force " + wt + " " + free, "--force is not allowed"},
		{"git worktree add --detach " + wt + " " + free, "--detach is not allowed"},
		{"git worktree add --force -b " + missing + " " + wt + " origin/main", "--force is not allowed"},
		{"git worktree add --detach -b " + missing + " " + wt + " origin/main", "--detach is not allowed"},
		{"git worktree add -B " + free + " " + wt + " origin/main", "-B resets an existing branch"},
	} {
		wantGate(t, f.ctl, "Bash", "", row.cmd, false, row.want, "satelle help edit-gate")
	}

	inheritGitEnv(t, f.ctl)
	wantGate(t, f.ctl, "Bash", "", onBranch(still), false, "records local:"+held+", which still exists as a git work tree")
	wantAbsent(t, wt)
}

func inheritGitEnv(t *testing.T, ctl string) {
	t.Helper()
	t.Setenv("GIT_DIR", filepath.Join(ctl, ".git"))
	t.Setenv("GIT_WORK_TREE", ctl)
}

func wantAbsent(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s exists, want it not created", p)
		}
	}
}

func TestRecreatedWorktreeSeatAndEdits(t *testing.T) {
	t.Run("self", func(t *testing.T) {
		f := seatedTargetFix(t)
		withOriginMain(t, f.ctl)
		tmp := canonical(t.TempDir())
		id := pastStart(t, "")
		old, wt := filepath.Join(tmp, "old"), filepath.Join(tmp, "wt")
		gittest.Git(t, f.ctl, "worktree", "add", "-q", "-b", id, old, "origin/main")
		goneSeat(t, id, "s-gone", "local:"+old)
		gittest.Git(t, f.ctl, "worktree", "remove", old)

		add := "git worktree add " + wt + " " + id
		wantGate(t, f.ctl, "Bash", "", add, true)
		gittest.Git(t, f.ctl, strings.Fields(add)[1:]...)
		out := must(t, "story", "seat", id, "--location", "local:"+wt, "--session", "s-1")
		if !strings.Contains(out, "released the gone seat of session s-gone on "+id+": its worktree "+old+" no longer exists") {
			t.Errorf("seat output lacks the release of s-gone:\n%s", out)
		}
		if got := seatSessions(t, id); !slices.Equal(got, []string{"s-1"}) {
			t.Errorf("seats on %s = %v, want [s-1]", id, got)
		}
		wantWrite(t, f.ctl, filepath.Join(wt, "x.go"), false, "st-plan")
		must(t, "story", "set", id, "--status", "st-build")
		wantWrite(t, f.ctl, filepath.Join(wt, "x.go"), true)
	})

	t.Run("registered repo", func(t *testing.T) {
		f := seatedTargetFix(t)
		withOriginMain(t, f.ctl)
		withOriginMain(t, f.a)
		tmp := canonical(t.TempDir())
		ida := pastStart(t, "a")
		old, wta := filepath.Join(tmp, "wold"), filepath.Join(tmp, "wta")
		gittest.Git(t, f.a, "worktree", "add", "-q", "-b", ida, old, "origin/main")
		goneSeat(t, ida, "s-gone", "local:"+old)
		gittest.Git(t, f.a, "worktree", "remove", old)

		add := "git -C " + f.a + " worktree add " + wta + " " + ida
		wantGate(t, f.ctl, "Bash", "", add, true)
		gittest.Git(t, f.ctl, strings.Fields(add)[1:]...)
		out := must(t, "story", "seat", ida, "--location", "local:"+wta, "--session", "s-1")
		if !strings.Contains(out, "released the gone seat of session s-gone on "+ida) {
			t.Errorf("seat output lacks the release of s-gone:\n%s", out)
		}
		k := openTestKernel(t)
		it, ok, err := k.Cache.Item(ida)
		if err != nil || !ok {
			t.Fatalf("item %s: %v %v", ida, ok, err)
		}
		if got, err := kernel.LiveCheckout(it, chain(t, ida)); err != nil || got != wta {
			t.Errorf("LiveCheckout = %q, %v; want %s", got, err, wta)
		}
		k.Close()

		wantWrite(t, f.ctl, filepath.Join(wta, "x.go"), false, "st-plan")
		wantGate(t, f.ctl, "Bash", "", "git -C "+wta+" commit -m x", false, "st-plan")
		must(t, "story", "set", ida, "--status", "st-build")
		wantWrite(t, f.ctl, filepath.Join(wta, "x.go"), true)
		wantWrite(t, f.ctl, filepath.Join(f.a, "x.go"), false, "repo a at "+wta)
	})
}

func TestSeatReleasesOnlyVacatedGoneSeats(t *testing.T) {
	f := seatedTargetFix(t)
	withOriginMain(t, f.ctl)
	tmp := canonical(t.TempDir())
	held := filepath.Join(tmp, "held")
	gittest.Git(t, f.ctl, "worktree", "add", "-q", "-b", "held-branch", held, "origin/main")
	left := filepath.Join(tmp, "leftover")
	if err := os.Mkdir(left, 0o755); err != nil {
		t.Fatal(err)
	}
	broken := brokenGitFile(t, filepath.Join(tmp, "broken"))

	id := pastStart(t, "")
	gone := map[string]string{"s-removed": filepath.Join(tmp, "removed"), "s-left": left, "s-held": held, "s-broken": broken}
	for s, p := range gone {
		must(t, "story", "seat", id, "--session", s, "--location", "local:"+p)
	}
	must(t, "story", "seat", id, "--session", "s-unverified", "--location", "local:"+filepath.Join(tmp, "removed2"))
	must(t, "story", "seat", id, "--session", "s-remote", "--location", "remote:n1")
	home := config.GlobalDir()
	for s := range gone {
		if err := seatlife.Own(home, s, killedProc(t)); err != nil {
			t.Fatal(err)
		}
	}
	if err := seatlife.Forget(home, "s-unverified"); err != nil {
		t.Fatal(err)
	}

	inheritGitEnv(t, f.ctl)
	out := must(t, "story", "seat", id, "--session", "s-1", "--location", "local:"+filepath.Join(tmp, "wt"))
	for _, w := range []string{
		"released the gone seat of session s-removed on " + id,
		"released the gone seat of session s-left on " + id,
		"kept the gone seat of session s-broken on " + id + ": satelle cannot confirm local:" + broken + " is gone",
	} {
		if !strings.Contains(out, w) {
			t.Errorf("seat output lacks %q:\n%s", w, out)
		}
	}
	for _, s := range []string{"s-held", "s-unverified", "s-remote"} {
		if strings.Contains(out, "session "+s+" ") {
			t.Errorf("seat output names %s, want it left alone:\n%s", s, out)
		}
	}
	want := []string{"s-1", "s-broken", "s-held", "s-remote", "s-unverified"}
	if got := seatSessions(t, id); !slices.Equal(got, want) {
		t.Errorf("seats on %s = %v, want %v", id, got, want)
	}

	refused := pastStart(t, "")
	goneSeat(t, refused, "s-removed", "local:"+filepath.Join(tmp, "removed3"))
	if out, err := run(t, "", "story", "seat", refused, "--session", "s-1", "--location", "bogus:x"); err == nil {
		t.Fatalf("seat at bogus:x succeeded:\n%s", out)
	}
	if got := seatSessions(t, refused); !slices.Equal(got, []string{"s-removed"}) {
		t.Errorf("a refused bind changed the seats on %s: %v", refused, got)
	}
}
