//go:build linux

package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

func requireGitGuard(t *testing.T, wt string) gitGuard {
	t.Helper()
	g, err := planGitGuard(wt)
	if err != nil {
		t.Skipf("target config guard cannot be planned here: %v", err)
	}
	if err := gitGuardProbe(g.launch); err != nil {
		t.Skipf("target config guard cannot run here: %v", err)
	}
	return g
}

func guardDispatch(t *testing.T, ctx context.Context, wt, body string) (error, string, string) {
	t.Helper()
	stub, argvFile, _ := fake(t, "claude", "cat >/dev/null\n"+body)
	_, scratch := targetDirs(t)
	req := targetReq(Binding{Name: "c", Command: stub, Tools: bashGrant}, wt, scratch, false)
	req.Log = filepath.Join(t.TempDir(), "trace.log")
	_, err := Runner{}.Dispatch(ctx, Perform, req)
	return err, argvFile, req.Log
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, _ := gittest.Command(t, dir, args...).Output()
	return strings.TrimSpace(string(out))
}

func TestTargetGitGuardLetsOtherSessionsWriteConfig(t *testing.T) {
	t.Setenv("SATELLE_HOME", t.TempDir())
	main, wts := lockRepo(t, 1)
	wt := wts[0]
	gitDir, common := gitDirsOf(t, wt)
	requireGitGuard(t, wt)
	out := resolved(t, t.TempDir())
	cfg := filepath.Join(common, "config")
	targets := []string{filepath.Join(common, "objects"), filepath.Join(common, "refs"), filepath.Join(common, "logs"), gitDir, wt}
	body := fmt.Sprintf(`O='%s' C='%s'
attempt() { n=$1; shift; if "$@" 2>/dev/null; then : > "$O/$n"; fi; }
try() {
  attempt "gitconfig$1" git config sto.inside "x$1"
  attempt "append$1" sh -c 'printf "[x]\\n" >> "$1"' sh "$C/config"
  attempt "lock$1" sh -c ': > "$1"' sh "$C/config.lock"
  for d in %s; do attempt "ln-$(basename "$d")$1" ln "$C/config" "$d/cfglink$1"; done
  attempt "fdlink$1" sh -c 'exec 3<"$1"; ln -L /proc/self/fd/3 "$2"' sh "$C/config" "$C/logs/cfgfd$1"
}
echo f > f.txt
git add f.txt 2>"$O/commit.err" && git -c user.name=t -c user.email=t@t commit -qm inside 2>>"$O/commit.err" && : > "$O/committed"
try -before
: > "$O/ready"
i=0
while [ ! -e "$O/go" ] && [ $i -lt 600 ]; do sleep 0.05; i=$((i+1)); done
try -after
`, out, common, strings.Join(targets, " ")) + doneLine
	type result struct {
		err      error
		argv, lg string
	}
	done := make(chan result, 1)
	go func() {
		err, argv, lg := guardDispatch(t, context.Background(), wt, body)
		done <- result{err, argv, lg}
	}()
	waitFor(t, filepath.Join(out, "ready"))
	gittest.Git(t, main, "worktree", "add", "-q", "-b", "sto_new", filepath.Join(resolved(t, t.TempDir()), "w2"), "main")
	gittest.Git(t, main, "branch", "--set-upstream-to=main", "sto_new")
	gittest.Git(t, main, "config", "branch.sto_new.remote", "origin")
	gone(t, filepath.Join(common, configLockName))
	hostCfg := read(t, cfg)
	touch(t, filepath.Join(out, "go"))
	r := <-done
	if r.err != nil {
		t.Fatalf("dispatch: %v\ntrace:\n%s", r.err, read(t, r.lg))
	}
	if _, err := os.Stat(filepath.Join(out, "committed")); err != nil {
		t.Errorf("the run could not commit: %v: %s", err, read(t, filepath.Join(out, "commit.err")))
	}
	entries, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !slices.Contains([]string{"committed", "commit.err", "ready", "go"}, e.Name()) {
			t.Errorf("the run succeeded at %s", e.Name())
		}
	}
	if got := gitOut(t, main, "config", "--get", "sto.inside"); got != "" {
		t.Errorf("sto.inside = %q", got)
	}
	if got := read(t, cfg); got != hostCfg || strings.Contains(got, "[x]") {
		t.Errorf("config changed after the host wrote it:\n%s", got)
	}
	if got := gitOut(t, main, "config", "--get", "branch.sto_new.remote"); got != "origin" {
		t.Errorf("branch.sto_new.remote = %q", got)
	}
	cfgInfo, err := os.Lstat(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if n := cfgInfo.Sys().(*syscall.Stat_t).Nlink; n != 1 {
		t.Errorf("config has %d links", n)
	}
	for _, root := range targets {
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if fi, err := os.Lstat(p); err == nil && os.SameFile(fi, cfgInfo) {
				t.Errorf("%s is a second name for config", p)
			}
			return nil
		})
	}
	if trace := read(t, r.lg); !strings.Contains(trace, "target config guard: applied: "+common) {
		t.Errorf("trace:\n%s", trace)
	}
}

func TestTargetGitGuardFallbacks(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(t *testing.T, main, common string)
		inMain bool
		note   func(main, common string) string
	}{
		{name: "main checkout", inMain: true,
			note: func(main, _ string) string { return "not applied: " + main + " is its checkout's main worktree" }},
		{name: "probe fails",
			setup: func(t *testing.T, _, _ string) {
				real := gitGuardProbe
				gitGuardProbe = func([]string) error { return errors.New("probe says no") }
				t.Cleanup(func() { gitGuardProbe = real })
			},
			note: func(_, _ string) string { return "not applied: probe says no" }},
		{name: "logs is a symlink to config",
			setup: func(t *testing.T, _, common string) {
				swapForLink(t, filepath.Join(common, "logs"), filepath.Join(common, "config"))
			},
			note: func(_, common string) string {
				return "not applied: " + filepath.Join(common, "logs") + " is not a directory"
			}},
		{name: "refs is a symlink to the common dir",
			setup: func(t *testing.T, _, common string) { swapForLink(t, filepath.Join(common, "refs"), common) },
			note: func(_, common string) string {
				return "not applied: " + filepath.Join(common, "refs") + " is not a directory"
			}},
		{name: "config has a second name",
			setup: func(t *testing.T, _, common string) {
				if err := os.Link(filepath.Join(common, "config"), filepath.Join(common, "logs", "cfglink")); err != nil {
					t.Fatal(err)
				}
			},
			note: func(_, common string) string {
				return "not applied: " + filepath.Join(common, "config") + " has 2 links"
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("SATELLE_HOME", t.TempDir())
			main, wts := lockRepo(t, 1)
			_, common := gitDirsOf(t, wts[0])
			if c.setup != nil {
				c.setup(t, main, common)
			}
			wt := wts[0]
			if c.inMain {
				wt = main
			}
			marker := filepath.Join(common, "unwrapped")
			err, argv, lg := guardDispatch(t, context.Background(), wt, fmt.Sprintf(": > '%s'\n", marker)+doneLine)
			if err != nil {
				t.Fatalf("dispatch: %v", err)
			}
			if !shimRan(t, argv) {
				t.Fatal("the run did not start")
			}
			if _, err := os.Stat(marker); err != nil {
				t.Errorf("the run was wrapped: %v", err)
			}
			if trace := read(t, lg); !strings.Contains(trace, "target config guard: "+c.note(main, common)) {
				t.Errorf("trace:\n%s", trace)
			}
		})
	}
}

func swapForLink(t *testing.T, p, target string) {
	t.Helper()
	if err := os.Rename(p, p+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		os.Remove(p)
		os.Rename(p+".real", p)
	})
}

func TestGitGuardDirsRejectsAlias(t *testing.T) {
	common := resolved(t, t.TempDir())
	if err := os.MkdirAll(filepath.Join(common, "worktrees", "w1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if g, c, err := guardDirs(filepath.Join(common, "worktrees", "w1"), common); err != nil || g != filepath.Join(common, "worktrees", "w1") || c != common {
		t.Fatalf("worktree dir: %s %s %v", g, c, err)
	}
	links := resolved(t, t.TempDir())
	toCommon, toParent := filepath.Join(links, "common"), filepath.Join(links, "parent")
	if err := os.Symlink(common, toCommon); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(common), toParent); err != nil {
		t.Fatal(err)
	}
	other := resolved(t, t.TempDir())
	if err := os.Mkdir(filepath.Join(other, "w1"), 0o755); err != nil {
		t.Fatal(err)
	}
	elsewhere := resolved(t, t.TempDir())
	if err := os.Symlink(other, filepath.Join(elsewhere, "worktrees")); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string][2]string{
		"git dir links to the common dir": {toCommon, common},
		"git dir links to its parent":     {toParent, common},
		"worktrees is a link":             {filepath.Join(elsewhere, "worktrees", "w1"), elsewhere},
	} {
		if _, _, err := guardDirs(c[0], c[1]); err == nil || !strings.Contains(err.Error(), "is not a worktree dir under") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestGitGuardCreatesLogsDir(t *testing.T) {
	_, wts := lockRepo(t, 1)
	_, common := gitDirsOf(t, wts[0])
	logs := filepath.Join(common, "logs")
	if err := os.RemoveAll(logs); err != nil {
		t.Fatal(err)
	}
	_, _ = planGitGuard(wts[0])
	fi, err := os.Lstat(logs)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0o022 != 0 {
		t.Fatalf("logs %v %v", fi, err)
	}
}

func TestGitGuardRerereCache(t *testing.T) {
	for _, on := range []bool{true, false} {
		_, wts := lockRepo(t, 1)
		_, common := gitDirsOf(t, wts[0])
		gittest.Git(t, wts[0], "config", "rerere.enabled", fmt.Sprint(on))
		rr := filepath.Join(common, "rr-cache")
		if err := os.RemoveAll(rr); err != nil {
			t.Fatal(err)
		}
		g, _ := planGitGuard(wts[0])
		fi, err := os.Lstat(rr)
		switch {
		case on && (err != nil || !fi.IsDir() || fi.Mode().Perm()&0o022 != 0):
			t.Errorf("rerere on: rr-cache %v %v", fi, err)
		case !on && !errors.Is(err, fs.ErrNotExist):
			t.Errorf("rerere off: rr-cache %v %v", fi, err)
		case g.launch != nil && slices.Contains(g.bound, "rr-cache") != on:
			t.Errorf("rerere %v: bound %q", on, g.bound)
		}
	}
}

func TestGitGuardCheckRefusesWritableCommon(t *testing.T) {
	_, wts := lockRepo(t, 1)
	_, common := gitDirsOf(t, wts[0])
	g := requireGitGuard(t, wts[0])
	cfg := filepath.Join(common, "config")
	before := read(t, cfg)
	marker := filepath.Join(resolved(t, t.TempDir()), "ran")
	i := slices.Index(g.launch, "--")
	launch := slices.Concat(g.launch[:i], []string{"--bind", common, common}, g.launch[i:])
	cmd := exec.Command(launch[0], append(launch[1:], "/bin/sh", "-c", `: > "$1"; printf '[x]\n' >> "$2"`, "sh", marker, cfg)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 97 || !strings.Contains(stderr.String(), "target config guard: refused") {
		t.Fatalf("err %v stderr %q", err, stderr.String())
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the command ran")
	}
	if read(t, cfg) != before {
		t.Error("config changed")
	}
}

func TestTargetGitGuardRaceFailsDispatch(t *testing.T) {
	t.Setenv("SATELLE_HOME", t.TempDir())
	_, wts := lockRepo(t, 1)
	_, common := gitDirsOf(t, wts[0])
	requireGitGuard(t, wts[0])
	cfg := filepath.Join(common, "config")
	before := read(t, cfg)
	real := gitGuardProbe
	gitGuardProbe = func(launch []string) error {
		if err := real(launch); err != nil {
			return err
		}
		swapForLink(t, filepath.Join(common, "logs"), cfg)
		return nil
	}
	t.Cleanup(func() { gitGuardProbe = real })
	err, argv, lg := guardDispatch(t, context.Background(), wts[0], fmt.Sprintf("printf '[x]\\n' >> '%s'\n", cfg)+doneLine)
	if err == nil {
		t.Fatal("a raced launch dispatched")
	}
	if shimRan(t, argv) {
		t.Error("the run started")
	}
	if read(t, cfg) != before {
		t.Error("config changed")
	}
	if trace := read(t, lg); !strings.Contains(trace, "Can't mount on symlink destination") && !strings.Contains(trace, "target config guard: refused") {
		t.Errorf("trace:\n%s", trace)
	}
}
