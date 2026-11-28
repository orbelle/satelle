package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
)

func TestResolveRepoInATargetCheck(t *testing.T) {
	isolate(t)
	ctl, wt, elsewhere := t.TempDir(), t.TempDir(), t.TempDir()
	for _, d := range []string{filepath.Join(ctl, config.DefaultDataDir), filepath.Join(elsewhere, config.DefaultDataDir), filepath.Join(wt, "pkg")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	both := []string{config.WorktreeEnv + "=" + wt, config.ProjectDirEnv + "=" + ctl}
	view := map[string]string{}
	dataDir := func(t *testing.T, start string, environ []string) string {
		t.Helper()
		r, err := resolveRepo(start, environ, true)
		if err != nil {
			t.Fatal(err)
		}
		view[start] = r.view
		return canonical(r.DataDir)
	}
	want := canonical(filepath.Join(ctl, config.DefaultDataDir))
	if got := dataDir(t, filepath.Join(wt, "pkg"), both); got != want {
		t.Errorf("inside the worktree: %s, want %s", got, want)
	}
	if err := os.Mkdir(filepath.Join(wt, config.DefaultDataDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := dataDir(t, wt, both); got != want {
		t.Errorf("inside a worktree with its own .satelle: %s, want %s", got, want)
	}
	if view[wt] != readOnlyAtTarget || view[filepath.Join(wt, "pkg")] != readOnlyAtTarget {
		t.Errorf("a check in the worktree opens the control repository as %q, want the read-only view", view)
	}
	own := canonical(filepath.Join(elsewhere, config.DefaultDataDir))
	if got := dataDir(t, elsewhere, both); got != own {
		t.Errorf("outside the worktree: %s, want %s", got, own)
	}
	if view[elsewhere] != "" {
		t.Errorf("outside the worktree the repository is read-only: %q", view[elsewhere])
	}
	if got := dataDir(t, wt, both[:1]); got != canonical(filepath.Join(wt, config.DefaultDataDir)) {
		t.Errorf("with only the worktree named: %s", got)
	}
	if got := dataDir(t, wt, both[1:]); got != canonical(filepath.Join(wt, config.DefaultDataDir)) {
		t.Errorf("with only the project dir named: %s", got)
	}
	bare := []string{config.WorktreeEnv + "=" + wt, config.ProjectDirEnv + "=" + t.TempDir()}
	if _, err := resolveRepo(wt, bare, true); !errors.Is(err, errNotInitialised) {
		t.Errorf("a project dir with no .satelle: %v", err)
	}
}
