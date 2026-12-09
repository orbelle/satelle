package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

const (
	refreshItem    = "sto_aaaaaaaa"
	syncSentence   = "is allowed without a seat only"
	notInFence     = "not in this repository or a worktree of a registered checkout"
	refreshOnALine = "on a line of its own"
)

var (
	attachGrant = Grant{AttachOnly: true, Item: refreshItem, State: "plan"}
	noGrant     = Grant{}
)

type refreshFixture struct {
	syncFixture
	wt string
}

func newRefreshFixture(t *testing.T, branch string) refreshFixture {
	t.Helper()
	f := refreshFixture{syncFixture: newSyncFixture(t)}
	f.wt = filepath.Join(f.base, "wt")
	gittest.Git(t, f.main, "worktree", "add", "-q", "-b", branch, f.wt, "origin/main")
	f.pushUpstream(t, "upstream one")
	f.pushUpstream(t, "upstream two")
	gittest.Git(t, f.main, "fetch", "-q", "origin", "main")
	return f
}

func (f refreshFixture) merge() string { return "git -C " + f.wt + " merge --ff-only origin/main" }

func seatedGate(root string, grant Grant, at string, seated ...SeatedItem) Gate {
	return Gate{
		Root:      root,
		TempRoots: []string{},
		Grant:     func(string) Grant { return grant },
		SeatedAt: func(tree string) []SeatedItem {
			if tree == at {
				return seated
			}
			return nil
		},
	}
}

func selfSeat(id string) SeatedItem { return SeatedItem{ID: id, Self: true} }

func wantRefreshRefused(t *testing.T, g Gate, f refreshFixture, cmd string, contains ...string) {
	t.Helper()
	before := headOf(t, f.wt)
	wantRefused(t, g, cmd, f.main, contains...)
	if head := headOf(t, f.wt); head != before {
		t.Fatalf("%q: worktree moved from %s to %s", cmd, before, head)
	}
}

func TestWorktreeRefreshIdle(t *testing.T) {
	f := newRefreshFixture(t, refreshItem)
	rf := WorktreeRefresh(f.wt)
	if rf.Why != "" || rf.Behind != 2 || rf.Own || rf.Dirty || !rf.Idle() {
		t.Fatalf("WorktreeRefresh = %+v, want 2 behind, idle", rf)
	}
	if up := gittest.Git(t, f.main, "rev-parse", "origin/main"); rf.Tip != up {
		t.Fatalf("Tip %s, want origin/main %s", rf.Tip, up)
	}
}

func TestGateRefreshIdleWorktreeAtAnyState(t *testing.T) {
	for _, c := range []struct {
		name  string
		grant Grant
	}{
		{"attachments only", attachGrant},
		{"no performer", noGrant},
		{"tree", Grant{Tree: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newRefreshFixture(t, refreshItem)
			g := seatedGate(f.main, c.grant, f.wt, selfSeat(refreshItem))
			wantAllowed(t, g, f.merge(), f.main)
			wantAllowed(t, g, f.merge(), f.wt)
			gittest.Git(t, f.base, strings.Fields(f.merge())[1:]...)
			if head, up := headOf(t, f.wt), gittest.Git(t, f.main, "rev-parse", "origin/main"); head != up {
				t.Fatalf("worktree at %s, want origin/main %s", head, up)
			}
		})
	}

	t.Run("branch prefix", func(t *testing.T) {
		f := newRefreshFixture(t, "feature/"+refreshItem)
		g := seatedGate(f.main, attachGrant, f.wt, selfSeat(refreshItem))
		wantRefreshRefused(t, g, f, f.merge(), "not on the seated item's branch")
		g.BranchPrefixes = []string{"feature/"}
		wantAllowed(t, g, f.merge(), f.main)
	})

	t.Run("target worktree", func(t *testing.T) {
		f := newSyncFixture(t)
		tgt := newRefreshFixture(t, "sto_bbbbbbbb")
		g := seatedGate(f.main, noGrant, tgt.wt, SeatedItem{ID: "sto_bbbbbbbb"})
		wantRefreshRefused(t, g, tgt, tgt.merge(), notInFence)
		g.Checkouts = func() []string { return []string{tgt.main} }
		wantAllowed(t, g, tgt.merge(), f.main)
		gittest.Git(t, f.base, strings.Fields(tgt.merge())[1:]...)
		if head, up := headOf(t, tgt.wt), gittest.Git(t, tgt.main, "rev-parse", "origin/main"); head != up {
			t.Fatalf("target worktree at %s, want origin/main %s", head, up)
		}
	})
}

func TestGateRefreshRefusesWorktreeWithWork(t *testing.T) {
	for name, grant := range map[string]Grant{"attachments only": attachGrant, "no performer": noGrant} {
		t.Run(name, func(t *testing.T) {
			f := newRefreshFixture(t, refreshItem)
			g := seatedGate(f.main, grant, f.wt, selfSeat(refreshItem))

			if err := os.WriteFile(filepath.Join(f.wt, "new.txt"), []byte("n\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			wantRefreshRefused(t, g, f, f.merge(), syncSentence, "not clean")
			if err := os.WriteFile(filepath.Join(f.wt, "a.txt"), []byte("edited\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			wantRefreshRefused(t, g, f, f.merge(), "not clean")
			if err := os.Remove(filepath.Join(f.wt, "new.txt")); err != nil {
				t.Fatal(err)
			}
			wantRefreshRefused(t, g, f, f.merge(), "not clean")
			gittest.Git(t, f.wt, "checkout", "-q", "--", "a.txt")
			wantAllowed(t, g, f.merge(), f.main)

			gittest.Git(t, f.wt, "commit", "-q", "--allow-empty", "-m", "own work")
			wantRefreshRefused(t, g, f, f.merge(), syncSentence, "commits origin/main lacks")
			if rf := WorktreeRefresh(f.wt); rf.Why != "" || !rf.Own || rf.Behind != 2 || rf.Idle() {
				t.Fatalf("WorktreeRefresh = %+v, want own work, 2 behind", rf)
			}
		})
	}
}

func TestGateRefreshFailsClosedOnUnreadableStatus(t *testing.T) {
	for name, grant := range map[string]Grant{"attachments only": attachGrant, "no performer": noGrant} {
		t.Run(name, func(t *testing.T) {
			f := newRefreshFixture(t, refreshItem)
			g := seatedGate(f.main, grant, f.wt, selfSeat(refreshItem))
			if err := os.WriteFile(filepath.Join(f.wt, "a.txt"), []byte("edited\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(f.wt, "new.txt"), []byte("n\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			gitDir := gittest.Git(t, f.wt, "rev-parse", "--absolute-git-dir")
			index := filepath.Join(gitDir, "index")
			if err := os.WriteFile(index, []byte("garbage"), 0o644); err != nil {
				t.Fatal(err)
			}

			wantRefreshRefused(t, g, f, f.merge(), "git status could not be read here")
			if rf := WorktreeRefresh(f.wt); !strings.Contains(rf.Why, "git status could not be read here") || rf.Dirty || rf.Idle() {
				t.Fatalf("WorktreeRefresh = %+v, want a failed status read, not idle", rf)
			}

			if err := os.Remove(index); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(f.wt, "new.txt")); err != nil {
				t.Fatal(err)
			}
			gittest.Git(t, f.wt, "reset", "-q")
			gittest.Git(t, f.wt, "checkout", "-q", "--", "a.txt")
			wantAllowed(t, g, f.merge(), f.main)
		})
	}
}

func TestWorktreeRefreshNoTrackingRef(t *testing.T) {
	f := newRefreshFixture(t, refreshItem)
	gittest.Git(t, f.main, "update-ref", "-d", "refs/remotes/origin/main")
	rf := WorktreeRefresh(f.wt)
	if !strings.Contains(rf.Why, "origin/main") || rf.Idle() {
		t.Fatalf("WorktreeRefresh = %+v, want Why naming origin/main, not idle", rf)
	}
	g := seatedGate(f.main, attachGrant, f.wt, selfSeat(refreshItem))
	wantRefreshRefused(t, g, f, f.merge(), "origin/main is not fetched here")
}

func TestGateRefreshProvesOrigin(t *testing.T) {
	f := newRefreshFixture(t, refreshItem)
	g := seatedGate(f.main, attachGrant, f.wt, selfSeat(refreshItem))
	upstream := gittest.Git(t, f.main, "rev-parse", "origin/main")
	e := gittest.Git(t, f.wt, "commit-tree", "-p", "HEAD", "-m", "not on origin", "HEAD^{tree}")
	const notNamed = "origin/main does not name refs/remotes/origin/main"
	const notOrigin = "origin/main is not the commit origin's main holds"

	for _, r := range []struct {
		name, want     string
		redirect, undo []string
	}{
		{"moved tracking ref", notOrigin, []string{"update-ref", "refs/remotes/origin/main", e}, []string{"update-ref", "refs/remotes/origin/main", upstream}},
		{"local branch", notNamed, []string{"branch", "origin/main", e}, []string{"branch", "-q", "-D", "origin/main"}},
		{"tag", notNamed, []string{"tag", "origin/main", e}, []string{"tag", "-d", "origin/main"}},
	} {
		t.Run(r.name, func(t *testing.T) {
			gittest.Git(t, f.wt, r.redirect...)
			wantRefreshRefused(t, g, f, f.merge(), r.want)
			gittest.Git(t, f.wt, r.undo...)
			wantAllowed(t, g, f.merge(), f.main)
		})
	}

	wantRefreshRefused(t, g, f, "git -C "+f.wt+" update-ref refs/remotes/origin/main "+e+" && "+f.merge(), "whose performer produces an attachment")
	wantRefreshRefused(t, g, f, "git -C "+f.wt+" status && "+f.merge(), refreshOnALine)

	f.pushUpstream(t, "stale")
	wantRefreshRefused(t, g, f, f.merge(), notOrigin, "a session that holds no seat fetches it")
	gittest.Git(t, f.main, "fetch", "-q", "origin", "main")
	wantAllowed(t, g, f.merge(), f.main)

	gittest.Git(t, f.main, "config", "remote.origin.url", filepath.Join(f.base, "missing.git"))
	wantRefreshRefused(t, g, f, f.merge(), notOrigin)
}

func TestGateRefreshOtherWritesStayRefused(t *testing.T) {
	f := newRefreshFixture(t, refreshItem)
	g := seatedGate(f.main, attachGrant, f.wt, selfSeat(refreshItem))
	if err := os.MkdirAll(filepath.Join(f.wt, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	today := g.judgePath(f.wt, false).Reason
	if !strings.Contains(today, "whose performer produces an attachment") {
		t.Fatalf("judgePath reason %q, want the attachments-only reason", today)
	}

	for _, cmd := range []string{
		"git -C " + f.wt + " pull --ff-only",
		"git -C " + f.wt + " fetch origin main",
	} {
		v := g.Bash(cmd, f.main)
		if v.Allow || !strings.HasPrefix(v.Reason, today) || strings.Contains(v.Reason, "idle seated worktree") {
			t.Errorf("%q: verdict %+v, want today's refusal", cmd, v)
		}
	}
	if v := g.Bash("git -C "+f.wt+" merge --ff-only origin/main --no-edit", f.main); v.Allow || v.Reason != today {
		t.Errorf("merge --no-edit: verdict %+v, want today's %q", v, today)
	}
	v := wantRefused(t, g, "git -C "+f.wt+"/sub merge --ff-only origin/main", f.main, "not the root of the worktree")
	if today := g.judgePath(filepath.Join(f.wt, "sub"), false).Reason; !strings.HasPrefix(v.Reason, today) {
		t.Errorf("sub merge: reason %q, want it to start with today's %q", v.Reason, today)
	}
	if v := g.Edit(filepath.Join(f.wt, "a.txt")); v.Allow || !v.AttachOnly {
		t.Errorf("edit a.txt: verdict %+v, want the attachments-only refusal", v)
	}

	unseated := g
	unseated.SeatedAt = nil
	wantRefreshRefused(t, unseated, f, f.merge(), syncSentence)
	none := seatedGate(f.main, attachGrant, f.wt)
	wantRefreshRefused(t, none, f, f.merge(), "holds no seat at "+f.wt)

	gittest.Git(t, f.wt, "checkout", "-q", "-b", "other")
	wantRefreshRefused(t, g, f, f.merge(), "not on the seated item's branch")
	gittest.Git(t, f.wt, "checkout", "-q", refreshItem)
	wantAllowed(t, g, f.merge(), f.main)
	g.Targets = func() []Target { return []Target{{Problem: "the registry cannot be read"}} }
	wantRefreshRefused(t, g, f, f.merge(), "seats cannot be resolved")
}

func TestGateRefreshRepositoryFence(t *testing.T) {
	f := newSyncFixture(t)
	other := newRefreshFixture(t, refreshItem)

	g := seatedGate(f.main, attachGrant, other.wt, selfSeat(refreshItem))
	wantRefreshRefused(t, g, other, other.merge(), notInFence)

	g = seatedGate(f.main, noGrant, other.wt, SeatedItem{ID: refreshItem})
	g.Checkouts = func() []string { return []string{f.main} }
	wantRefreshRefused(t, g, other, other.merge(), notInFence)
}
