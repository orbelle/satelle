//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

const (
	releaseWithFilter = "title = \"Release\"\n[filter]\nkind = \"story\"\n"
	releaseBare       = "title = \"Release\"\n"
)

func queueWorktreeRepo(t *testing.T) (main, wt, runtime string) {
	t.Helper()
	main = isolate(t)
	must(t, "init")
	releaseFile := filepath.Join(".satelle", "queues", "release.toml")
	writeFile(t, filepath.Join(main, releaseFile), releaseWithFilter)
	gittest.Git(t, main, "add", ".satelle")
	gittest.Git(t, main, "commit", "-qm", "queue")
	wt = filepath.Join(filepath.Dir(main), filepath.Base(main)+"-linked-wt")
	gittest.Git(t, main, "worktree", "add", "-q", wt, "-b", "wt")
	writeFile(t, filepath.Join(wt, releaseFile), releaseBare)
	gittest.Git(t, wt, "commit", "-qam", "queue without filter")
	r, err := findOwnRepo(main)
	if err != nil {
		t.Fatal(err)
	}
	return main, wt, r.Runtime
}

func inheritMainGitEnv(t *testing.T, main string) {
	t.Helper()
	t.Setenv("GIT_DIR", filepath.Join(main, ".git"))
	t.Setenv("GIT_WORK_TREE", main)
}

func clearGitEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_DIR", "")
	t.Setenv("GIT_WORK_TREE", "")
	os.Unsetenv("GIT_DIR")
	os.Unsetenv("GIT_WORK_TREE")
}

func chainEvents(t *testing.T, runtime string) []ledger.Event {
	t.Helper()
	led, err := ledger.Open(runtime)
	if err != nil {
		t.Fatal(err)
	}
	events, err := led.Read("que_release")
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func assertSplitResolve(t *testing.T, main, wt, runtime string) {
	t.Helper()
	r, err := resolveRepo(wt, os.Environ(), true)
	if err != nil {
		t.Fatal(err)
	}
	if r.Tree != main || r.DataDir != filepath.Join(wt, ".satelle") || r.Runtime != runtime {
		t.Fatalf("resolve under the inherited env: tree %s data %s runtime %s, want tree %s with the worktree's data and runtime %s", r.Tree, r.DataDir, r.Runtime, main, runtime)
	}
}

func TestQueueMirrorWorktreeInheritedGitEnv(t *testing.T) {
	main, wt, runtime := queueWorktreeRepo(t)
	must(t, "queue", "show", "release")
	n := len(chainEvents(t, runtime))
	if n != 1 {
		t.Fatalf("main checkout wrote %d events, want the genesis", n)
	}
	t.Chdir(wt)
	inheritMainGitEnv(t, main)
	assertSplitResolve(t, main, wt, runtime)
	for range 3 {
		for _, args := range [][]string{{"queue", "show", "release"}, {"story", "list"}} {
			must(t, args...)
			if got := len(chainEvents(t, runtime)); got != n {
				t.Fatalf("satelle %v in the story worktree: chain %d events, want %d", args, got, n)
			}
		}
		createID(t, "story", "create", "--title", "s")
		if got := len(chainEvents(t, runtime)); got != n {
			t.Fatalf("story create in the story worktree: chain %d events, want %d", got, n)
		}
	}
}

func TestQueueMirrorForkedChainConverges(t *testing.T) {
	main, wt, runtime := queueWorktreeRepo(t)
	mainFile := filepath.Join(main, ".satelle", "queues", "release.toml")
	must(t, "queue", "show", "release")
	writeFile(t, mainFile, releaseBare)
	must(t, "queue", "show", "release")
	writeFile(t, mainFile, releaseWithFilter)
	n := len(chainEvents(t, runtime))
	if n != 2 {
		t.Fatalf("fixture chain %d events, want the genesis and one update", n)
	}
	if q, err := item.Fold(chainEvents(t, runtime)); err != nil || q.Inputs != nil {
		t.Fatalf("fixture chain inputs %+v %v, want none recorded", q.Inputs, err)
	}
	inheritMainGitEnv(t, main)
	assertSplitResolve(t, main, wt, runtime)
	for range 3 {
		t.Chdir(wt)
		inheritMainGitEnv(t, main)
		must(t, "queue", "show", "release")
		createID(t, "story", "create", "--title", "w")
		t.Chdir(main)
		clearGitEnv(t)
		must(t, "queue", "show", "release")
		createID(t, "story", "create", "--title", "m")
	}
	events := chainEvents(t, runtime)
	if len(events) != n+1 {
		t.Fatalf("chain %d events, want %d: one update carrying the main checkout's settings", len(events), n+1)
	}
	e := events[n]
	var p struct{ Cause string }
	if e.Kind != item.KindUpdated || e.Actor != "satelle" || e.Decode(&p) != nil || p.Cause != "queue file .satelle/queues/release.toml" {
		t.Fatalf("new event %s by %q cause %q, want the queue file's item.updated", e.Kind, e.Actor, p.Cause)
	}
	q, err := item.Fold(events)
	if err != nil || q.Inputs == nil || *q.Inputs != (item.Selection{Kind: "story"}) {
		t.Fatalf("chain inputs %+v %v, want the main checkout's filter", q.Inputs, err)
	}
}
