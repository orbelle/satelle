//go:build unix

package kernel

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

func gitQueueTree(t *testing.T) (base, main string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	base = filepath.Join(t.TempDir(), "satelle repo")
	main = filepath.Join(base, "main tree")
	root := filepath.Join(main, ".satelle")
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "satelle.toml"), "[workflows]\ndefault = \"default\"\n")
	write(t, filepath.Join(root, "workflows", "default.toml"), `name = "default"
[states.backlog]
start = true
[states.done]
terminal = true
[[transition]]
from = ["backlog"]
to = "done"
`)
	queueFile(t, root, "release", "title = \"Release A\"\n[filter]\nkind = \"story\"\n")
	gittest.Git(t, main, "init", "-q", "-b", "main")
	gittest.Git(t, main, "add", ".satelle/satelle.toml", ".satelle/workflows", ".satelle/queues")
	gittest.Git(t, main, "commit", "-qm", "base")
	return base, main
}

func worktreeQueueRepo(t *testing.T) (main, wt string) {
	t.Helper()
	base, main := gitQueueTree(t)
	wt = filepath.Join(base, "linked wt")
	gittest.Git(t, main, "worktree", "add", "-q", wt, "-b", "wt")
	return main, wt
}

func openAt(t *testing.T, main, dir string) *Kernel {
	t.Helper()
	k, err := Open(Options{Root: filepath.Join(dir, ".satelle"), Runtime: filepath.Join(main, ".satelle", "runtime"), Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	return k
}

func releaseFile(dir string) string { return filepath.Join(dir, ".satelle", QueuesDir, "release.toml") }

func lastMirror(t *testing.T, k *Kernel, id string) {
	t.Helper()
	events, err := k.Ledger.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	e := events[len(events)-1]
	var p struct{ Cause string }
	if e.Kind != item.KindUpdated || e.Actor != "satelle" || e.Decode(&p) != nil || p.Cause != "queue file .satelle/queues/release.toml" {
		t.Fatalf("last event %s by %q cause %q, want the file's item.updated", e.Kind, e.Actor, p.Cause)
	}
}

func TestQueueFileMirrorSkipsLinkedWorktree(t *testing.T) {
	main, wt := worktreeQueueRepo(t)
	mk := openAt(t, main, main)
	task := mustCreate(t, mk, item.Fields{Kind: ptr("task"), Title: ptr("release")})
	before := chainLen(t, mk, "que_release")
	if before != 1 {
		t.Fatalf("main checkout wrote %d events, want the genesis", before)
	}
	mk.Close()

	wroot := filepath.Join(wt, ".satelle")
	queueFile(t, wroot, "release", "title = \"Release B\"\n[filter]\nstatus = \"done\"\n[trigger]\ntask = \""+task.ID+"\"\n")
	queueFile(t, wroot, "fresh", "title = \"Fresh\"\n[filter]\nkind = \"story\"\n")
	wk := openAt(t, main, wt)
	if !wk.linkedTree {
		t.Fatal("the linked worktree reads as the main checkout")
	}
	if n := chainLen(t, wk, "que_release"); n != before {
		t.Fatalf("linked worktree open: chain %d events, want %d", n, before)
	}
	if wrote, err := wk.Remirror("que_release"); wrote || err != nil {
		t.Fatalf("remirror in a linked worktree: wrote %v, %v", wrote, err)
	}
	if n := chainLen(t, wk, "que_release"); n != before {
		t.Fatalf("linked worktree remirror: chain %d events, want %d", n, before)
	}
	s := mustCreate(t, wk, item.Fields{Kind: ptr("story"), Title: ptr("s")})
	if n := chainLen(t, wk, "que_release"); n != before {
		t.Fatalf("linked worktree write: chain %d events, want %d", n, before)
	}
	if n := chainLen(t, wk, "que_fresh"); n != 0 {
		t.Fatalf("linked worktree wrote %d genesis events for que_fresh", n)
	}
	if _, err := wk.Enqueue("fresh", []string{s.ID}, "", "me"); err == nil || !strings.Contains(err.Error(), "main checkout") {
		t.Fatalf("enqueue on a chainless queue in a linked worktree: %v", err)
	}
	wk.Close()

	queueFile(t, filepath.Join(main, ".satelle"), "release", "title = \"Release C\"\n[filter]\nkind = \"story\"\nstatus = \"backlog\"\n[trigger]\ntask = \""+task.ID+"\"\nmin_size = 2\n")
	mk = openAt(t, main, main)
	if mk.linkedTree {
		t.Fatal("the main checkout reads as a linked worktree")
	}
	if n := chainLen(t, mk, "que_release"); n != before+1 {
		t.Fatalf("main checkout edit: chain %d events, want %d", n, before+1)
	}
	lastMirror(t, mk, "que_release")
	assertChainIsFile(t, mk, "que_release", releaseFile(main))
	mk.Close()
	mk = openAt(t, main, main)
	if n := chainLen(t, mk, "que_release"); n != before+1 {
		t.Fatalf("main checkout reopen: chain %d events, want %d", n, before+1)
	}
}

func TestQueueFileMirrorInPlainRepo(t *testing.T) {
	_, main := gitQueueTree(t)
	k := openAt(t, main, main)
	if k.linkedTree {
		t.Fatal("a repo with no worktree reads as linked")
	}
	if n := chainLen(t, k, "que_release"); n != 1 {
		t.Fatalf("genesis: %d events", n)
	}
	assertChainIsFile(t, k, "que_release", releaseFile(main))
	k.Close()
	queueFile(t, filepath.Join(main, ".satelle"), "release", "title = \"Release 2\"\n[filter]\nstatus = \"done\"\n")
	k = openAt(t, main, main)
	if n := chainLen(t, k, "que_release"); n != 2 {
		t.Fatalf("edit: %d events, want 2", n)
	}
	lastMirror(t, k, "que_release")
	assertChainIsFile(t, k, "que_release", releaseFile(main))
	k.Close()
	k = openAt(t, main, main)
	if n := chainLen(t, k, "que_release"); n != 2 {
		t.Fatalf("unchanged file: %d events, want 2", n)
	}
}

func TestQueueRepoFilterLinkedWorktree(t *testing.T) {
	main, wt := worktreeQueueRepo(t)
	mk := openAt(t, main, main)
	before := chainLen(t, mk, "que_release")
	if before != 1 {
		t.Fatalf("main checkout wrote %d events, want the genesis", before)
	}
	mk.Close()

	wroot := filepath.Join(wt, ".satelle")
	writeTwoRepos(t, wroot)
	queueFile(t, wroot, "release", "title = \"Release A\"\n[filter]\nkind = \"story\"\nrepo = \"satelle-server\"\n")
	wk := openAt(t, main, wt)
	if n := chainLen(t, wk, "que_release"); n != before {
		t.Fatalf("linked worktree open: chain %d events, want %d", n, before)
	}
	if wrote, err := wk.Remirror("que_release"); wrote || err != nil {
		t.Fatalf("remirror in a linked worktree: wrote %v, %v", wrote, err)
	}
	srv := repoStory(t, wk, "server", "satelle-server")
	repoStory(t, wk, "self", "")
	_, _, ms, err := wk.QueueMembers("release")
	if err != nil {
		t.Fatal(err)
	}
	if len(ms.Members) != 1 || ms.Members[0] != srv.ID {
		t.Fatalf("worktree members %v, want [%s]", ms.Members, srv.ID)
	}
	if n := chainLen(t, wk, "que_release"); n != before {
		t.Fatalf("linked worktree writes: chain %d events, want %d", n, before)
	}
	wk.Close()

	mroot := filepath.Join(main, ".satelle")
	writeTwoRepos(t, mroot)
	queueFile(t, mroot, "release", "title = \"Release A\"\n[filter]\nkind = \"story\"\nrepo = \"satelle-server\"\n")
	mk = openAt(t, main, main)
	if n := chainLen(t, mk, "que_release"); n != before+1 {
		t.Fatalf("main checkout edit: chain %d events, want %d", n, before+1)
	}
	lastMirror(t, mk, "que_release")
	assertChainIsFile(t, mk, "que_release", releaseFile(main))
	q, err := mk.Get("que_release")
	if err != nil || q.Inputs == nil || q.Inputs.Repo != "satelle-server" {
		t.Fatalf("chain inputs %+v %v", q.Inputs, err)
	}
}

func TestQueueMirrorWorktreeConfigUnderMainDir(t *testing.T) {
	main, wt := worktreeQueueRepo(t)
	mk := openAt(t, main, main)
	before := chainLen(t, mk, "que_release")
	mk.Close()
	queueFile(t, filepath.Join(wt, ".satelle"), "release", "title = \"Release A\"\n")
	runtime := filepath.Join(main, ".satelle", "runtime")
	check := func(t *testing.T, k *Kernel) {
		t.Helper()
		if !k.linkedTree {
			t.Fatal("a kernel reading the worktree's queue files reads as the main checkout")
		}
		if wrote, err := k.Remirror("que_release"); wrote || err != nil {
			t.Fatalf("remirror: wrote %v, %v", wrote, err)
		}
		mustCreate(t, k, item.Fields{Kind: ptr("story"), Title: ptr("s")})
		if n := chainLen(t, k, "que_release"); n != before {
			t.Fatalf("chain %d events, want %d", n, before)
		}
	}
	t.Run("worktree config under the main tree", func(t *testing.T) {
		k, err := Open(Options{Root: filepath.Join(wt, ".satelle"), Runtime: runtime, Dir: main})
		if err != nil {
			t.Fatal(err)
		}
		defer k.Close()
		check(t, k)
	})
	t.Run("inherited git env naming the main repository", func(t *testing.T) {
		t.Setenv("GIT_DIR", filepath.Join(main, ".git"))
		t.Setenv("GIT_WORK_TREE", main)
		k, err := Open(Options{Root: filepath.Join(wt, ".satelle"), Runtime: runtime, Dir: wt})
		if err != nil {
			t.Fatal(err)
		}
		defer k.Close()
		check(t, k)
	})
}

func TestQueueMirrorMainCheckoutInheritedGitEnv(t *testing.T) {
	_, main := gitQueueTree(t)
	openAt(t, main, main).Close()
	queueFile(t, filepath.Join(main, ".satelle"), "release", "title = \"Release A\"\n[filter]\nkind = \"story\"\nstatus = \"approved\"\n")
	t.Setenv("GIT_DIR", filepath.Join(main, ".git"))
	t.Setenv("GIT_WORK_TREE", main)
	k := openAt(t, main, main)
	if k.linkedTree {
		t.Fatal("the main checkout under a git env naming itself reads as linked")
	}
	if n := chainLen(t, k, "que_release"); n != 2 {
		t.Fatalf("chain %d events, want the genesis and one update", n)
	}
	lastMirror(t, k, "que_release")
	q, err := k.Get("que_release")
	if err != nil || q.Inputs == nil || q.Inputs.Kind != "story" || q.Inputs.Status != "approved" {
		t.Fatalf("chain inputs %+v %v, want the file's kind and status", q.Inputs, err)
	}
	k.Close()
	k = openAt(t, main, main)
	if n := chainLen(t, k, "que_release"); n != 2 {
		t.Fatalf("reopen: chain %d events, want 2", n)
	}
}

func TestQueueMirrorMainCheckoutIdempotent(t *testing.T) {
	_, main := gitQueueTree(t)
	openAt(t, main, main).Close()
	rounds := func(want int) {
		t.Helper()
		for range 3 {
			k := openAt(t, main, main)
			for range 2 {
				if wrote, err := k.Remirror("que_release"); wrote || err != nil {
					t.Fatalf("remirror on an unchanged file: wrote %v, %v", wrote, err)
				}
			}
			mustCreate(t, k, item.Fields{Kind: ptr("story"), Title: ptr("s")})
			if n := chainLen(t, k, "que_release"); n != want {
				t.Fatalf("chain %d events, want %d", n, want)
			}
			k.Close()
		}
	}
	rounds(1)
	queueFile(t, filepath.Join(main, ".satelle"), "release", "title = \"Release A\"\n[filter]\nkind = \"story\"\nstatus = \"done\"\n")
	k := openAt(t, main, main)
	if n := chainLen(t, k, "que_release"); n != 2 {
		t.Fatalf("edit: chain %d events, want 2", n)
	}
	lastMirror(t, k, "que_release")
	k.Close()
	rounds(2)
}

func plainQueueTree(t *testing.T) (root, dir string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "tree")
	root = filepath.Join(dir, ".satelle")
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "satelle.toml"), "[workflows]\ndefault = \"default\"\n")
	write(t, filepath.Join(root, "workflows", "default.toml"), `name = "default"
[states.backlog]
start = true
[states.done]
terminal = true
[[transition]]
from = ["backlog"]
to = "done"
`)
	queueFile(t, root, "release", "title = \"Release A\"\n[filter]\nkind = \"story\"\n")
	return root, dir
}

func TestQueueMirrorUnreadableCheckoutWritesNothing(t *testing.T) {
	unread := func(t *testing.T, root, dir string, want int) {
		t.Helper()
		if !checkoutLinked(dir) {
			t.Fatal("a checkout whose kind cannot be read reads as the main checkout")
		}
		if k, err := Open(Options{Root: root, Runtime: filepath.Join(root, "runtime"), Dir: dir}); err == nil {
			defer k.Close()
			if !k.linkedTree {
				t.Fatal("a kernel at a checkout whose kind cannot be read reads as the main checkout")
			}
			if wrote, err := k.Remirror("que_release"); wrote || err != nil {
				t.Fatalf("remirror: wrote %v, %v", wrote, err)
			}
		}
		led, err := ledger.Open(filepath.Join(root, "runtime"))
		if err != nil {
			t.Fatal(err)
		}
		events, err := led.Read("que_release")
		if err != nil {
			t.Fatal(err)
		}
		if len(events) != want {
			t.Fatalf("chain %d events, want %d", len(events), want)
		}
	}
	t.Run("broken gitfile", func(t *testing.T) {
		root, dir := plainQueueTree(t)
		write(t, filepath.Join(dir, ".git"), "gitdir: "+filepath.Join(t.TempDir(), "missing")+"\n")
		unread(t, root, dir, 0)
	})
	t.Run("broken gitfile under an inherited git env naming another repository", func(t *testing.T) {
		_, other := gitQueueTree(t)
		root, dir := plainQueueTree(t)
		write(t, filepath.Join(dir, ".git"), "gitdir: "+filepath.Join(t.TempDir(), "missing")+"\n")
		t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
		t.Setenv("GIT_WORK_TREE", other)
		unread(t, root, dir, 0)
	})
	t.Run("git not on PATH", func(t *testing.T) {
		_, main := gitQueueTree(t)
		root := filepath.Join(main, ".satelle")
		openAt(t, main, main).Close()
		queueFile(t, root, "release", "title = \"Release A\"\n")
		t.Setenv("PATH", t.TempDir())
		unread(t, root, main, 1)
	})
	t.Run("plain directory still mirrors", func(t *testing.T) {
		root, dir := plainQueueTree(t)
		if checkoutLinked(dir) {
			t.Fatal("a directory outside any checkout reads as linked")
		}
		k, err := Open(Options{Root: root, Runtime: filepath.Join(root, "runtime"), Dir: dir})
		if err != nil {
			t.Fatal(err)
		}
		defer k.Close()
		if k.linkedTree {
			t.Fatal("a kernel outside any checkout reads as linked")
		}
		if n := chainLen(t, k, "que_release"); n != 1 {
			t.Fatalf("chain %d events, want the genesis", n)
		}
	})
}

func TestQueueMirrorRecordsFilterKeys(t *testing.T) {
	_, main := gitQueueTree(t)
	inputs := func(k *Kernel) map[string]string {
		t.Helper()
		events, err := k.Ledger.Read("que_release")
		if err != nil {
			t.Fatal(err)
		}
		var p struct{ Inputs map[string]string }
		if err := events[len(events)-1].Decode(&p); err != nil {
			t.Fatal(err)
		}
		return p.Inputs
	}
	k := openAt(t, main, main)
	if in := inputs(k); len(in) != 1 || in["kind"] != "story" {
		t.Fatalf("genesis inputs %v, want the filter's kind", in)
	}
	k.Close()
	queueFile(t, filepath.Join(main, ".satelle"), "release", "title = \"Release A\"\n[filter]\nkind = \"story\"\nstatus = \"backlog\"\n")
	k = openAt(t, main, main)
	lastMirror(t, k, "que_release")
	if in := inputs(k); len(in) != 2 || in["kind"] != "story" || in["status"] != "backlog" {
		t.Fatalf("update inputs %v, want the filter's kind and status", in)
	}
}
