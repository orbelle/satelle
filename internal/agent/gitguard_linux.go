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
	"strings"
	"syscall"
	"time"

	"github.com/bobmcallan/satelle/internal/integration/common"
)

const gitGuardCheck = `c=$1; shift; if [ -w "$c" ] || [ -w "$c/config" ]; then echo "satelle: target config guard: refused: $c or $c/config is writable inside the run" >&2; exit 97; fi; exec "$@"`

var gitGuardProbe = func(launch []string) error {
	bin, err := exec.LookPath("true")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, launch[0], append(launch[1:], bin)...).CombinedOutput()
	if err != nil {
		if msg := common.Tail(out, 500); msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}

type gitGuard struct {
	common, gitDir string
	bound          []string
	launch         []string
}

func targetGitGuard(worktree string) ([]string, string) {
	g, err := planGitGuard(worktree)
	if err == nil {
		err = gitGuardProbe(g.launch)
	}
	if err != nil {
		return nil, "not applied: " + err.Error()
	}
	return g.launch, fmt.Sprintf("applied: %s read-only except %s and %s", g.common, strings.Join(g.bound, ", "), g.gitDir)
}

func guardDirs(gitDir, commonDir string) (string, string, error) {
	g, err := filepath.EvalSymlinks(gitDir)
	if err != nil {
		return "", "", err
	}
	c, err := filepath.EvalSymlinks(commonDir)
	if err != nil {
		return "", "", err
	}
	parent := filepath.Join(c, "worktrees")
	if base := filepath.Base(g); filepath.Dir(g) != parent || base == "." || base == ".." {
		return "", "", fmt.Errorf("git dir %s is not a worktree dir under %s", g, parent)
	}
	return g, c, nil
}

func planGitGuard(worktree string) (gitGuard, error) {
	dirs, err := configLockDirs(worktree)
	if err != nil {
		return gitGuard{}, err
	}
	if len(dirs) == 1 {
		return gitGuard{}, fmt.Errorf("%s is its checkout's main worktree", worktree)
	}
	gitDir, commonDir, err := guardDirs(dirs[0], dirs[1])
	if err != nil {
		return gitGuard{}, err
	}
	if err := mkdirAbsent(filepath.Join(commonDir, "logs")); err != nil {
		return gitGuard{}, err
	}
	if rerereEnabled(worktree) {
		if err := mkdirAbsent(filepath.Join(commonDir, "rr-cache")); err != nil {
			return gitGuard{}, err
		}
	}
	g := gitGuard{common: commonDir, gitDir: gitDir}
	launch := []string{"--die-with-parent", "--dev-bind", "/", "/", "--ro-bind", commonDir, commonDir}
	for _, name := range []string{"objects", "refs", "logs", "rr-cache"} {
		p := filepath.Join(commonDir, name)
		fi, err := os.Lstat(p)
		switch {
		case errors.Is(err, fs.ErrNotExist) && name != "logs":
			continue
		case err != nil:
			return gitGuard{}, err
		case !fi.IsDir():
			return gitGuard{}, fmt.Errorf("%s is not a directory (%s)", p, fi.Mode())
		}
		launch = append(launch, "--bind", p, p)
		g.bound = append(g.bound, name)
	}
	cfg := filepath.Join(commonDir, "config")
	fi, err := os.Lstat(cfg)
	if err != nil {
		return gitGuard{}, err
	}
	if !fi.Mode().IsRegular() {
		return gitGuard{}, fmt.Errorf("%s is not a regular file (%s)", cfg, fi.Mode())
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || st.Nlink != 1 {
		var n uint64
		if ok {
			n = uint64(st.Nlink)
		}
		return gitGuard{}, fmt.Errorf("%s has %d links", cfg, n)
	}
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return gitGuard{}, err
	}
	g.launch = append(append([]string{bwrap}, launch...), "--bind", gitDir, gitDir, "--", "/bin/sh", "-c", gitGuardCheck, "sh", commonDir)
	return g, nil
}

func mkdirAbsent(p string) error {
	if err := os.Mkdir(p, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

func rerereEnabled(worktree string) bool {
	cmd := exec.Command("git", "-C", worktree, "config", "--type=bool", "--get", "rerere.enabled")
	cmd.Env = lockLookupEnv()
	out, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}
