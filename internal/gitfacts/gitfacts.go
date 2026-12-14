package gitfacts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bobmcallan/satelle/internal/config"
)

type Repo struct {
	Dir        string
	Env        []string
	Untrusted  bool
	AttrSource string
}

var ErrNoAttrSource = errors.New("untrusted git read has no attribute source")

var untrustedPairs = [][2]string{
	{"core.fsmonitor", "false"},
	{"credential.helper", ""},
	{"core.attributesFile", ""},
	{"diff.submodule", "short"},
	{"submodule.recurse", "false"},
	{"status.submoduleSummary", "false"},
}

var untrustedConfig = func() []string {
	var out []string
	for _, kv := range untrustedPairs {
		out = append(out, "-c", kv[0]+"="+kv[1])
	}
	return out
}()

var keptHelperPins = [][2]string{
	{"protocol.allow", "never"},
	{"protocol.https.allow", "always"},
	{"protocol.ssh.allow", "always"},
	{"protocol.file.allow", "user"},
	{"fetch.recurseSubmodules", "false"},
	{"push.recurseSubmodules", "no"},
}

func UntrustedTreeEnv(helpers ...[2]string) []string {
	pairs := append(slices.Clone(untrustedPairs), [2]string{"core.askPass", ""}, [2]string{"core.sshCommand", "ssh"}, [2]string{"core.hooksPath", os.DevNull})
	if len(helpers) > 0 {
		pairs = append(pairs, helpers...)
		pairs = append(pairs, keptHelperPins...)
	}
	return configEnv(pairs)
}

func configEnv(pairs [][2]string) []string {
	out := []string{fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(pairs))}
	for i, kv := range pairs {
		out = append(out, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, kv[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, kv[1]))
	}
	return out
}

func (r Repo) command(args ...string) (*exec.Cmd, error) {
	return r.commandContext(context.Background(), args...)
}

func (r Repo) commandContext(ctx context.Context, args ...string) (*exec.Cmd, error) {
	argv := []string{"-C", r.Dir}
	if r.Untrusted {
		if r.AttrSource != "" {
			argv = append(argv, "--attr-source="+r.AttrSource)
		} else if len(args) == 0 || !slices.Contains([]string{"config", "ls-tree", "rev-parse", "version"}, args[0]) {
			return nil, ErrNoAttrSource
		}
		argv = append(argv, untrustedConfig...)
		switch {
		case len(args) > 0 && args[0] == "diff":
			args = append([]string{"diff", "--no-ext-diff", "--no-textconv", "--ignore-submodules=dirty", "--submodule=short"}, args[1:]...)
		case len(args) > 0 && args[0] == "status":
			args = append([]string{"status", "--ignore-submodules=dirty"}, args[1:]...)
		}
	}
	cmd := exec.CommandContext(ctx, "git", append(argv, args...)...)
	cmd.Env = r.environ()
	return cmd, nil
}

func (r Repo) environ() []string {
	env := r.Env
	if env == nil {
		env = os.Environ()
	}
	return append(slices.Clone(env), "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
}

func (r Repo) git(args ...string) (string, error) {
	return r.gitContext(context.Background(), args...)
}

func (r Repo) gitContext(ctx context.Context, args ...string) (string, error) {
	cmd, err := r.commandContext(ctx, args...)
	if err != nil {
		return "", err
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

func (r Repo) TopLevel() (string, error) {
	out, err := r.git("rev-parse", "--show-toplevel")
	top := strings.TrimSpace(out)
	if err != nil || top == "" {
		return "", err
	}
	return filepath.Clean(filepath.FromSlash(top)), nil
}

func (r Repo) Head() (string, error) {
	out, err := r.git("rev-parse", "HEAD")
	return strings.TrimSpace(out), err
}

func (r Repo) ChangedPaths(base string) ([]string, error) {
	out, err := r.git("diff", "--name-only", "--no-renames", base, "--")
	if err != nil {
		return nil, err
	}
	return pathLines(out), nil
}

func (r Repo) Untracked() ([]string, error) {
	out, err := r.git("ls-files", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	return pathLines(out), nil
}

func pathLines(out string) []string {
	var paths []string
	for _, p := range strings.Split(out, "\n") {
		if p = strings.TrimSpace(p); p != "" {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	return paths
}

var diffText = []string{"diff", "--no-color", "--no-ext-diff", "--src-prefix=a/", "--dst-prefix=b/", "--diff-algorithm=myers"}

func (r Repo) Diff(base string, paths []string) (string, error) {
	return r.git(append(append(slices.Clone(diffText), base, "--"), paths...)...)
}

func (r Repo) Dirty() (bool, error) {
	out, err := r.git("status", "--porcelain")
	return strings.TrimSpace(out) != "", err
}

func (r Repo) Unpushed() (bool, error) {
	out, err := r.git("rev-list", "--max-count=1", "HEAD", "--branches", "--not", "--remotes")
	return strings.TrimSpace(out) != "", err
}

func (r Repo) Published(commit, remote string) (published, tracked bool, err error) {
	oid, ok, err := r.verifyRev(commit + "^{commit}")
	if err != nil || !ok {
		return false, false, err
	}
	if !objectID.MatchString(oid) {
		return false, false, fmt.Errorf("unreadable commit %q for %s", oid, commit)
	}
	pattern := "refs/remotes/" + remote + "/"
	refs, err := r.git("for-each-ref", "--count=1", "--format=%(refname)", pattern)
	if err != nil {
		return false, false, err
	}
	if strings.TrimSpace(refs) == "" {
		return true, false, nil
	}
	out, err := r.git("for-each-ref", "--count=1", "--format=%(refname)", "--contains", oid, pattern)
	if err != nil {
		return false, true, err
	}
	return strings.TrimSpace(out) != "", true, nil
}

type IndexEntry struct {
	Mode         string
	OID          string
	Path         string
	SkipWorktree bool
}

func (r Repo) SkipWorktree() ([]IndexEntry, error) {
	tags, err := r.git("ls-files", "-v", "-z")
	if err != nil {
		return nil, err
	}
	skip := map[string]bool{}
	for _, rec := range strings.Split(tags, "\x00") {
		if tag, path, ok := strings.Cut(rec, " "); ok && (tag == "S" || tag != strings.ToUpper(tag)) {
			skip[path] = strings.ToUpper(tag) == "S"
		}
	}
	if len(skip) == 0 {
		return nil, nil
	}
	staged, err := r.git("ls-files", "-s", "-z")
	if err != nil {
		return nil, err
	}
	var entries []IndexEntry
	for _, rec := range strings.Split(staged, "\x00") {
		if rec == "" {
			continue
		}
		meta, path, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 || !objectID.MatchString(f[1]) {
			return nil, fmt.Errorf("git ls-files: unreadable record %q", rec)
		}
		if s, hidden := skip[path]; hidden {
			entries = append(entries, IndexEntry{Mode: f[0], OID: f[1], Path: path, SkipWorktree: s})
		}
	}
	return entries, nil
}

func (r Repo) LocalConfigKeys() ([]string, error) {
	keys, err := r.configKeys("--local")
	if err != nil || !slices.Contains(keys, "extensions.worktreeconfig") {
		return keys, err
	}
	on, err := r.git("config", "--local", "--no-includes", "--bool", "--get", "extensions.worktreeConfig")
	if err != nil && !exitOne(err) {
		return nil, err
	}
	if strings.TrimSpace(on) != "true" {
		return keys, nil
	}
	gitDir, _, err := r.GitDirs()
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(filepath.Join(gitDir, "config.worktree")); errors.Is(err, fs.ErrNotExist) {
		return keys, nil
	}
	more, err := r.configKeys("--worktree")
	if err != nil {
		return nil, err
	}
	return append(keys, more...), nil
}

func (r Repo) configKeys(scope string) ([]string, error) {
	out, err := r.git("config", scope, "--no-includes", "--null", "--name-only", "--list")
	if err != nil {
		if exitOne(err) {
			return nil, nil
		}
		return nil, err
	}
	return nulPaths(out), nil
}

func exitOne(err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == 1
}

func (r Repo) HashFile(path string) (string, error) {
	out, err := r.git("hash-object", "--no-filters", "--", path)
	return strings.TrimSpace(out), err
}

func nulPaths(out string) []string {
	var paths []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	return paths
}

func (r Repo) CommonDir() (string, error) {
	out, err := r.git("rev-parse", "--path-format=absolute", "--git-common-dir")
	return strings.TrimSpace(out), err
}

func (r Repo) GitDirs() (gitDir, commonDir string, err error) {
	out, err := r.git("rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir")
	if err != nil {
		return "", "", err
	}
	return gitDirsFrom(out)
}

func (r Repo) IsLinked() (bool, error) {
	gitDir, common, err := r.GitDirs()
	if err != nil {
		return false, err
	}
	return gitDir != common, nil
}

func gitDirsFrom(out string) (gitDir, commonDir string, err error) {
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	if len(lines) != 2 || lines[0] == "" || lines[1] == "" {
		return "", "", fmt.Errorf("git rev-parse --git-dir --git-common-dir: unreadable output %q", out)
	}
	return filepath.Clean(lines[0]), filepath.Clean(lines[1]), nil
}

func (r Repo) Resolve(ref string) (string, error) {
	var last error
	for _, cand := range []string{ref, "refs/remotes/origin/" + ref} {
		out, err := r.git("rev-parse", "--verify", "--quiet", "--end-of-options", cand+"^{commit}")
		if err == nil && strings.TrimSpace(out) != "" {
			return strings.TrimSpace(out), nil
		}
		last = err
	}
	if last == nil {
		last = fmt.Errorf("no commit")
	}
	return "", fmt.Errorf("resolve %s: %w", ref, last)
}

func (r Repo) BranchCommit(name string) (string, bool, error) {
	return r.verifyRev("refs/heads/" + name + "^{commit}")
}

func (r Repo) RefCommit(ref string) (string, bool, error) {
	if !strings.HasPrefix(ref, "refs/") {
		return "", false, fmt.Errorf("ref %q is not a full ref under refs/", ref)
	}
	out, err := r.git("for-each-ref", "--format=%(refname) %(objectname)", ref)
	if err != nil {
		return "", false, err
	}
	var oid string
	for _, line := range strings.Split(out, "\n") {
		name, id, ok := strings.Cut(strings.TrimSuffix(line, "\r"), " ")
		if ok && name == ref {
			oid = id
			break
		}
	}
	if oid == "" {
		return "", false, nil
	}
	if !objectID.MatchString(oid) {
		return "", false, fmt.Errorf("git for-each-ref %s: unreadable object %q", ref, oid)
	}
	peeled, err := r.git("rev-parse", "--verify", "--quiet", "--end-of-options", oid+"^{commit}")
	if err != nil {
		return "", false, fmt.Errorf("%s is not a commit: %w", ref, err)
	}
	commit := strings.TrimSpace(peeled)
	if !objectID.MatchString(commit) {
		return "", false, fmt.Errorf("git rev-parse %s: unreadable commit %q", ref, commit)
	}
	return commit, true, nil
}

func (r Repo) IsAncestor(a, b string) (bool, error) {
	cmd, err := r.command("merge-base", "--is-ancestor", a, b)
	if err != nil {
		return false, err
	}
	var errb bytes.Buffer
	cmd.Stderr = &errb
	err = cmd.Run()
	if err == nil {
		return true, nil
	}
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("git merge-base --is-ancestor %s %s: %w: %s", a, b, err, strings.TrimSpace(errb.String()))
}

func (r Repo) IgnoredBy(paths ...string) (map[string]string, error) {
	out := map[string]string{}
	if len(paths) == 0 {
		return out, nil
	}
	cmd, err := r.command(append([]string{"check-ignore", "-v", "--"}, paths...)...)
	if err != nil {
		return nil, err
	}
	var stdout, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &errb
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 {
			return nil, fmt.Errorf("git check-ignore: %w: %s", err, strings.TrimSpace(errb.String()))
		}
	}
	for _, line := range strings.Split(stdout.String(), "\n") {
		rule, path, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		i := strings.LastIndex(rule, ":")
		if i < 0 {
			continue
		}
		where, pattern := rule[:i], rule[i+1:]
		if strings.HasPrefix(pattern, "!") {
			continue
		}
		out[path] = where + ": " + pattern
	}
	return out, nil
}

var ErrNoRemote = errors.New("no such remote")

func (r Repo) RemoteURL(name string) (string, error) {
	out, err := r.git("config", "--local", "--get", "remote."+name+".url")
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return "", ErrNoRemote
		}
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (r Repo) Tracking(branch string) (remote, merge string, err error) {
	read := func(key string) (string, error) {
		out, err := r.git("config", "--get", "branch."+branch+"."+key)
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) && ee.ExitCode() == 1 {
				return "", nil
			}
			return "", err
		}
		return strings.TrimSpace(out), nil
	}
	if remote, err = read("remote"); err != nil {
		return "", "", err
	}
	if merge, err = read("merge"); err != nil {
		return "", "", err
	}
	return remote, merge, nil
}

func (r Repo) RemoteHead(remote, ref string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", r.Dir, "ls-remote", "--exit-code", remote, ref)
	cmd.Env = append(r.environ(), "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("git ls-remote %s %s: timed out after %s", remote, ref, timeout)
		}
		return "", fmt.Errorf("git ls-remote %s %s: %w: %s", remote, ref, err, strings.TrimSpace(errb.String()))
	}
	if oid, ok := headOf(out.String(), ref); ok {
		return oid, nil
	}
	return "", fmt.Errorf("git ls-remote %s %s: no such ref on the remote", remote, ref)
}

func headOf(out, ref string) (string, bool) {
	for _, line := range strings.Split(out, "\n") {
		oid, name, ok := strings.Cut(strings.TrimSuffix(line, "\r"), "\t")
		if ok && name == ref && objectID.MatchString(oid) {
			return oid, true
		}
	}
	return "", false
}

var ErrPinnedOriginAuth = errors.New("authentication failed")

var pinnedProofTestPairs [][2]string

const pinnedProofStderrCap = 8 << 10

var authFailureSigns = []string{
	"authentication failed",
	"could not read username",
	"could not read password",
	"terminal prompts disabled",
	"permission denied (publickey",
	"access denied",
	"returned error: 401",
	"returned error: 403",
}

type cappedBuffer struct {
	buf bytes.Buffer
	max int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

func authFailure(stderr string) bool {
	low := strings.ToLower(stderr)
	return slices.ContainsFunc(authFailureSigns, func(sign string) bool { return strings.Contains(low, sign) })
}

func PinnedRemoteHead(url, ref string, timeout time.Duration) (string, error) {
	if url == "" || strings.HasPrefix(url, "-") {
		return "", errors.New("ls-remote of the pinned origin: no usable URL")
	}
	root, err := os.MkdirTemp("", "satelle-ls-remote-")
	if err != nil {
		return "", fmt.Errorf("ls-remote of the pinned origin %s: no temporary directory: %w", ref, err)
	}
	defer os.RemoveAll(root)
	run, scratch := filepath.Join(root, "run"), filepath.Join(root, "scratch")
	for _, d := range []string{run, scratch} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return "", fmt.Errorf("ls-remote of the pinned origin %s: no temporary directory: %w", ref, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	creds, err := sessionCredentials(ctx, root, scratch, url)
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("ls-remote of the pinned origin %s: timed out after %s", ref, timeout)
		}
		return "", fmt.Errorf("ls-remote of the pinned origin %s: the session's credential settings could not be read", ref)
	}
	cmd := exec.CommandContext(ctx, "git", "ls-remote", "--exit-code", url, ref)
	cmd.Dir = run
	env := append(config.WithoutGitEnv(os.Environ()),
		"GIT_CEILING_DIRECTORIES="+root, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	cmd.Env = append(env, pinnedProofConfig(creds)...)
	var out bytes.Buffer
	errb := &cappedBuffer{max: pinnedProofStderrCap}
	cmd.Stdout, cmd.Stderr = &out, errb
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("ls-remote of the pinned origin %s: timed out after %s", ref, timeout)
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if authFailure(errb.buf.String()) {
				return "", fmt.Errorf("ls-remote of the pinned origin %s: %w", ref, ErrPinnedOriginAuth)
			}
			return "", fmt.Errorf("ls-remote of the pinned origin %s: exit status %d", ref, ee.ExitCode())
		}
		return "", fmt.Errorf("ls-remote of the pinned origin %s: git could not run", ref)
	}
	if oid, ok := headOf(out.String(), ref); ok {
		return oid, nil
	}
	return "", fmt.Errorf("ls-remote of the pinned origin %s: no such ref on the remote", ref)
}

func sessionCredentials(ctx context.Context, root, scratch, url string) ([][2]string, error) {
	env := append(config.WithoutGitEnv(os.Environ()),
		"GIT_CEILING_DIRECTORIES="+root, "GIT_TERMINAL_PROMPT=0")
	env = append(env, configEnv([][2]string{{"core.fsmonitor", "false"}, {"core.hooksPath", os.DevNull}})...)
	r := Repo{Dir: scratch, Env: env}
	if _, err := r.gitContext(ctx, "init", "-q", "-b", "main"); err != nil {
		return nil, err
	}
	if _, err := r.gitContext(ctx, "config", "--local", "remote.origin.url", url); err != nil {
		return nil, err
	}
	return r.SessionCredentialConfig(ctx)
}

func pinnedProofConfig(creds [][2]string) []string {
	pairs := append(slices.Clone(untrustedPairs), [2]string{"core.askPass", ""}, [2]string{"core.sshCommand", "ssh -F " + os.DevNull}, [2]string{"core.hooksPath", os.DevNull})
	pairs = append(pairs, creds...)
	pairs = append(pairs, keptHelperPins...)
	return configEnv(append(pairs, pinnedProofTestPairs...))
}

func (r Repo) Branch() (string, error) {
	cmd, err := r.command("symbolic-ref", "--short", "-q", "HEAD")
	if err != nil {
		return "", err
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err = cmd.Run()
	if err == nil {
		return strings.TrimSpace(out.String()), nil
	}
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
		return "", nil
	}
	return "", fmt.Errorf("git symbolic-ref HEAD: %w: %s", err, strings.TrimSpace(errb.String()))
}

func (r Repo) MergeBase(a, b string) (string, error) {
	out, err := r.git("merge-base", a, b)
	return strings.TrimSpace(out), err
}

func (r Repo) CountBetween(from, to string) (int, error) {
	out, err := r.git("rev-list", "--count", "--end-of-options", from+".."+to)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, fmt.Errorf("git rev-list --count %s..%s: unreadable output %q", from, to, out)
	}
	return n, nil
}

func (r Repo) ChangedBetween(base, head string) ([]string, error) {
	out, err := r.git("diff", "--name-only", "--no-renames", base, head, "--")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, p := range strings.Split(out, "\n") {
		if p = strings.TrimSpace(p); p != "" {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	return paths, nil
}

func (r Repo) DiffBetween(base, head string, paths []string) (string, error) {
	return r.git(append(append(slices.Clone(diffText), base, head, "--"), paths...)...)
}

type FileStat struct {
	Path           string
	Added, Removed int
	Binary         bool
}

var numstatArgs = []string{"diff", "--no-color", "--no-ext-diff", "--diff-algorithm=myers", "--numstat", "--no-renames"}

func (r Repo) StatPaths(base string) ([]FileStat, error) {
	out, err := r.git(append(slices.Clone(numstatArgs), base, "--")...)
	if err != nil {
		return nil, err
	}
	return numstat(out)
}

func (r Repo) StatBetween(base, head string) ([]FileStat, error) {
	out, err := r.git(append(slices.Clone(numstatArgs), base, head, "--")...)
	if err != nil {
		return nil, err
	}
	return numstat(out)
}

func numstat(out string) ([]FileStat, error) {
	var stats []FileStat
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		added, rest, ok := strings.Cut(line, "\t")
		removed, path, ok2 := strings.Cut(rest, "\t")
		if !ok || !ok2 || path == "" {
			return nil, fmt.Errorf("git diff --numstat: unreadable line %q", line)
		}
		if added == "-" && removed == "-" {
			stats = append(stats, FileStat{Path: path, Binary: true})
			continue
		}
		a, aerr := strconv.Atoi(added)
		d, derr := strconv.Atoi(removed)
		if aerr != nil || derr != nil {
			return nil, fmt.Errorf("git diff --numstat: unreadable line %q", line)
		}
		stats = append(stats, FileStat{Path: path, Added: a, Removed: d})
	}
	sort.Slice(stats, func(i, j int) bool { return stats[i].Path < stats[j].Path })
	return stats, nil
}

func (r Repo) TrackedFiles(path string) ([]string, error) {
	if path == "" {
		path = "."
	}
	out, err := r.git("ls-files", "-z", "--", path)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			files = append(files, p)
		}
	}
	sort.Strings(files)
	return files, nil
}

func (r Repo) Tracks(path string) (bool, error) {
	files, err := r.TrackedFiles(path)
	if err == nil {
		return len(files) > 0, nil
	}
	if in, aerr := r.inWorkTree(); aerr != nil || in {
		return false, err
	}
	return false, nil
}

func (r Repo) inWorkTree() (bool, error) { return InWorkTree(r.Dir) }

func InWorkTree(start string) (bool, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return false, err
	}
	for {
		if _, serr := os.Lstat(filepath.Join(dir, ".git")); serr == nil {
			return true, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false, nil
		}
		dir = parent
	}
}

var objectID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

var ErrUnbornWithRefs = errors.New("HEAD has no commit but the repository has refs")

func (r Repo) HeadCommit() (string, bool, error) {
	out, err := r.git("rev-parse", "--verify", "--quiet", "--end-of-options", "HEAD^{commit}")
	if err == nil {
		oid := strings.TrimSpace(out)
		if !objectID.MatchString(oid) {
			return "", false, fmt.Errorf("git rev-parse HEAD: unreadable commit %q", oid)
		}
		return oid, true, nil
	}
	if _, gerr := r.git("rev-parse", "--git-dir"); gerr != nil {
		if in, aerr := r.inWorkTree(); aerr == nil && !in {
			return "", false, nil
		}
		return "", false, gerr
	}
	refs, rerr := r.git("for-each-ref", "--count=1", "--format=%(refname)")
	if rerr != nil {
		return "", false, rerr
	}
	if strings.TrimSpace(refs) == "" {
		return "", false, nil
	}
	return "", false, ErrUnbornWithRefs
}

type TreeEntry struct {
	Mode string
	Type string
	OID  string
	Path string
}

func (r Repo) Tree(rev string, paths ...string) ([]TreeEntry, error) {
	if !objectID.MatchString(rev) {
		return nil, fmt.Errorf("git ls-tree: %q is not an object id", rev)
	}
	out, err := r.git(append([]string{"ls-tree", "-r", "-t", "-z", rev, "--"}, paths...)...)
	if err != nil {
		return nil, err
	}
	return parseTree(out)
}

func (r Repo) TreeAt(ref, path string) ([]TreeEntry, error) {
	if !strings.HasPrefix(ref, "refs/") {
		return nil, fmt.Errorf("git ls-tree: %q is not a full ref name", ref)
	}
	if path == "" || strings.HasPrefix(path, "-") {
		return nil, fmt.Errorf("git ls-tree: %q is not a path", path)
	}
	out, err := r.git("ls-tree", "-z", ref, "--", path)
	if err != nil {
		return nil, err
	}
	return parseTree(out)
}

func parseTree(out string) ([]TreeEntry, error) {
	var entries []TreeEntry
	for _, rec := range strings.Split(out, "\x00") {
		if rec == "" {
			continue
		}
		meta, path, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || path == "" || len(f) != 3 || !objectID.MatchString(f[2]) {
			return nil, fmt.Errorf("git ls-tree: unreadable record %q", rec)
		}
		entries = append(entries, TreeEntry{Mode: f[0], Type: f[1], OID: f[2], Path: path})
	}
	return entries, nil
}

func (r Repo) PathHistory(rev, path string) ([]string, error) {
	if rev != "HEAD" && !objectID.MatchString(rev) {
		return nil, fmt.Errorf("git rev-list: %q is neither HEAD nor an object id", rev)
	}
	if path == "" || strings.HasPrefix(path, "-") {
		return nil, fmt.Errorf("git rev-list: %q is not a path", path)
	}
	out, err := r.git("rev-list", rev, "--", path)
	if err != nil {
		return nil, err
	}
	var commits []string
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		if !objectID.MatchString(line) {
			return nil, fmt.Errorf("git rev-list: unreadable commit %q", line)
		}
		commits = append(commits, line)
	}
	return commits, nil
}

func (r Repo) Blobs(oids ...string) (map[string][]byte, error) {
	out := map[string][]byte{}
	if len(oids) == 0 {
		return out, nil
	}
	for _, oid := range oids {
		if !objectID.MatchString(oid) {
			return nil, fmt.Errorf("git cat-file: %q is not an object id", oid)
		}
	}
	cmd, err := r.command("cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	var stdout, errb bytes.Buffer
	cmd.Stdin = strings.NewReader(strings.Join(oids, "\n") + "\n")
	cmd.Stdout, cmd.Stderr = &stdout, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git cat-file --batch: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	b := stdout.Bytes()
	for range oids {
		line, rest, ok := bytes.Cut(b, []byte("\n"))
		f := strings.Fields(string(line))
		if !ok || len(f) != 3 || f[1] != "blob" || !objectID.MatchString(f[0]) {
			return nil, fmt.Errorf("git cat-file --batch: unreadable header %q", line)
		}
		n, err := strconv.Atoi(f[2])
		if err != nil || n < 0 || len(rest) < n+1 || rest[n] != '\n' {
			return nil, fmt.Errorf("git cat-file --batch: unreadable object %s", f[0])
		}
		out[f[0]] = slices.Clone(rest[:n])
		b = rest[n+1:]
	}
	return out, nil
}

func (r Repo) Bundle(file, ref string) error {
	_, err := r.git("bundle", "create", "-q", file, ref)
	return err
}

func (r Repo) ShallowCommits() ([]string, error) {
	p, err := r.git("rev-parse", "--path-format=absolute", "--git-path", "shallow")
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(strings.TrimSpace(p))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(b)), nil
}

func EmptyTree(format string) (string, error) {
	switch format {
	case "sha1":
		return "4b825dc642cb6eb9a060e54bf8d69288fbee4904", nil
	case "sha256":
		return "6ef19b41225c5369f1c104d45d8d85efa9b057b53b14b4b9b939dd74decc5321", nil
	}
	return "", fmt.Errorf("object format %s is neither sha1 nor sha256", format)
}

func (r Repo) ObjectFormat() (string, error) {
	out, err := r.git("rev-parse", "--show-object-format")
	if err != nil {
		return "", err
	}
	f := strings.TrimSpace(out)
	if f == "" {
		return "", errors.New("git rev-parse --show-object-format: empty output")
	}
	return f, nil
}

type Version struct {
	Major, Minor, Patch int
	Raw                 string
}

func (v Version) AtLeast(major, minor int) bool {
	if v.Major != major {
		return v.Major > major
	}
	return v.Minor >= minor
}

func ParseVersion(out string) (Version, error) {
	bad := fmt.Errorf("unreadable git version %q", out)
	rest, ok := strings.CutPrefix(strings.TrimSpace(out), "git version ")
	fields := strings.Fields(rest)
	if !ok || len(fields) == 0 {
		return Version{}, bad
	}
	v := Version{Raw: fields[0]}
	parts := strings.Split(v.Raw, ".")
	for i, dst := range []*int{&v.Major, &v.Minor, &v.Patch} {
		if i >= len(parts) || !allDigits(parts[i]) {
			if i < 2 {
				return Version{}, bad
			}
			break
		}
		n, err := strconv.Atoi(parts[i])
		if err != nil {
			return Version{}, bad
		}
		*dst = n
	}
	return v, nil
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

var (
	versionMu    sync.Mutex
	versionCache = map[string]Version{}
)

func (r Repo) Version() (Version, error) {
	bin, err := exec.LookPath("git")
	if err != nil {
		return Version{}, err
	}
	versionMu.Lock()
	v, ok := versionCache[bin]
	versionMu.Unlock()
	if ok {
		return v, nil
	}
	out, err := r.git("version")
	if err != nil {
		return Version{}, err
	}
	if v, err = ParseVersion(out); err != nil {
		return Version{}, err
	}
	versionMu.Lock()
	versionCache[bin] = v
	versionMu.Unlock()
	return v, nil
}

func (r Repo) PartialClone() (bool, error) {
	out, err := r.git("config", "--includes", "--null", "--get-regexp", `^(extensions\.partialclone|remote\..+\.(promisor|partialclonefilter))$`)
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return false, nil
		}
		return false, err
	}
	for _, rec := range strings.Split(out, "\x00") {
		if rec == "" {
			continue
		}
		key, val, hasVal := strings.Cut(rec, "\n")
		switch {
		case key == "extensions.partialclone", strings.HasSuffix(key, ".partialclonefilter"):
			return true, nil
		case strings.HasSuffix(key, ".promisor") && (!hasVal || !gitFalse(val)):
			return true, nil
		}
	}
	return false, nil
}

var credentialHelperKey = regexp.MustCompile(`^credential\.(.+\.)?helper$`)

var sessionCredentialKey = regexp.MustCompile(`(?i)^credential\.(.+\.)?(helper|username|usehttppath)$`)

type scopedEntry struct {
	scope, key, val string
}

func (r Repo) scopedConfig(ctx context.Context) ([]scopedEntry, error) {
	out, err := r.gitContext(ctx, "config", "--list", "--show-scope", "--null")
	if err != nil && !exitOne(err) {
		return nil, err
	}
	fields := strings.Split(out, "\x00")
	if n := len(fields); n > 0 && fields[n-1] == "" {
		fields = fields[:n-1]
	}
	if len(fields)%2 != 0 {
		return nil, fmt.Errorf("git config --list --show-scope: malformed output")
	}
	entries := make([]scopedEntry, 0, len(fields)/2)
	for i := 0; i < len(fields); i += 2 {
		scope, rec := fields[i], fields[i+1]
		key, val, _ := strings.Cut(rec, "\n")
		if scope == "" || key == "" || strings.ContainsAny(scope, "\n") {
			return nil, fmt.Errorf("git config --list --show-scope: malformed record")
		}
		entries = append(entries, scopedEntry{scope, key, val})
	}
	return entries, nil
}

func (r Repo) SessionCredentialConfig(ctx context.Context) ([][2]string, error) {
	entries, err := r.scopedConfig(ctx)
	if err != nil {
		return nil, err
	}
	var pairs [][2]string
	for _, e := range entries {
		if (e.scope == "system" || e.scope == "global") && sessionCredentialKey.MatchString(e.key) {
			pairs = append(pairs, [2]string{e.key, e.val})
		}
	}
	return pairs, nil
}

func (r Repo) CheckCredentialConfig() (helpers [][2]string, steering []string, err error) {
	entries, err := r.scopedConfig(context.Background())
	if err != nil {
		return nil, nil, err
	}
	submoduleKey := false
	for _, e := range entries {
		key, val := e.key, e.val
		switch e.scope {
		case "system", "global":
			if credentialHelperKey.MatchString(key) {
				helpers = append(helpers, [2]string{key, val})
			}
		case "local", "worktree":
			if section, _, _ := splitKey(key); section == "submodule" {
				submoduleKey = true
				continue
			}
			if steersTransport(key, val) {
				if name := RedactedKey(key); !slices.Contains(steering, name) {
					steering = append(steering, name)
				}
			}
		}
	}
	held := submoduleKey
	if !held {
		if held, err = r.hasSubmodules(); err != nil {
			return nil, nil, err
		}
	}
	if held {
		steering = append(steering, "submodules")
	}
	return helpers, steering, nil
}

func (r Repo) hasSubmodules() (bool, error) {
	if in, err := r.inWorkTree(); err != nil || !in {
		return false, err
	}
	gitDir, commonDir, err := r.GitDirs()
	if err != nil {
		return false, err
	}
	top, err := r.TopLevel()
	if err != nil {
		return false, err
	}
	for _, p := range []string{filepath.Join(gitDir, "modules"), filepath.Join(commonDir, "modules"), filepath.Join(top, ".gitmodules")} {
		if _, err := os.Lstat(p); err == nil {
			return true, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	if _, ok, err := r.verifyRev(":.gitmodules"); err != nil || ok {
		return ok, err
	}
	head, ok, err := r.verifyRev("HEAD^{commit}")
	if err != nil || !ok {
		return false, err
	}
	if !objectID.MatchString(head) {
		return false, fmt.Errorf("git rev-parse HEAD: unreadable commit %q", head)
	}
	tree := r
	tree.Dir, tree.AttrSource = top, head
	entries, err := tree.Tree(head)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(entries, func(e TreeEntry) bool { return e.Path == ".gitmodules" || e.Mode == "160000" }), nil
}

func (r Repo) verifyRev(rev string) (string, bool, error) {
	out, err := r.git("rev-parse", "--verify", "--quiet", "--end-of-options", rev)
	switch {
	case err == nil:
		return strings.TrimSpace(out), true, nil
	case exitOne(err):
		return "", false, nil
	default:
		return "", false, err
	}
}

func splitKey(key string) (section, subsection, variable string) {
	first, last := strings.Index(key, "."), strings.LastIndex(key, ".")
	if first < 0 {
		return strings.ToLower(key), "", ""
	}
	section, variable = strings.ToLower(key[:first]), strings.ToLower(key[last+1:])
	if last > first {
		subsection = key[first+1 : last]
	}
	return section, subsection, variable
}

func steersTransport(key, value string) bool {
	section, subsection, variable := splitKey(key)
	switch {
	case section == "http", section == "url", section == "include", section == "includeif", section == "protocol":
		return true
	case section == "remote" && (strings.HasPrefix(variable, "proxy") || variable == "vcs"):
		return true
	case section == "core" && subsection == "" && variable == "gitproxy":
		return true
	case section == "credential" && variable != "helper":
		return true
	}
	for _, s := range []string{strings.ToLower(subsection), strings.ToLower(value)} {
		if strings.Contains(s, "http://") || strings.Contains(s, "::") {
			return true
		}
	}
	return false
}

func RedactedKey(key string) string {
	section, _, variable := splitKey(key)
	if strings.Index(key, ".") == strings.LastIndex(key, ".") {
		return section + "." + variable
	}
	return section + ".*." + variable
}

func gitFalse(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "false", "no", "off", "0", "":
		return true
	}
	return false
}
