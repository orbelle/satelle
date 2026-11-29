package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

const seatReason = "Edits are allowed only while this session holds a seat"

type syncFixture struct {
	base, origin, main, other string
}

func newSyncFixture(t *testing.T) syncFixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := syncFixture{
		base:   base,
		origin: filepath.Join(base, "origin.git"),
		main:   filepath.Join(base, "main"),
		other:  filepath.Join(base, "other"),
	}
	gittest.Git(t, base, "init", "-q", "--bare", "-b", "main", f.origin)
	gittest.Git(t, base, "init", "-q", "-b", "main", f.main)
	if err := os.WriteFile(filepath.Join(f.main, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, f.main, "add", "a.txt")
	gittest.Git(t, f.main, "commit", "-q", "-m", "init")
	gittest.Git(t, f.main, "remote", "add", "origin", f.origin)
	gittest.Git(t, f.main, "push", "-q", "-u", "origin", "main")
	gittest.Git(t, base, "clone", "-q", f.origin, f.other)
	return f
}

func (f syncFixture) pushUpstream(t *testing.T, msg string) string {
	t.Helper()
	gittest.Git(t, f.other, "pull", "-q", "--ff-only")
	gittest.Git(t, f.other, "commit", "-q", "--allow-empty", "-m", msg)
	gittest.Git(t, f.other, "push", "-q", "origin", "HEAD:refs/heads/main")
	return gittest.Git(t, f.other, "rev-parse", "HEAD")
}

func (f syncFixture) expand(c string) string {
	return strings.NewReplacer("<main>", f.main, "<base>", f.base).Replace(c)
}

func seatlessGate(root string) Gate {
	return Gate{Root: root, TempRoots: []string{}, Grant: func(string) Grant { return Grant{} }, NoSeats: func() bool { return true }}
}

func wantAllowed(t *testing.T, g Gate, cmd, cwd string) {
	t.Helper()
	if v := g.Bash(cmd, cwd); !v.Allow {
		t.Fatalf("%q: refused (%s), want allowed", cmd, v.Reason)
	}
}

func wantRefused(t *testing.T, g Gate, cmd, cwd string, contains ...string) Verdict {
	t.Helper()
	v := g.Bash(cmd, cwd)
	if v.Allow {
		t.Fatalf("%q: allowed, want refused", cmd)
	}
	for _, c := range contains {
		if !strings.Contains(v.Reason, c) {
			t.Errorf("%q: reason %q, want it to contain %q", cmd, v.Reason, c)
		}
	}
	return v
}

func wantRefusedAsToday(t *testing.T, g Gate, cmd, cwd, dir string) {
	t.Helper()
	v := wantRefused(t, g, cmd, cwd, seatReason)
	if today := g.judgePath(dir, false).Reason; v.Reason != today {
		t.Errorf("%q: reason %q, want today's %q", cmd, v.Reason, today)
	}
}

func headOf(t *testing.T, dir string) string {
	t.Helper()
	return gittest.Git(t, dir, "rev-parse", "HEAD")
}

func TestGateMainSyncPull(t *testing.T) {
	f := newSyncFixture(t)
	pushed := f.pushUpstream(t, "upstream")
	g := seatlessGate(f.main)

	for _, c := range []string{"git -C <main> fetch origin main", "git -C <main> pull --ff-only"} {
		cmd := f.expand(c)
		wantAllowed(t, g, cmd, f.main)
		gittest.Git(t, f.base, strings.Fields(cmd)[1:]...)
	}
	if head, up := headOf(t, f.main), gittest.Git(t, f.main, "rev-parse", "origin/main"); head != up || head != pushed {
		t.Fatalf("main at %s, origin/main at %s, want both at the pushed %s", head, up, pushed)
	}

	for _, c := range []string{
		"git -C <main> pull --ff-only origin main",
		"git -C <main> pull origin main --ff-only",
		"git -C <main> pull --ff-only && git -C <main> status",
	} {
		wantAllowed(t, g, f.expand(c), f.main)
	}

	wt := filepath.Join(f.base, "wt")
	gittest.Git(t, f.main, "worktree", "add", "-q", "-b", "wtb", wt)
	wantAllowed(t, seatlessGate(wt), f.expand("git -C <main> pull --ff-only"), wt)
}

func TestGateMainSyncRefusals(t *testing.T) {
	f := newSyncFixture(t)
	f.pushUpstream(t, "upstream")
	g := seatlessGate(f.main)
	gittest.Git(t, f.main, "fetch", "-q", "origin", "main")
	pull := f.expand("git -C <main> pull --ff-only")

	t.Run("plain forms keep today's reason", func(t *testing.T) {
		for _, c := range []string{
			"git -C <main> pull",
			"git -C <main> pull --no-ff",
			"git -C <main> pull --rebase",
			"git -C <main> pull --ff-only origin feature",
			"git -C <main> pull --ff-only --quiet",
			"git -C <main> fetch --all",
			"git -C <main> fetch origin",
			"git -c core.sshCommand=x -C <main> pull --ff-only",
			"git -C <main> --no-pager pull --ff-only",
			"bash -c 'git -C <main> pull --ff-only'",
		} {
			wantRefusedAsToday(t, g, f.expand(c), f.main, f.main)
		}
	})

	t.Run("dirty tree", func(t *testing.T) {
		a := filepath.Join(f.main, "a.txt")
		if err := os.WriteFile(a, []byte("changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		wantRefused(t, g, pull, f.main, seatReason, "the tree is not clean")
		gittest.Git(t, f.main, "checkout", "-q", "--", "a.txt")
		u := filepath.Join(f.main, "untracked.txt")
		if err := os.WriteFile(u, []byte("u\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		wantRefused(t, g, pull, f.main, seatReason, "the tree is not clean")
		if err := os.Remove(u); err != nil {
			t.Fatal(err)
		}
		wantAllowed(t, g, pull, f.main)
	})

	t.Run("scope", func(t *testing.T) {
		wt := filepath.Join(f.base, "wt")
		gittest.Git(t, f.main, "worktree", "add", "-q", "--track", "-b", "wtb", wt, "origin/main")
		wantRefused(t, g, "git -C "+wt+" pull --ff-only", f.main, seatReason, "not this repository's main checkout")

		gittest.Git(t, f.main, "checkout", "-q", "-b", "feature")
		wantRefused(t, g, pull, f.main, seatReason, "not on main")
		gittest.Git(t, f.main, "checkout", "-q", "main")

		gittest.Git(t, f.main, "config", "--unset", "branch.main.merge")
		wantRefused(t, g, pull, f.main, seatReason, "main does not track origin/main")
		gittest.Git(t, f.main, "config", "branch.main.merge", "refs/heads/main")

		foreign := newSyncFixture(t)
		wantRefused(t, g, "git -C "+foreign.main+" pull --ff-only", f.main, "another repository's working tree", "not in this repository")

		v := wantRefused(t, g, f.expand("cd <main> && git -C <main> pull --ff-only"), f.main)
		if v.Reason != CdWriteDenied {
			t.Errorf("cd line: reason %q, want the cd rule", v.Reason)
		}
		wantAllowed(t, g, pull, f.main)
	})

	t.Run("seats", func(t *testing.T) {
		const seated = "this session holds a seat"
		off := g
		off.NoSeats = nil
		wantRefused(t, off, pull, f.main, seatReason, seated)
		held := g
		held.NoSeats = func() bool { return false }
		wantRefused(t, held, pull, f.main, seatReason, seated)
		attach := held
		attach.Grant = func(string) Grant { return Grant{AttachOnly: true, Item: "sto_1", State: "st-plan"} }
		if v := wantRefused(t, attach, pull, f.main, "performer produces an attachment", seated); !v.AttachOnly {
			t.Errorf("attachments-only seat: verdict %+v, want AttachOnly", v)
		}
	})
}

func TestGateMainSyncMerge(t *testing.T) {
	f := newSyncFixture(t)
	pushed := f.pushUpstream(t, "upstream")
	gittest.Git(t, f.main, "fetch", "-q", "origin", "main")
	g := seatlessGate(f.main)
	merge := f.expand("git -C <main> merge --ff-only origin/main")

	wantAllowed(t, g, merge, f.main)
	wantAllowed(t, g, f.expand("git -C <main> merge origin/main --ff-only"), f.main)
	gittest.Git(t, f.base, strings.Fields(merge)[1:]...)
	if head := headOf(t, f.main); head != pushed || head != gittest.Git(t, f.main, "rev-parse", "origin/main") {
		t.Fatalf("main at %s, want origin/main at the pushed %s", head, pushed)
	}

	f.pushUpstream(t, "second")
	gittest.Git(t, f.main, "fetch", "-q", "origin", "main")
	for _, c := range []string{
		"git -C <main> merge origin/main",
		"git -C <main> merge --ff-only origin/feature",
		"git -C <main> merge --ff-only FETCH_HEAD",
		"git -C <main> merge --ff-only refs/remotes/origin/main",
	} {
		wantRefusedAsToday(t, g, f.expand(c), f.main, f.main)
	}
	if err := os.WriteFile(filepath.Join(f.main, "a.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, g, merge, f.main, seatReason, "the tree is not clean")
	gittest.Git(t, f.main, "checkout", "-q", "--", "a.txt")
	gittest.Git(t, f.base, strings.Fields(merge)[1:]...)
	upstream := headOf(t, f.main)

	wt := filepath.Join(f.base, "wt")
	gittest.Git(t, f.main, "worktree", "add", "-q", "-b", "wtb", wt)
	e := gittest.Git(t, f.main, "commit-tree", "-p", "main", "-m", "not on origin", "main^{tree}")
	const notNamed = "origin/main does not name refs/remotes/origin/main"
	const notOrigin = "origin/main is not the commit origin's main holds"
	for _, r := range []struct {
		name, want string
		redirect   []string
		dir        string
		undo       []string
	}{
		{"local branch", notNamed, []string{"branch", "origin/main", e}, f.main, []string{"branch", "-q", "-D", "origin/main"}},
		{"tag", notNamed, []string{"tag", "origin/main", e}, f.main, []string{"tag", "-d", "origin/main"}},
		{"moved tracking ref", notOrigin, []string{"update-ref", "refs/remotes/origin/main", e}, wt, []string{"update-ref", "refs/remotes/origin/main", upstream}},
	} {
		t.Run(r.name, func(t *testing.T) {
			gittest.Git(t, r.dir, r.redirect...)
			wantRefused(t, g, merge, f.main, seatReason, r.want)
			if head := headOf(t, f.main); head != upstream {
				t.Fatalf("main moved to %s", head)
			}
			gittest.Git(t, r.dir, r.undo...)
			wantAllowed(t, g, merge, f.main)
		})
	}

	f.pushUpstream(t, "stale")
	wantRefused(t, g, merge, f.main, seatReason, notOrigin, "fetch origin main first")
	gittest.Git(t, f.main, "fetch", "-q", "origin", "main")
	wantAllowed(t, g, merge, f.main)

	gittest.Git(t, f.main, "config", "remote.origin.url", filepath.Join(f.base, "missing.git"))
	wantRefused(t, g, merge, f.main, seatReason, notOrigin)
}
