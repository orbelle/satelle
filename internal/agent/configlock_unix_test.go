//go:build !windows

package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/gittest"
)

const doneLine = "echo '{\"result\":\"done\"}'\n"

func resolved(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func lockRepo(t *testing.T, n int) (main string, wts []string) {
	t.Helper()
	main = filepath.Join(resolved(t, t.TempDir()), "m")
	if err := os.Mkdir(main, 0o755); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, main, "init", "-q", "-b", "main")
	gittest.Git(t, main, "commit", "-q", "--allow-empty", "-m", "init")
	for i := range n {
		wt := filepath.Join(resolved(t, t.TempDir()), fmt.Sprintf("w%d", i+1))
		gittest.Git(t, main, "worktree", "add", "-q", "-b", fmt.Sprintf("b%d", i+1), wt, "main")
		wts = append(wts, wt)
	}
	return main, wts
}

func gitDirsOf(t *testing.T, dir string) (gitDir, commonDir string) {
	t.Helper()
	out := strings.Split(gittest.Git(t, dir, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir"), "\n")
	return out[0], out[1]
}

func placeholderSh(dirs ...string) string {
	var b strings.Builder
	for _, d := range dirs {
		f := filepath.Join(d, configLockName)
		fmt.Fprintf(&b, ": > '%s'\nchmod 0444 '%s'\n", f, f)
	}
	return b.String()
}

func placeholder(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, configLockName)
	if err := os.WriteFile(p, nil, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o444); err != nil {
		t.Fatal(err)
	}
	return p
}

func gone(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: want gone, Lstat err %v", p, err)
		}
	}
}

func isPlaceholder(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() != 0 || fi.Mode().Perm() != 0o444 {
			t.Errorf("%s: want an empty 0444 file, got %v %v", p, fi, err)
		}
	}
}

func regOf(t *testing.T, root, dir string) string {
	t.Helper()
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	st := fi.Sys().(*syscall.Stat_t)
	return filepath.Join(root, "configlock", fmt.Sprintf("%x-%x", st.Dev, st.Ino))
}

func waitFor(t *testing.T, p string) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(p); err == nil {
			return
		}
	}
	t.Fatalf("%s never appeared", p)
}

func touch(t *testing.T, p string) {
	t.Helper()
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func noGitGuard(t *testing.T) {
	t.Helper()
	real := gitGuardProbe
	gitGuardProbe = func([]string) error { return errors.New("the target config guard is off for this test") }
	t.Cleanup(func() { gitGuardProbe = real })
}

func lockDispatch(t *testing.T, ctx context.Context, wt, body string) (Result, error, string, string) {
	t.Helper()
	stub, argvFile, _ := fake(t, "claude", "cat >/dev/null\n"+body)
	_, scratch := targetDirs(t)
	req := targetReq(Binding{Name: "c", Command: stub, Tools: bashGrant}, wt, scratch, false)
	req.Log = filepath.Join(t.TempDir(), "trace.log")
	res, err := Runner{}.Dispatch(ctx, Perform, req)
	return res, err, argvFile, req.Log
}

func TestTargetDispatchConfigLockPlaceholder(t *testing.T) {
	noGitGuard(t)
	type env struct{ home, main, wt, gitDir, common, out string }
	cases := []struct {
		name  string
		setup func(t *testing.T, e *env) string
		run   func(t *testing.T, e *env, body string) (error, string, string)
		check func(t *testing.T, e *env, err error, argvFile, log string)
	}{
		{name: "existed before",
			setup: func(t *testing.T, e *env) string { placeholder(t, e.gitDir); placeholder(t, e.common); return doneLine },
			check: func(t *testing.T, e *env, err error, _, _ string) {
				isPlaceholder(t, filepath.Join(e.gitDir, configLockName), filepath.Join(e.common, configLockName))
			}},
		{name: "existed before, leaked registry marker",
			setup: func(t *testing.T, e *env) string {
				for _, d := range []string{e.gitDir, e.common} {
					reg := regOf(t, e.home, d)
					os.MkdirAll(reg, 0o700)
					touch(t, filepath.Join(reg, "absent"))
					touch(t, filepath.Join(reg, "live-1-deadbeefdeadbeef"))
					placeholder(t, d)
				}
				return doneLine
			},
			check: func(t *testing.T, e *env, err error, _, _ string) {
				isPlaceholder(t, filepath.Join(e.gitDir, configLockName), filepath.Join(e.common, configLockName))
				gone(t, filepath.Join(regOf(t, e.home, e.common), "live-1-deadbeefdeadbeef"), filepath.Join(regOf(t, e.home, e.gitDir), "live-1-deadbeefdeadbeef"))
			}},
		{name: "holds content",
			setup: func(t *testing.T, e *env) string {
				var b strings.Builder
				for _, d := range []string{e.gitDir, e.common} {
					f := filepath.Join(d, configLockName)
					fmt.Fprintf(&b, "printf x > '%s'\nchmod 0444 '%s'\n", f, f)
				}
				return b.String() + doneLine
			},
			check: func(t *testing.T, e *env, err error, _, _ string) {
				for _, d := range []string{e.gitDir, e.common} {
					if b, err := os.ReadFile(filepath.Join(d, configLockName)); err != nil || string(b) != "x" {
						t.Errorf("%s: %q %v", d, b, err)
					}
				}
			}},
		{name: "writable",
			setup: func(t *testing.T, e *env) string {
				return strings.ReplaceAll(placeholderSh(e.gitDir, e.common), "0444", "0644") + doneLine
			},
			check: func(t *testing.T, e *env, err error, _, _ string) {
				for _, d := range []string{e.gitDir, e.common} {
					if fi, err := os.Lstat(filepath.Join(d, configLockName)); err != nil || fi.Mode().Perm() != 0o644 {
						t.Errorf("%s: %v %v", d, fi, err)
					}
				}
			}},
		{name: "symlink",
			setup: func(t *testing.T, e *env) string {
				outside := placeholder(t, e.out)
				var b strings.Builder
				for _, d := range []string{e.gitDir, e.common} {
					fmt.Fprintf(&b, "ln -s '%s' '%s'\n", outside, filepath.Join(d, configLockName))
				}
				return b.String() + doneLine
			},
			check: func(t *testing.T, e *env, err error, _, _ string) {
				for _, d := range []string{e.gitDir, e.common} {
					if fi, err := os.Lstat(filepath.Join(d, configLockName)); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
						t.Errorf("%s: link %v %v", d, fi, err)
					}
				}
				isPlaceholder(t, filepath.Join(e.out, configLockName))
			}},
		{name: "parent swapped for symlink",
			setup: func(t *testing.T, e *env) string {
				g := filepath.Join(e.main, ".git")
				return placeholderSh(g) + fmt.Sprintf("mv '%s' '%s.real'\n", g, g) + placeholderSh(e.out) + fmt.Sprintf("ln -s '%s' '%s'\n", e.out, g) + doneLine
			},
			run: func(t *testing.T, e *env, body string) (error, string, string) {
				_, err, argv, log := lockDispatch(t, context.Background(), e.main, body)
				return err, argv, log
			},
			check: func(t *testing.T, e *env, err error, _, _ string) {
				isPlaceholder(t, filepath.Join(e.out, configLockName))
				gone(t, filepath.Join(e.main, ".git.real", configLockName))
			}},
		{name: "placeholder",
			setup: func(t *testing.T, e *env) string { return placeholderSh(e.gitDir, e.common) + doneLine },
			check: func(t *testing.T, e *env, err error, _, log string) {
				gone(t, filepath.Join(e.gitDir, configLockName), filepath.Join(e.common, configLockName))
				if !strings.Contains(read(t, log), "target config.lock removed: "+filepath.Join(e.common, configLockName)) {
					t.Errorf("trace:\n%s", read(t, log))
				}
			}},
		{name: "failed run",
			setup: func(t *testing.T, e *env) string { return placeholderSh(e.gitDir, e.common) + "exit 3\n" },
			check: func(t *testing.T, e *env, err error, _, _ string) {
				if err == nil {
					t.Error("failed run returned no error")
				}
				gone(t, filepath.Join(e.gitDir, configLockName), filepath.Join(e.common, configLockName))
			}},
		{name: "cancel",
			setup: func(t *testing.T, e *env) string {
				return placeholderSh(e.gitDir, e.common) + fmt.Sprintf(": > '%s'\nsleep 60\n", filepath.Join(e.out, "started")) + doneLine
			},
			run: func(t *testing.T, e *env, body string) (error, string, string) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				go func() { waitFor(t, filepath.Join(e.out, "started")); cancel() }()
				start := time.Now()
				_, err, argv, log := lockDispatch(t, ctx, e.wt, body)
				if time.Since(start) > 30*time.Second {
					t.Errorf("cancel took %s", time.Since(start))
				}
				return err, argv, log
			},
			check: func(t *testing.T, e *env, err error, _, _ string) {
				if err == nil {
					t.Error("cancelled run returned no error")
				}
				gone(t, filepath.Join(e.gitDir, configLockName), filepath.Join(e.common, configLockName))
			}},
		{name: "non-target",
			setup: func(t *testing.T, e *env) string { return placeholderSh(e.gitDir, e.common) + doneLine },
			run: func(t *testing.T, e *env, body string) (error, string, string) {
				stub, argv, _ := fake(t, "claude", "cat >/dev/null\n"+body)
				_, err := Runner{}.Dispatch(context.Background(), Perform, Request{Binding: Binding{Name: "c", Command: stub, Tools: bashGrant}, Prompt: "w", Dir: e.wt})
				return err, argv, ""
			},
			check: func(t *testing.T, e *env, err error, _, _ string) {
				isPlaceholder(t, filepath.Join(e.gitDir, configLockName), filepath.Join(e.common, configLockName))
			}},
		{name: "no registry",
			setup: func(t *testing.T, e *env) string {
				t.Setenv("SATELLE_HOME", "")
				return placeholderSh(e.gitDir, e.common) + doneLine
			},
			check: func(t *testing.T, e *env, err error, _, log string) {
				isPlaceholder(t, filepath.Join(e.gitDir, configLockName), filepath.Join(e.common, configLockName))
				if !strings.Contains(read(t, log), "target config.lock: not tracked") {
					t.Errorf("trace:\n%s", read(t, log))
				}
			}},
		{name: "registry unwritable",
			setup: func(t *testing.T, e *env) string {
				f := filepath.Join(t.TempDir(), "home")
				touch(t, f)
				t.Setenv("SATELLE_HOME", f)
				return placeholderSh(e.gitDir, e.common) + doneLine
			},
			check: func(t *testing.T, e *env, err error, argvFile, _ string) {
				if err == nil || !strings.Contains(err.Error(), "target config.lock registry") {
					t.Errorf("err %v", err)
				}
				if shimRan(t, argvFile) {
					t.Error("harness started without registration")
				}
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := &env{home: t.TempDir(), out: resolved(t, t.TempDir())}
			t.Setenv("SATELLE_HOME", e.home)
			var wts []string
			e.main, wts = lockRepo(t, 1)
			e.wt = wts[0]
			e.gitDir, e.common = gitDirsOf(t, e.wt)
			body := c.setup(t, e)
			run := c.run
			if run == nil {
				run = func(t *testing.T, e *env, body string) (error, string, string) {
					_, err, argv, log := lockDispatch(t, context.Background(), e.wt, body)
					return err, argv, log
				}
			}
			err, argv, log := run(t, e, body)
			if err != nil && (c.name != "failed run" && c.name != "cancel" && c.name != "registry unwritable") {
				t.Fatalf("dispatch: %v", err)
			}
			c.check(t, e, err, argv, log)
		})
	}
}

func TestConfigLockSnapshotPinsDirectory(t *testing.T) {
	t.Setenv("SATELLE_HOME", t.TempDir())
	main, _ := lockRepo(t, 0)
	common := filepath.Join(main, ".git")
	s, err := snapshotConfigLocks(main)
	if err != nil || len(s.dirs) != 1 {
		t.Fatalf("snapshot %+v %v", s, err)
	}
	placeholder(t, common)
	out := resolved(t, t.TempDir())
	outside := placeholder(t, out)
	if err := os.Rename(common, common+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out, common); err != nil {
		t.Fatal(err)
	}
	removed, left, errs := s.clear()
	isPlaceholder(t, outside)
	gone(t, filepath.Join(common+".real", configLockName))
	if len(removed) != 1 || len(left) != 0 || len(errs) != 0 {
		t.Fatalf("removed %q left %q errs %v", removed, left, errs)
	}
	if r, l, e := s.clear(); r != nil || l != nil || e != nil {
		t.Fatalf("second clear: %q %q %v", r, l, e)
	}
}

func TestConfigLockGitDirThroughSymlinkIsNotCleaned(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SATELLE_HOME", home)
	real := resolved(t, t.TempDir())
	link := filepath.Join(resolved(t, t.TempDir()), "git")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	d, _, err := pinGitDir(link)
	if err != nil || !d.noClean {
		t.Fatalf("pin %+v %v", d, err)
	}
	d.reg = regOf(t, home, real)
	if err := d.register(); err != nil {
		t.Fatal(err)
	}
	p := placeholder(t, real)
	s := &configLockSnapshot{dirs: []*lockDir{d}}
	removed, _, errs := s.clear()
	isPlaceholder(t, p)
	if len(removed) != 0 || len(errs) != 1 || !strings.Contains(errs[0].Error(), "symlink") {
		t.Fatalf("removed %q errs %v", removed, errs)
	}
}

func TestConfigLockLookupEnv(t *testing.T) {
	main, wts := lockRepo(t, 1)
	wantGit, wantCommon := gitDirsOf(t, wts[0])
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	logf := filepath.Join(bin, "log")
	shim := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> '" + logf + "'\nenv >> '" + logf + "'\nexec '" + realGit + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for k, v := range map[string]string{"ANTHROPIC_API_KEY": "a", "CLAUDE_CODE_OAUTH_TOKEN": "o", "HTTPS_PROXY": "http://u:p@proxy:1",
		"GIT_DIR": "/nonexistent", "GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "core.hooksPath", "GIT_CONFIG_VALUE_0": "/evil"} {
		t.Setenv(k, v)
	}
	dirs, err := configLockDirs(wts[0])
	if err != nil || len(dirs) != 2 || dirs[0] != wantGit || dirs[1] != wantCommon {
		t.Fatalf("dirs %q %v (main %s)", dirs, err, main)
	}
	log := read(t, logf)
	for _, bad := range []string{"ANTHROPIC_API_KEY=", "CLAUDE_CODE_OAUTH_TOKEN=", "u:p@proxy", "\nGIT_DIR=", "/evil"} {
		if strings.Contains(log, bad) {
			t.Errorf("lookup env holds %q:\n%s", bad, log)
		}
	}
	for _, want := range []string{"GIT_TERMINAL_PROMPT=0", "=core.hooksPath\n", "=core.askPass\n", "=core.sshCommand\n", "=" + os.DevNull + "\n"} {
		if !strings.Contains(log, want) {
			t.Errorf("lookup env lacks %q:\n%s", want, log)
		}
	}
}

func TestOverlappingTargetDispatchesWaitForLast(t *testing.T) {
	noGitGuard(t)
	for _, order := range []string{"first ends first", "second ends first"} {
		t.Run(order, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("SATELLE_HOME", home)
			_, wts := lockRepo(t, 2)
			gitDir1, common := gitDirsOf(t, wts[0])
			gitDir2, _ := gitDirsOf(t, wts[1])
			commonLock := filepath.Join(common, configLockName)
			gone(t, commonLock, filepath.Join(gitDir1, configLockName), filepath.Join(gitDir2, configLockName))
			sig := resolved(t, t.TempDir())
			at := func(n string) string { return filepath.Join(sig, n) }
			wait := func(n string) string {
				return fmt.Sprintf(": > '%s'\nwhile [ ! -e '%s' ]; do sleep 0.05; done\n", at("ready"+n), at("release"+n))
			}
			bodyA := placeholderSh(common, gitDir1) + wait("A") + doneLine
			bodyB := "[ -e '" + commonLock + "' ] || { " + strings.ReplaceAll(strings.TrimSuffix(placeholderSh(common), "\n"), "\n", "; ") + "; }\n" +
				placeholderSh(gitDir2) + wait("B") + doneLine
			type out struct {
				err error
				log string
			}
			start := func(wt, body string) chan out {
				ch := make(chan out, 1)
				go func() {
					_, err, _, log := lockDispatch(t, context.Background(), wt, body)
					ch <- out{err, log}
				}()
				return ch
			}
			a := start(wts[0], bodyA)
			waitFor(t, at("readyA"))
			b := start(wts[1], bodyB)
			waitFor(t, at("readyB"))
			first, second, firstName := a, b, "A"
			firstOwn, secondOwn := filepath.Join(gitDir1, configLockName), filepath.Join(gitDir2, configLockName)
			if order == "second ends first" {
				first, second, firstName = b, a, "B"
				firstOwn, secondOwn = secondOwn, firstOwn
			}
			touch(t, at("release"+firstName))
			r := <-first
			if r.err != nil {
				t.Fatal(r.err)
			}
			isPlaceholder(t, commonLock, secondOwn)
			gone(t, firstOwn)
			if !strings.Contains(read(t, r.log), "target config.lock left for a live dispatch: "+commonLock) {
				t.Errorf("first trace:\n%s", read(t, r.log))
			}
			touch(t, at("releaseA"))
			touch(t, at("releaseB"))
			if r := <-second; r.err != nil {
				t.Fatal(r.err)
			}
			gone(t, commonLock, secondOwn)
			gittest.Git(t, wts[0], "config", "branch.x.remote", "origin")
			entries, err := os.ReadDir(regOf(t, home, common))
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if e.Name() == "absent" || strings.HasPrefix(e.Name(), "live-") {
					t.Errorf("registry keeps %s", e.Name())
				}
			}
		})
	}
}

func TestConfigLockHelperProcess(t *testing.T) {
	noGitGuard(t)
	wt := os.Getenv("SATELLE_CONFIGLOCK_HELPER")
	if wt == "" {
		return
	}
	s, err := snapshotConfigLocks(wt)
	if err != nil {
		t.Fatal(err)
	}
	touch(t, os.Getenv("SATELLE_CONFIGLOCK_READY"))
	waitFor(t, os.Getenv("SATELLE_CONFIGLOCK_RELEASE"))
	if _, _, errs := s.clear(); len(errs) != 0 {
		t.Fatal(errs)
	}
}

func TestConfigLockRegistryAcrossProcesses(t *testing.T) {
	noGitGuard(t)
	home := t.TempDir()
	t.Setenv("SATELLE_HOME", home)
	_, wts := lockRepo(t, 2)
	_, common := gitDirsOf(t, wts[1])
	commonLock := filepath.Join(common, configLockName)
	sig := t.TempDir()
	ready, release := filepath.Join(sig, "ready"), filepath.Join(sig, "release")
	cmd := exec.Command(os.Args[0], "-test.run=^TestConfigLockHelperProcess$")
	cmd.Env = append(os.Environ(), "SATELLE_CONFIGLOCK_HELPER="+wts[0], "SATELLE_CONFIGLOCK_READY="+ready, "SATELLE_CONFIGLOCK_RELEASE="+release)
	var outBuf strings.Builder
	cmd.Stdout, cmd.Stderr = &outBuf, &outBuf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, ready)
	if _, err, _, _ := lockDispatch(t, context.Background(), wts[1], placeholderSh(common)+doneLine); err != nil {
		t.Fatal(err)
	}
	isPlaceholder(t, commonLock)
	touch(t, release)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper: %v\n%s", err, outBuf.String())
	}
	gone(t, commonLock)
}
