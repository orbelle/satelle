//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

func newGitRepo(t *testing.T, dir string) string {
	t.Helper()
	gittest.Git(t, filepath.Dir(dir), "init", "-q", dir)
	gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	return dir
}

func brokenGitFile(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, ".git"), "gitdir: "+filepath.Join(dir, "pruned", "worktrees", "x")+"\n")
	return dir
}

func unreadableGitDir(t *testing.T, dir string) string {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads a mode 000 directory")
	}
	dot := filepath.Join(dir, ".git")
	if err := os.MkdirAll(dot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dot, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dot, 0o755) })
	return dir
}

func TestRecordedWorkTree(t *testing.T) {
	base := canonical(t.TempDir())
	repo := newGitRepo(t, filepath.Join(base, "repo"))
	other := newGitRepo(t, filepath.Join(base, "other"))
	linked := filepath.Join(base, "linked")
	gittest.Git(t, repo, "worktree", "add", "-q", "-b", "lb", linked)
	plain := filepath.Join(base, "plain")
	inside := filepath.Join(repo, "sub")
	for _, d := range []string{plain, inside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(base, "via")
	if err := os.Symlink(base, link); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(base, "file")
	writeFile(t, file, "x")
	broken := brokenGitFile(t, filepath.Join(base, "broken"))

	type outcome int
	const (
		absent outcome = iota
		present
		unknown
	)
	check := func(name, p string, want outcome, why ...string) {
		t.Helper()
		got, err := recordedWorkTree(p)
		switch {
		case want == absent && (got || err != nil):
			t.Errorf("%s: (%v, %v), want absent", name, got, err)
		case want == present && (!got || err != nil):
			t.Errorf("%s: (%v, %v), want present", name, got, err)
		case want == unknown && (got || err == nil):
			t.Errorf("%s: (%v, %v), want unknown", name, got, err)
		}
		for _, w := range why {
			if err == nil || !strings.Contains(err.Error(), w) {
				t.Errorf("%s: error %v lacks %q", name, err, w)
			}
		}
	}
	check("missing", filepath.Join(base, "missing"), absent)
	check("plain dir outside any repository", plain, absent)
	check("plain dir inside another tree", inside, absent)
	check("main checkout", repo, present)
	check("linked worktree", linked, present)
	check("symlinked parent", filepath.Join(link, "linked"), present)
	check("broken gitdir", broken, unknown, "git cannot read the work tree at "+broken)
	check("regular file", file, unknown, "is not a directory")

	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	check("linked worktree under GIT_DIR", linked, present)
	check("missing under GIT_DIR", filepath.Join(base, "missing"), absent)

	t.Run("unreadable .git", func(t *testing.T) {
		check("unreadable .git", unreadableGitDir(t, filepath.Join(base, "unread")), unknown)
	})
}
