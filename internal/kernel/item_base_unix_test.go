//go:build !windows

package kernel

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/cache"
	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/item"
)

func storyFields(repo string) item.Fields {
	f := item.Fields{Kind: ptr("story"), Title: ptr("t")}
	if repo != "" {
		f.Repo = ptr(repo)
	}
	return f
}

func itemCount(t *testing.T, k *Kernel) int {
	t.Helper()
	all, err := k.List(cache.Query{})
	if err != nil {
		t.Fatal(err)
	}
	return len(all)
}

func wantForeignBase(t *testing.T, err error, target, commit string) {
	t.Helper()
	var fb *ForeignBaseError
	if !errors.As(err, &fb) {
		t.Fatalf("err = %v, want a ForeignBaseError", err)
	}
	if fb.Target != target || fb.Commit != commit {
		t.Fatalf("refusal names %s %s, want %s %s", fb.Target, fb.Commit, target, commit)
	}
	if msg := err.Error(); !strings.Contains(msg, "repository "+target+" ") || !strings.Contains(msg, commit) {
		t.Fatalf("message %q does not name repository %s and commit %s", msg, target, commit)
	}
}

func TestACreatedStoryRecordsItsTargetsPublishedHead(t *testing.T) {
	f := targetFixture(t, true)
	ctlHead := commitFile(t, f.ctl, "ctl/b.go", "package ctl\n")
	pushHead(t, f.ctl)
	k, _ := f.open(t)
	it, err := k.Create(storyFields("web"), "ada")
	if err != nil {
		t.Fatal(err)
	}
	if want := revParse(t, f.tgt, "HEAD"); it.Base != want || it.Base == ctlHead {
		t.Fatalf("base %s, want the target's HEAD %s (control HEAD is %s)", it.Base, want, ctlHead)
	}
}

func TestACreatedStoryFromAnotherDirectoryTakesItsBaseFromTheTarget(t *testing.T) {
	f := targetFixture(t, true)
	first, _ := f.open(t)
	first.Close()
	w := filepath.Join(t.TempDir(), "elsewhere")
	gittest.Git(t, f.ctl, "worktree", "add", "-q", "-b", "scratch", w, "main")
	local := commitFile(t, w, "scratch/a.go", "package scratch\n")
	k, err := Open(Options{Root: filepath.Join(f.ctl, ".satelle"), Dir: w})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })

	it, err := k.Create(storyFields("web"), "ada")
	if err != nil {
		t.Fatal(err)
	}
	if want := revParse(t, f.tgt, "HEAD"); it.Base != want {
		t.Fatalf("base %s, want the target's published HEAD %s", it.Base, want)
	}

	n := itemCount(t, k)
	_, err = k.Create(storyFields(""), "ada")
	wantForeignBase(t, err, "self", local)
	if got := itemCount(t, k); got != n {
		t.Fatalf("a refused create wrote an item: %d items, want %d", got, n)
	}
}

func TestAStoryOnAnUnpublishedTargetCommitIsRefused(t *testing.T) {
	f := targetFixture(t, true)
	k, _ := f.open(t)
	local := commitFile(t, f.tgt, "web/b.go", "package web\n")
	n := itemCount(t, k)
	_, err := k.Create(storyFields("web"), "ada")
	wantForeignBase(t, err, "web", local)
	if got := itemCount(t, k); got != n {
		t.Fatalf("a refused create wrote an item: %d items, want %d", got, n)
	}
}

func TestReTargetingToAnUnpublishedCommitIsRefused(t *testing.T) {
	f := targetFixture(t, true)
	k, _ := f.open(t)
	it, err := k.Create(storyFields(""), "ada")
	if err != nil {
		t.Fatal(err)
	}
	if want := revParse(t, f.ctl, "HEAD"); it.Base != want {
		t.Fatalf("base %s, want the control's published HEAD %s", it.Base, want)
	}
	local := commitFile(t, f.tgt, "web/b.go", "package web\n")
	_, err = k.Update(it.ID, item.Fields{Repo: ptr("web")}, "ada")
	wantForeignBase(t, err, "web", local)
	got, err := k.Get(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Repo != it.Repo || got.Base != it.Base {
		t.Fatalf("a refused re-target changed the item: repo %q base %s, want %q %s", got.Repo, got.Base, it.Repo, it.Base)
	}
}

func TestAnUntrackedCheckoutStillRecordsItsHead(t *testing.T) {
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	head := commitFile(t, dir, "README", "r\n")
	k, _ := acKernel(t, dir)
	it, err := k.Create(storyFields(""), "ada")
	if err != nil {
		t.Fatal(err)
	}
	if it.Base != head {
		t.Fatalf("base %s, want HEAD %s of a checkout with no origin refs", it.Base, head)
	}
}

type uncheckableGit struct{ Git }

func TestAHeadThatCannotBeCheckedIsRefused(t *testing.T) {
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	commitFile(t, dir, "README", "r\n")
	k, _ := acKernel(t, dir)
	k.Git = uncheckableGit{fakeGit{}}
	before := itemCount(t, k)
	_, err := k.Create(storyFields(""), "ada")
	if err == nil || !strings.Contains(err.Error(), "self") || !strings.Contains(err.Error(), "abc123") {
		t.Fatalf("err = %v, want a refusal naming self and abc123", err)
	}
	if n := itemCount(t, k); n != before {
		t.Fatalf("a refused create wrote an item: %d items, want %d", n, before)
	}
}
