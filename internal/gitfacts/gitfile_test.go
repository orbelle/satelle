package gitfacts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

func TestGitdirLineRefusesIrregularAndExtraLines(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good")
	if err := os.WriteFile(good, []byte("gitdir: sub/x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, ok := GitdirLine(good, dir, "gitdir: "); !ok || got != filepath.Join(dir, "sub", "x") {
		t.Fatalf("GitdirLine = %q, %v", got, ok)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(dir, "extra")
	if err := os.WriteFile(extra, []byte("gitdir: a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]string{"symlink": link, "directory": dir, "extra line": extra} {
		if got, ok := GitdirLine(p, dir, "gitdir: "); ok {
			t.Errorf("%s: GitdirLine = %q, want refused", name, got)
		}
	}
}

func TestLinkedCommonDir(t *testing.T) {
	repo := t.TempDir()
	gittest.Git(t, repo, "init", "-q")
	gittest.Git(t, repo, "commit", "-q", "--allow-empty", "-m", "one")
	wt := filepath.Join(t.TempDir(), "wt")
	gittest.Git(t, repo, "worktree", "add", "-q", wt)
	tree, err := filepath.EvalSymlinks(wt)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := LinkedCommonDir(tree)
	if !ok {
		t.Fatal("a linked worktree is not recognised")
	}
	want, err := filepath.EvalSymlinks(strings.TrimSpace(gittest.Git(t, wt, "rev-parse", "--path-format=absolute", "--git-common-dir")))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("LinkedCommonDir = %q, git says %q", got, want)
	}
	main, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := LinkedCommonDir(main); ok {
		t.Errorf("a plain repository is read as a linked worktree of %q", c)
	}
}
