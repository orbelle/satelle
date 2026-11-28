package reporeg

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bobmcallan/satelle/internal/gitfacts"
)

// This file holds satelle's one sanctioned write in a registered target
// checkout (operator ruling 2026-11-29, sto_ccc2538e): clone, the sparse
// pattern from [repo] provision_exclude, the base checkout, and the
// fetch-and-reset of an idle checkout. Every git write it runs goes through
// provisionGit.

const (
	ActionCloned    = "cloned"
	ActionRefreshed = "refreshed"

	defaultBase = "main"
)

type ProvisionRequest struct {
	Name     string
	Path     string
	Remote   string // the git remote CheckoutOf reads, cloned under that name
	Checkout Checkout
	Exclude  []string
	Env      []string
	Open     func() (gitfacts.Repo, error)
	Judge    func(rel string) error
}

type Result struct {
	Action   string
	Path     string
	Base     string
	Head     string
	Patterns []string
}

func SparsePatterns(exclude []string) []string {
	out := []string{"/*"}
	for _, e := range exclude {
		out = append(out, "!/"+e)
	}
	return out
}

func Excluded(exclude []string, rel string) bool {
	for _, e := range exclude {
		if strings.HasSuffix(e, "/") {
			if strings.HasPrefix(rel, e) {
				return true
			}
		} else if rel == e || strings.HasPrefix(rel, e+"/") {
			return true
		}
	}
	return false
}

func (r Registry) NamesAt(path string, canon func(string) string) []string {
	var out []string
	for _, n := range sortedKeys(r.Local) {
		if _, ok := r.Tracked[n]; !ok || n == Self {
			continue
		}
		if p := r.Local[n].Path; pathOK(p) && canon(p) == path {
			out = append(out, n)
		}
	}
	return out
}

func CloneTarget(co Checkout) bool {
	switch co.State {
	case CheckoutMissing:
		_, err := os.Lstat(co.Path)
		return errors.Is(err, os.ErrNotExist)
	case CheckoutUnreadable:
		return !co.Remote && emptyDir(co.Path)
	}
	return false
}

func emptyDir(p string) bool {
	fi, err := os.Lstat(p)
	if err != nil || !fi.IsDir() {
		return false
	}
	ents, err := os.ReadDir(p)
	return err == nil && len(ents) == 0
}

func provisionGit(env []string, dir string, stdin []string, args ...string) error {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(append(slices.Clone(env), gitfacts.UntrustedTreeEnv()...), "LC_ALL=C")
	if stdin != nil {
		cmd.Stdin = strings.NewReader(strings.Join(stdin, "\n") + "\n")
	}
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return nil
}

func Provision(reg Registry, req ProvisionRequest) (Result, error) {
	name := req.Name
	fail := func(format string, a ...any) (Result, error) {
		return Result{}, fmt.Errorf("repo provision: "+format, a...)
	}
	if !reg.EntryOK(name) {
		return fail("fix .satelle/%s first; satelle validate lists its problems", TrackedFile)
	}
	if _, mapped, _ := reg.LocalPath(name); !mapped {
		return fail("%s has no checkout mapped; satelle repo add %s --path <dir>", name, name)
	}
	if !nameRule.MatchString(req.Remote) {
		return fail("no remote name to clone or read %s under", name)
	}
	e := reg.Tracked[name]
	if err := CheckOrigin(name, e.URL); err != nil {
		return Result{}, err
	}
	base := e.Base
	if base == "" {
		base = defaultBase
	}
	if strings.HasPrefix(base, "-") || provisionGit(req.Env, string(filepath.Separator), nil, "check-ref-format", "--branch", base) != nil {
		return fail("%s has base %s, which is not a branch name", name, Literal(base))
	}
	res := Result{Path: req.Path, Base: base, Patterns: SparsePatterns(req.Exclude)}
	var err error
	switch {
	case CloneTarget(req.Checkout):
		res.Action = ActionCloned
		res.Head, err = provisionClone(req, e.URL, base)
	case req.Checkout.State == CheckoutOK:
		res.Action = ActionRefreshed
		res.Head, err = provisionRefresh(req, e.URL, base)
	default:
		return fail("%s is %s at %s; satelle provisions only a missing path, an empty directory or a checkout of the registered origin (satelle doctor names the fix)",
			name, req.Checkout.State, PathLiteral(req.Checkout.Path))
	}
	if err != nil {
		return Result{}, err
	}
	return res, nil
}

func firstMissing(p string) string {
	top := ""
	for d := p; ; d = filepath.Dir(d) {
		if _, err := os.Lstat(d); err == nil {
			return top
		}
		top = d
		if filepath.Dir(d) == d {
			return top
		}
	}
}

func judgeAll(judge func(string) error, paths []string) error {
	if err := judge(""); err != nil {
		return err
	}
	for _, p := range paths {
		if err := judge(p); err != nil {
			return err
		}
	}
	return nil
}

func provisionClone(req ProvisionRequest, origin, base string) (head string, err error) {
	path := req.Path
	created := firstMissing(path)
	defer func() {
		if err == nil {
			return
		}
		if created != "" {
			os.RemoveAll(created)
			return
		}
		ents, _ := os.ReadDir(path)
		for _, e := range ents {
			os.RemoveAll(filepath.Join(path, e.Name()))
		}
	}()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := provisionGit(req.Env, filepath.Dir(path), nil, "clone", "--no-checkout", "--no-recurse-submodules", "--branch", base, "--origin", req.Remote, "--", origin, path); err != nil {
		return "", err
	}
	repo, err := req.Open()
	if err != nil {
		return "", err
	}
	all, err := repo.TreePaths("refs/heads/" + base)
	if err != nil {
		return "", err
	}
	var kept []string
	for _, p := range all {
		if !Excluded(req.Exclude, p) {
			kept = append(kept, p)
		}
	}
	if err := judgeAll(req.Judge, kept); err != nil {
		return "", err
	}
	if err := provisionGit(req.Env, path, SparsePatterns(req.Exclude), "sparse-checkout", "set", "--no-cone", "--stdin"); err != nil {
		return "", err
	}
	if err := provisionGit(req.Env, path, nil, "checkout", "--no-recurse-submodules", base); err != nil {
		return "", err
	}
	return repo.Head()
}

func provisionRefresh(req ProvisionRequest, origin, base string) (string, error) {
	path := req.Path
	repo, err := req.Open()
	if err != nil {
		return "", err
	}
	if dirty, err := repo.Dirty(); err != nil || dirty {
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("repo provision: %s has uncommitted work; commit and push it, or remove it, then re-run", PathLiteral(path))
	}
	if unpushed, err := repo.Unpushed(); err != nil || unpushed {
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("repo provision: %s has commits no remote holds; push them, then re-run", PathLiteral(path))
	}
	stored, err := repo.RemoteURL(req.Remote)
	if err != nil {
		return "", err
	}
	if CheckOrigin(req.Name, stored) != nil {
		return "", fmt.Errorf("repo provision: %s has an origin remote satelle will not use (%s); set it to the registered origin, then re-run", PathLiteral(path), DisplayOrigin(stored))
	}
	remote := "refs/remotes/" + req.Remote + "/" + base
	if err := provisionGit(req.Env, path, nil, "fetch", "--no-recurse-submodules", "--no-tags", "--", origin, "+refs/heads/"+base+":"+remote); err != nil {
		return "", err
	}
	paths, err := refreshPaths(repo, path, remote, req.Exclude)
	if err != nil {
		return "", err
	}
	if err := judgeAll(req.Judge, paths); err != nil {
		return "", err
	}
	for _, args := range [][]string{
		{"checkout", "--no-recurse-submodules", "-B", base, remote},
		{"reset", "--hard", "--no-recurse-submodules", remote},
	} {
		if err := provisionGit(req.Env, path, nil, args...); err != nil {
			return "", err
		}
	}
	if err := provisionGit(req.Env, path, SparsePatterns(req.Exclude), "sparse-checkout", "set", "--no-cone", "--stdin"); err != nil {
		return "", err
	}
	return repo.Head()
}

// refreshPaths is every path the refresh's checkout, reset and sparse set
// could create, change or remove, whatever the checkout's old sparse list:
// the diff to the new base, every path of the new base the new list keeps,
// and every excluded path present on disk now.
func refreshPaths(repo gitfacts.Repo, path, remote string, exclude []string) ([]string, error) {
	head, err := repo.TreePaths("HEAD")
	if err != nil {
		return nil, err
	}
	next, err := repo.TreePaths(remote)
	if err != nil {
		return nil, err
	}
	diff, err := repo.DiffPaths("HEAD", remote)
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, p := range diff {
		set[p] = true
	}
	for _, p := range next {
		if !Excluded(exclude, p) {
			set[p] = true
		}
	}
	for _, p := range append(head, next...) {
		if Excluded(exclude, p) {
			if _, err := os.Lstat(filepath.Join(path, filepath.FromSlash(p))); err == nil {
				set[p] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(set)), nil
}
