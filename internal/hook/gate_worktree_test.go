package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

type freshCall struct {
	id, tree   string
	self       bool
	existing   bool
	itemBranch string
}

type freshStub struct{ calls []freshCall }

func (s *freshStub) fresh(q WorktreeAdd) string {
	s.calls = append(s.calls, freshCall{q.ID, q.Tree, q.Self, q.Existing, q.ItemBranch})
	if q.ID == "sto_ffffffff" {
		return "no item sto_ffffffff in this repository"
	}
	return ""
}

func worktreeGate(f syncFixture, checkouts ...string) (Gate, *freshStub) {
	stub := &freshStub{}
	g := seatlessGate(f.main)
	g.Checkouts = func() []string { return checkouts }
	g.WorktreeItem = stub.fresh
	return g, stub
}

func scratchDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if tree := gitRootOf(d); tree != "" {
		t.Skipf("the temp dir %s is inside the git working tree %s", d, tree)
	}
	return d
}

func wantAbsent(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s exists, want it not created", p)
		}
	}
}

func runGit(t *testing.T, cwd, cmd string) {
	t.Helper()
	gittest.Git(t, cwd, strings.Fields(cmd)[1:]...)
}

func TestGateWorktreeAddAllowed(t *testing.T) {
	f := newSyncFixture(t)
	other := newSyncFixture(t)
	s := scratchDir(t)
	g, stub := worktreeGate(f, other.main)
	origin := gittest.Git(t, f.main, "rev-parse", "origin/main")

	plain := "git worktree add -b sto_1 " + s + "/wt1 origin/main"
	wantAllowed(t, g, plain, f.main)
	runGit(t, f.main, plain)
	withC := "git -C " + f.main + " worktree add -b sto_2 " + s + "/wt2 origin/main"
	wantAllowed(t, g, withC, s)
	runGit(t, s, withC)
	for _, wt := range []string{"wt1", "wt2"} {
		if head := headOf(t, filepath.Join(s, wt)); head != origin {
			t.Errorf("%s at %s, want origin/main %s", wt, head, origin)
		}
	}
	for _, c := range stub.calls {
		if !c.self || c.tree != f.main {
			t.Errorf("FreshItem saw %+v, want self at %s", c, f.main)
		}
	}
	if len(stub.calls) != 2 {
		t.Fatalf("FreshItem called %d times, want 2", len(stub.calls))
	}

	stub.calls = nil
	reg := "git -C " + other.main + " worktree add -b sto_3 " + s + "/wt3 origin/main"
	wantAllowed(t, g, reg, f.main)
	if len(stub.calls) != 1 || stub.calls[0].self || stub.calls[0].tree != other.main {
		t.Errorf("FreshItem saw %+v, want one call, not self, at %s", stub.calls, other.main)
	}
}

func TestGateWorktreeAddNoTrack(t *testing.T) {
	f := newSyncFixture(t)
	s := scratchDir(t)
	g, stub := worktreeGate(f)
	g.BranchPrefixes = []string{"feature/"}
	origin := gittest.Git(t, f.main, "rev-parse", "origin/main")

	first := "git worktree add --no-track -b sto_1 " + s + "/wt1 origin/main"
	for _, row := range []struct{ cmd, cwd string }{
		{first, f.main},
		{"git worktree add -b sto_2 --no-track " + s + "/wt2 origin/main", f.main},
		{"git -C " + f.main + " worktree add --no-track -b sto_3 " + s + "/wt3 origin/main", s},
		{"git worktree add --no-track -b feature/sto_4 " + s + "/wt4 origin/main", f.main},
	} {
		wantAllowed(t, g, row.cmd, row.cwd)
	}
	var ids []string
	for _, c := range stub.calls {
		ids = append(ids, c.id)
		if !c.self || c.tree != f.main || c.existing {
			t.Errorf("WorktreeItem saw %+v, want a new-branch call, self at %s", c, f.main)
		}
	}
	if strings.Join(ids, " ") != "sto_1 sto_2 sto_3 sto_4" {
		t.Errorf("WorktreeItem saw ids %q, want sto_1 sto_2 sto_3 sto_4", ids)
	}

	runGit(t, f.main, first)
	if head := headOf(t, filepath.Join(s, "wt1")); head != origin {
		t.Errorf("wt1 at %s, want origin/main %s", head, origin)
	}
	if head := gittest.Git(t, f.main, "rev-parse", "refs/heads/sto_1"); head != origin {
		t.Errorf("sto_1 at %s, want origin/main %s", head, origin)
	}
	probe := gittest.Command(t, f.main, "config", "--get", "branch.sto_1.merge")
	if out, err := probe.Output(); err == nil {
		t.Errorf("branch.sto_1.merge is %q, want no upstream tracking in the shared config", strings.TrimSpace(string(out)))
	}
}

func TestGateWorktreeAddBranchPrefix(t *testing.T) {
	f := newSyncFixture(t)
	s := scratchDir(t)
	g, stub := worktreeGate(f)
	g.BranchPrefixes = []string{"feature/", "hotfix/", "bad-"}
	origin := gittest.Git(t, f.main, "rev-parse", "origin/main")

	add := "git worktree add -b feature/sto_1 " + s + "/wt1 origin/main"
	wantAllowed(t, g, add, f.main)
	runGit(t, f.main, add)
	if head := gittest.Git(t, f.main, "rev-parse", "refs/heads/feature/sto_1"); head != origin {
		t.Errorf("feature/sto_1 at %s, want origin/main %s", head, origin)
	}
	wantAllowed(t, g, "git -C "+f.main+" worktree add -b hotfix/sto_2 "+s+"/wt2 origin/main", s)
	wantAllowed(t, g, "git worktree add -b sto_3 "+s+"/wt3 origin/main", f.main)
	var ids []string
	for _, c := range stub.calls {
		ids = append(ids, c.id)
	}
	if strings.Join(ids, " ") != "sto_1 sto_2 sto_3" {
		t.Errorf("FreshItem saw ids %q, want the bare item ids sto_1 sto_2 sto_3", ids)
	}

	gittest.Git(t, f.main, "branch", "feature/sto_9")
	for _, row := range []struct{ branch, want string }{
		{"bugfix/sto_4", "bugfix/sto_4 is neither an item id nor a configured [repo] branch_prefixes prefix"},
		{"feature/sto_4x", "feature/sto_4x is the configured prefix feature/ followed by sto_4x, not an item id"},
		{"feature/sto_4/x", "not an item id"},
		{"hotfix/", "followed by , not an item id"},
		{"bad-sto_4", "branch prefix bad- in [repo] branch_prefixes is not a safe ref fragment"},
		{"feature/sto_9", "branch feature/sto_9 already exists"},
	} {
		stub.calls = nil
		cmd := "git worktree add -b " + row.branch + " " + s + "/r origin/main"
		wantRefused(t, g, cmd, f.main, row.want, "-b <prefix><id> for a prefix in [repo] branch_prefixes", "satelle help edit-gate")
		if len(stub.calls) != 0 {
			t.Errorf("%q: FreshItem was asked %+v, want it not asked", cmd, stub.calls)
		}
	}
	wantAbsent(t, filepath.Join(s, "r"))

	none, _ := worktreeGate(f)
	wantRefused(t, none, "git worktree add -b feature/sto_5 "+s+"/r origin/main", f.main, "feature/sto_5 is not an item id (<prefix>_<hex>)")
	wantAllowed(t, none, "git worktree add -b sto_5 "+s+"/r origin/main", f.main)
	wantAbsent(t, filepath.Join(s, "r"))
}

func TestGateWorktreeOtherForms(t *testing.T) {
	f := newSyncFixture(t)
	s := scratchDir(t)
	g, _ := worktreeGate(f)
	gittest.Git(t, f.main, "branch", "sto_9")
	if err := os.Mkdir(filepath.Join(s, "exists"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := strings.NewReplacer("<s>", s, "<main>", f.main)
	for _, row := range []struct{ rest, want string }{
		{"add -b sto_1 <s>/a origin/feature", "the base is origin/feature, not origin/main"},
		{"add -b sto_1 <s>/a", "not origin/main"},
		{"add -b sto_ffffffff <s>/a origin/main", "no item sto_ffffffff"},
		{"add -b sto_9 <s>/a origin/main", "branch sto_9 already exists"},
		{"add -b sto_1 <s>/exists origin/main", "already exists"},
		{"add -b sto_1 <main>/newdir origin/main", "is inside the control repository"},
		{"add --force -b sto_1 <s>/a origin/main", "--force is not allowed"},
		{"add -f -b sto_1 <s>/a origin/main", "-f is not allowed"},
		{"add --detach <s>/a origin/main", "--detach is not allowed"},
		{"add --no-checkout -b sto_1 <s>/a origin/main", "--no-checkout is not allowed"},
		{"add --orphan sto_1 <s>/a", "--orphan is not allowed"},
		{"add -B sto_1 <s>/a origin/main", "-B resets an existing branch"},
		{"add --track -b sto_1 <s>/a origin/main", "--track is not allowed"},
		{"add --no-track=x -b sto_1 <s>/a origin/main", "--no-track=x is not allowed"},
		{"add --no-track --no-track -b sto_1 <s>/a origin/main", "--no-track is not allowed"},
		{"add --no-track --force -b sto_1 <s>/a origin/main", "--force is not allowed"},
		{"add --no-track <s>/a sto_9", "--no-track is allowed only with -b"},
		{"add --no-track -b sto_1 <s>/a origin/feature", "the base is origin/feature, not origin/main"},
		{"add <s>/a origin/main", "origin/main is not an item id"},
		{"add --force <s>/a sto_9", "--force is not allowed"},
		{"add --detach <s>/a sto_9", "--detach is not allowed"},
		{"add -B sto_9 <s>/a", "-B resets an existing branch"},
		{"add <s>/a sto_8", "branch sto_8 does not exist"},
		{"add <s>/a", "no branch: pass -b"},
		{"add <s>/a sto_9 extra", "the argument extra is not allowed"},
		{"add <s>/exists sto_9", "already exists"},
		{"add <main>/newdir sto_9", "is inside the control repository"},
		{"remove x", "git worktree remove is not allowed without a seat"},
		{"prune", "git worktree prune is not allowed without a seat"},
		{"list", "git worktree list is not allowed without a seat"},
		{"move a b", "git worktree move is not allowed without a seat"},
		{"lock x", "git worktree lock is not allowed without a seat"},
	} {
		rest := r.Replace(row.rest)
		wantRefused(t, g, "git worktree "+rest, f.main, row.want, "satelle help edit-gate")
		wantRefused(t, g, "git -C "+f.main+" worktree "+rest, s, row.want, "satelle help edit-gate")
	}
	wantRefused(t, g, "git -c k=v worktree add -b sto_1 "+s+"/a origin/main", f.main, "git options other than -C")
	wantRefused(t, g, "git -c k=v -C "+f.main+" worktree add -b sto_1 "+s+"/a origin/main", s, "git options other than -C")
	if v := g.Bash("cd "+f.main+" && git worktree add -b sto_1 "+s+"/a origin/main", s); v.Allow || v.Reason != CdWriteDenied {
		t.Errorf("cd line: %+v, want the cd rule", v)
	}
	wantRefused(t, g, `git worktree add -b sto_1 "$P" origin/main`, f.main, "fail-closed rule")
	wantAbsent(t, filepath.Join(s, "a"), filepath.Join(f.main, "newdir"))
}

func TestGateWorktreeStrictLiterals(t *testing.T) {
	f := newSyncFixture(t)
	s := scratchDir(t)
	g, stub := worktreeGate(f)
	if err := os.Mkdir(filepath.Join(f.main, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := strings.NewReplacer("<s>", s, "<main>", f.main)
	for _, row := range []struct {
		cmd, want string
		absent    []string
	}{
		{`git -C <main> worktree add -b sto_11 " <s>/ws" origin/main`, "contains whitespace", []string{"<s>/ws", "<main>/ <s>/ws"}},
		{`git -C <main> worktree add -b sto_11 "<s>/ws " origin/main`, "contains whitespace", []string{"<s>/ws"}},
		{"git -C <main> worktree add -b sto_11 '<s>/w\ts' origin/main", "contains whitespace", []string{"<s>/w\ts"}},
		{`git -C "<main> " worktree add -b sto_11 <s>/ws origin/main`, "contains whitespace", []string{"<s>/ws"}},
		{"git -C <main>/sub/.. worktree add -b sto_12 <s>/wt12 origin/main", "has a .. component", []string{"<s>/wt12"}},
		{"git -C <main> worktree add -b sto_13 <s>/x/. origin/main", "names no new directory", []string{"<s>/x"}},
		{"git -C <main> worktree add -b sto_13 <s>/x/.. origin/main", "has a .. component", []string{"<s>/x"}},
		{"git -C <main> worktree add -b sto_13 / origin/main", "names no new directory", nil},
		{"git -C <main> worktree add -b Foo <s>/wf origin/main", "Foo is not an item id", []string{"<s>/wf"}},
		{"git -C <main> worktree add -b sto_xyz <s>/wf origin/main", "sto_xyz is not an item id", []string{"<s>/wf"}},
		{"git -C <main> worktree add -b sto_ <s>/wf origin/main", "sto_ is not an item id", []string{"<s>/wf"}},
		{"git -C <main> worktree add -b -x <s>/wf origin/main", "-x is not an item id", []string{"<s>/wf"}},
	} {
		cmd := r.Replace(row.cmd)
		stub.calls = nil
		wantRefused(t, g, cmd, s, row.want)
		if len(stub.calls) != 0 {
			t.Errorf("%q: FreshItem was asked %+v, want it not asked", cmd, stub.calls)
		}
		for _, a := range row.absent {
			wantAbsent(t, r.Replace(a))
		}
	}
}

func TestGateWorktreeNewPathContained(t *testing.T) {
	f := newSyncFixture(t)
	other := newSyncFixture(t)
	third := newSyncFixture(t)
	s := scratchDir(t)
	g, _ := worktreeGate(f, other.main, third.main)
	mk := func(p string) {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mk(filepath.Join(f.main, "sub"))
	lw := filepath.Join(f.base, "lw")
	gittest.Git(t, f.main, "worktree", "add", "-q", "-b", "lwb", lw)
	mk(filepath.Join(lw, "sub"))
	unrel := filepath.Join(f.base, "unrel")
	gittest.Git(t, f.base, "init", "-q", unrel)
	mk(filepath.Join(unrel, "sub"))
	for _, l := range [][2]string{
		{filepath.Join(f.main, "sub"), filepath.Join(s, "link")},
		{filepath.Join(lw, "sub"), filepath.Join(s, "lwlink")},
		{filepath.Join(unrel, "sub"), filepath.Join(s, "ln")},
	} {
		if err := os.Symlink(l[0], l[1]); err != nil {
			t.Skip("symlinks unavailable:", err)
		}
	}
	r := strings.NewReplacer("<main>", f.main, "<other>", other.main, "<third>", third.main, "<base>", f.base, "<s>", s, "<mainname>", filepath.Base(f.main))
	for _, row := range []struct {
		cmd, cwd, want string
		absent         []string
	}{
		{"git -C <other> worktree add -b sto_4 <main>/newdir origin/main", "<s>", "is inside the control repository", []string{"<main>/newdir"}},
		{"git -C <other> worktree add -b sto_5 <third>/newdir origin/main", "<s>", "is inside the registered checkout " + third.main, []string{"<third>/newdir"}},
		{"git -C <main> worktree add -b sto_6 <base>/lw/new origin/main", "<s>", "is inside the git working tree " + lw, []string{"<base>/lw/new"}},
		{"git -C <main> worktree add -b sto_7 <base>/unrel/x/wt origin/main", "<s>", "is inside the git working tree " + unrel, []string{"<base>/unrel/x"}},
		{"git -C <main> worktree add -b sto_8 <s>/ln/wt origin/main", "<s>", "is inside the git working tree " + unrel, []string{"<base>/unrel/sub/wt"}},
		{"git -C <main> worktree add -b sto_a <s>/link/../newdir origin/main", "<s>", "has a .. component", []string{"<main>/newdir", "<s>/newdir"}},
		{"git -C <main> worktree add -b sto_b <s>/lwlink/../newdir origin/main", "<s>", "has a .. component", []string{"<base>/lw/newdir", "<s>/newdir"}},
		{"git -C <main> worktree add -b sto_c <s>/link/newdir origin/main", "<s>", "is inside the control repository", []string{"<main>/sub/newdir"}},
		{"git -C <main> worktree add -b sto_d <s>/lwlink/newdir origin/main", "<s>", "is inside the git working tree " + lw, []string{"<base>/lw/sub/newdir"}},
		{"git worktree add -b sto_10 ../<mainname>/sub/wt origin/main", "<main>", "has a .. component", []string{"<main>/sub/wt"}},
	} {
		wantRefused(t, g, r.Replace(row.cmd), r.Replace(row.cwd), row.want)
		for _, a := range row.absent {
			wantAbsent(t, r.Replace(a))
		}
	}
	for _, c := range []string{
		"git -C <main> worktree add -b sto_e <base>/fresh origin/main",
		"git -C <main> worktree add -b sto_f <s>/fresh origin/main",
		"git -C <other> worktree add -b sto_e <s>/fresh2 origin/main",
	} {
		wantAllowed(t, g, r.Replace(c), s)
	}
}

func TestGateWorktreeSeatedUnchanged(t *testing.T) {
	f := newSyncFixture(t)
	s := scratchDir(t)
	held, _ := worktreeGate(f)
	held.NoSeats = func() bool { return false }
	unknown := held
	unknown.NoSeats = nil
	for _, g := range []Gate{held, unknown} {
		wantRefusedAsToday(t, g, "git -C "+f.main+" worktree add -b sto_1 "+s+"/wt origin/main", s, f.main)
		wantAllowed(t, g, "git worktree add --force -b x "+s+"/wt2 HEAD", f.main)
		wantAllowed(t, g, "git worktree list", f.main)

		tree := g
		tree.Grant = func(string) Grant { return Grant{Tree: true} }
		wantAllowed(t, tree, "git -C "+f.main+" worktree add --force -B x "+s+"/wt3 HEAD", s)

		attach := g
		attach.Grant = func(string) Grant { return Grant{AttachOnly: true, Item: "sto_1", State: "plan"} }
		if v := attach.Bash("git -C "+f.main+" worktree add -b sto_1 "+s+"/wt origin/main", s); v.Allow || !v.AttachOnly {
			t.Errorf("attachments-only seat: %+v, want an attachments-only refusal", v)
		}
	}
}

func TestPathFormsMatchesJudgePath(t *testing.T) {
	root := newRepo(t)
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "sub"), filepath.Join(d, "sublink")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	forms := pathForms(filepath.Join(d, "sublink") + "/../x")
	for _, want := range []string{filepath.Join(d, "x"), filepath.Join(root, "x")} {
		found := false
		for _, p := range forms {
			found = found || p == want
		}
		if !found {
			t.Errorf("pathForms = %v, want it to hold %s", forms, want)
		}
	}
}

func TestGateWorktreeAloneOnLine(t *testing.T) {
	f := newSyncFixture(t)
	s := scratchDir(t)
	g, stub := worktreeGate(f)
	if err := os.MkdirAll(filepath.Join(f.main, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	add := "git -C " + f.main + " worktree add -b sto_1 " + s + "/wt origin/main"
	const alone = "run git worktree add on a line of its own"
	wantRefused(t, g, "ln -s "+f.main+"/sub "+s+"/lnk && git -C "+f.main+" worktree add -b sto_1 "+s+"/lnk/child origin/main", f.main, "edit to sub blocked", "satelle help edit-gate")
	for _, cmd := range []string{
		add + " && git -C " + s + "/wt config core.hooksPath " + s + "/hooks",
		add + " && git -C " + s + "/wt commit --allow-empty -m x",
		add + " ; git -C " + f.main + " status",
		add + " || git -C " + f.main + " status",
		add + " | cat",
	} {
		wantRefused(t, g, cmd, f.main, alone, "satelle help edit-gate")
	}
	if len(stub.calls) != 0 {
		t.Errorf("FreshItem called %d times for chained lines, want none", len(stub.calls))
	}
	wantAbsent(t, s+"/lnk", s+"/wt", f.main+"/sub/child")
	wantAllowed(t, g, add, f.main)
}

func TestGateWorktreeRecreateExistingBranch(t *testing.T) {
	f := newSyncFixture(t)
	s := scratchDir(t)
	g, stub := worktreeGate(f)
	gittest.Git(t, f.main, "branch", "sto_1")
	gittest.Git(t, f.main, "branch", "sto_5")
	tip := gittest.Git(t, f.main, "rev-parse", "refs/heads/sto_1")

	add := "git worktree add " + s + "/wt sto_1"
	wantAllowed(t, g, add, f.main)
	runGit(t, f.main, add)
	if head := headOf(t, filepath.Join(s, "wt")); head != tip {
		t.Errorf("wt at %s, want sto_1 %s", head, tip)
	}
	if b := gittest.Git(t, filepath.Join(s, "wt"), "symbolic-ref", "--short", "HEAD"); b != "sto_1" {
		t.Errorf("wt on branch %q, want sto_1", b)
	}
	if len(stub.calls) != 1 || stub.calls[0] != (freshCall{id: "sto_1", tree: f.main, self: true, existing: true}) {
		t.Errorf("WorktreeItem saw %+v, want one existing-branch call for sto_1 at %s", stub.calls, f.main)
	}

	stub.calls = nil
	wantAllowed(t, g, "git -C "+f.main+" worktree add "+s+"/wt2 sto_5", s)
	if len(stub.calls) != 1 || !stub.calls[0].existing || stub.calls[0].id != "sto_5" {
		t.Errorf("WorktreeItem saw %+v, want one existing-branch call for sto_5", stub.calls)
	}

	pre, prestub := worktreeGate(f)
	pre.BranchPrefixes = []string{"feature/"}
	gittest.Git(t, f.main, "branch", "feature/sto_2")
	wantAllowed(t, pre, "git worktree add "+s+"/wt3 feature/sto_2", f.main)
	if len(prestub.calls) != 1 || prestub.calls[0].id != "sto_2" || !prestub.calls[0].existing {
		t.Errorf("WorktreeItem saw %+v, want the bare id sto_2", prestub.calls)
	}

	if err := os.Mkdir(filepath.Join(s, "exists"), 0o755); err != nil {
		t.Fatal(err)
	}
	stub.calls = nil
	for _, row := range []struct{ cmd, want string }{
		{"git worktree add " + f.main + "/newdir sto_5", "is inside the control repository"},
		{"git worktree add " + s + "/exists sto_5", "already exists"},
		{`git worktree add "$P" sto_5`, "fail-closed rule"},
		{"git worktree add " + s + "/wt4 sto_5 && git -C " + f.main + " status", "run git worktree add on a line of its own"},
	} {
		wantRefused(t, g, row.cmd, f.main, row.want)
	}
	if len(stub.calls) != 0 {
		t.Errorf("WorktreeItem asked %+v for refused paths, want none", stub.calls)
	}
	wantAbsent(t, filepath.Join(f.main, "newdir"), filepath.Join(s, "wt4"))
}

func TestGateWorktreeRecreateNewBranch(t *testing.T) {
	f := newSyncFixture(t)
	s := scratchDir(t)
	g, stub := worktreeGate(f)
	g.BranchPrefixes = []string{"feature/"}
	origin := gittest.Git(t, f.main, "rev-parse", "origin/main")

	add := "git worktree add -b sto_1 " + s + "/wt origin/main"
	wantAllowed(t, g, add, f.main)
	runGit(t, f.main, add)
	if head := gittest.Git(t, f.main, "rev-parse", "refs/heads/sto_1"); head != origin {
		t.Errorf("sto_1 at %s, want origin/main %s", head, origin)
	}
	wantAllowed(t, g, "git -C "+f.main+" worktree add -b sto_2 "+s+"/wt2 origin/main", s)
	wantAllowed(t, g, "git worktree add -b feature/sto_3 "+s+"/wt3 origin/main", f.main)
	for _, c := range stub.calls {
		if c.existing || c.itemBranch != "" {
			t.Errorf("WorktreeItem saw %+v, want a new-branch call with no item branch", c)
		}
	}

	gittest.Git(t, f.main, "branch", "feature/sto_4")
	stub.calls = nil
	wantAllowed(t, g, "git worktree add -b sto_4 "+s+"/wt4 origin/main", f.main)
	if len(stub.calls) != 1 || stub.calls[0].itemBranch != "feature/sto_4" {
		t.Errorf("WorktreeItem saw %+v, want ItemBranch feature/sto_4", stub.calls)
	}
}
