package reporeg

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bobmcallan/satelle/internal/gitfacts"
)

const (
	ActionCloned    = "cloned"
	ActionRefreshed = "refreshed"

	defaultBase = "main"
)

var urlUserinfo = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/@\s]*@`)

func withoutUserinfo(s string) string {
	return urlUserinfo.ReplaceAllString(s, "${1}")
}

type ProvisionRequest struct {
	Name     string
	Path     string
	Remote   string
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

func ExcludeEntryOK(e string) bool {
	if !ShellSafePath(e) || strings.ContainsAny(e[:1], "/!#-") {
		return false
	}
	for _, s := range strings.Split(strings.TrimSuffix(e, "/"), "/") {
		if s == "" || s == "." || s == ".." {
			return false
		}
	}
	return true
}

func HeldExcluded(checkout string, exclude []string) []string {
	var out []string
	for _, e := range exclude {
		if !ExcludeEntryOK(e) {
			continue
		}
		segs := strings.Split(strings.TrimSuffix(e, "/"), "/")
		p := checkout
		held := true
		var last fs.FileInfo
		for i, s := range segs {
			p = filepath.Join(p, s)
			fi, err := os.Lstat(p)
			if err != nil {
				held = false
				break
			}
			if i < len(segs)-1 && (!fi.IsDir() || fi.Mode()&fs.ModeSymlink != 0) {
				held = false
				break
			}
			last = fi
		}
		if held && !(last.IsDir() && onlyDirs(p)) {
			out = append(out, e)
		}
	}
	return out
}

var errHoldsContent = errors.New("holds content")

func onlyDirs(dir string) bool {
	return filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return errHoldsContent
		}
		return nil
	}) == nil
}

func (r Registry) MappedPaths(canon func(string) string) map[string]string {
	out := map[string]string{}
	for _, n := range sortedKeys(r.Local) {
		if _, ok := r.Tracked[n]; !ok || n == Self {
			continue
		}
		if p := r.Local[n].Path; pathOK(p) {
			out[n] = canon(p)
		}
	}
	return out
}

func (r Registry) NamesAt(path string, canon func(string) string) []string {
	var out []string
	mapped := r.MappedPaths(canon)
	for _, n := range slices.Sorted(maps.Keys(mapped)) {
		if mapped[n] == path {
			out = append(out, n)
		}
	}
	return out
}

func CloneTarget(co Checkout) bool {
	if co.State != CheckoutMissing || co.Path == "" {
		return false
	}
	_, err := os.Lstat(co.Path)
	return errors.Is(err, os.ErrNotExist)
}

func provisionGit(dir string, pin bool, env []string, stdin []string, args ...string) error {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(append(slices.Clone(env), gitfacts.UntrustedTreeEnv()...), "LC_ALL=C")
	if pin {
		gitDir := filepath.Join(dir, ".git")
		cmd.Env = append(cmd.Env, "GIT_DIR="+gitDir, "GIT_COMMON_DIR="+gitDir, "GIT_WORK_TREE="+dir)
	}
	if stdin != nil {
		cmd.Stdin = strings.NewReader(strings.Join(stdin, "\n") + "\n")
	}
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git %s: %w: %s", args[0], err, withoutUserinfo(strings.TrimSpace(errb.String())))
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
	if req.Judge == nil {
		return fail("%s has no edit-gate judge; satelle writes a target checkout only under the gate", name)
	}
	e := reg.Tracked[name]
	if err := CheckOrigin(name, e.URL); err != nil {
		return Result{}, err
	}
	base := e.BaseBranch()
	badBase := func() (Result, error) {
		return fail("%s has base %s, which is not a branch name", name, Literal(base))
	}
	if strings.HasPrefix(base, "-") {
		return badBase()
	}
	clone := CloneTarget(req.Checkout)
	if !clone && req.Checkout.State != CheckoutOK {
		return fail("%s is %s at %s; satelle provisions only a path that does not exist yet or a checkout of the registered origin (satelle doctor names the fix)",
			name, req.Checkout.State, PathLiteral(req.Checkout.Path))
	}
	if err := req.Judge(""); err != nil {
		return Result{}, err
	}
	if provisionGit(string(filepath.Separator), false, req.Env, nil, "check-ref-format", "--branch", base) != nil {
		return badBase()
	}
	res := Result{Path: req.Path, Base: base, Patterns: SparsePatterns(req.Exclude)}
	var err error
	if clone {
		res.Action = ActionCloned
		res.Head, err = provisionClone(req, e.URL, base)
	} else {
		res.Action = ActionRefreshed
		res.Head, err = provisionRefresh(req, e.URL, base)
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
		if err != nil && created != "" {
			os.RemoveAll(created)
		}
	}()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := provisionGit(filepath.Dir(path), false, req.Env, nil, "clone", "--no-checkout", "--no-recurse-submodules", "--branch", base, "--origin", req.Remote, "--", origin, path); err != nil {
		return "", err
	}
	repo, err := req.Open()
	if err != nil {
		return "", err
	}
	entries, err := treeAt(repo, "refs/remotes/"+req.Remote+"/"+base)
	if err != nil {
		return "", err
	}
	var kept []string
	for _, p := range slices.Sorted(maps.Keys(entries)) {
		if !Excluded(req.Exclude, p) {
			kept = append(kept, p)
		}
	}
	if err := judgeAll(req.Judge, kept); err != nil {
		return "", err
	}
	if err := provisionGit(path, true, req.Env, SparsePatterns(req.Exclude), "sparse-checkout", "set", "--no-cone", "--stdin"); err != nil {
		return "", err
	}
	if err := provisionGit(path, true, req.Env, nil, "checkout", "--no-recurse-submodules", base); err != nil {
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
	if err := ownGitDir(repo, path); err != nil {
		return "", err
	}
	if err := checkoutConfig(repo, path, req.Remote); err != nil {
		return "", err
	}
	if dirty, err := repo.Dirty(); err != nil || dirty {
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("repo provision: %s has uncommitted work; commit and push it, or remove it, then re-run", PathLiteral(path))
	}
	untracked, err := repo.Untracked()
	if err != nil {
		return "", err
	}
	if len(untracked) > 0 {
		return "", fmt.Errorf("repo provision: %s has uncommitted work in %s; commit and push it, or remove it, then re-run", PathLiteral(path), PathLiteral(untracked[0]))
	}
	if unpushed, err := repo.Unpushed(); err != nil || unpushed {
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("repo provision: %s has commits no remote holds; push them, then re-run", PathLiteral(path))
	}
	if rel, err := skipWorktreeChanged(repo, path); err != nil || rel != "" {
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("repo provision: %s has uncommitted work in %s; commit and push it, or remove it, then re-run", PathLiteral(path), PathLiteral(rel))
	}
	stored, err := repo.RemoteURL(req.Remote)
	if err != nil {
		return "", err
	}
	if CheckOrigin(req.Name, stored) != nil {
		return "", fmt.Errorf("repo provision: %s has an origin remote satelle will not use (%s); set it to the registered origin, then re-run", PathLiteral(path), DisplayOrigin(stored))
	}
	remote := "refs/remotes/" + req.Remote + "/" + base
	if err := provisionGit(path, true, req.Env, nil, "fetch", "--no-recurse-submodules", "--no-tags", "--", origin, "+refs/heads/"+base+":"+remote); err != nil {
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
		if err := provisionGit(path, true, req.Env, nil, args...); err != nil {
			return "", err
		}
	}
	if err := provisionGit(path, true, req.Env, SparsePatterns(req.Exclude), "sparse-checkout", "set", "--no-cone", "--stdin"); err != nil {
		return "", err
	}
	return repo.Head()
}

func ownGitDir(repo gitfacts.Repo, path string) error {
	refuse := fmt.Errorf("repo provision: %s is not a checkout with its own .git directory (its git directory or common directory is elsewhere); satelle will not refresh it; re-provision into a fresh path, then re-run", PathLiteral(path))
	dotGit := filepath.Join(path, ".git")
	info, err := os.Lstat(dotGit)
	if err != nil || !info.IsDir() {
		return refuse
	}
	want, err := filepath.EvalSymlinks(dotGit)
	if err != nil {
		return refuse
	}
	gitDir, common, err := repo.GitDirs()
	if err != nil {
		return err
	}
	for _, d := range []string{gitDir, common} {
		if got, err := filepath.EvalSymlinks(d); err != nil || got != want {
			return refuse
		}
	}
	var link string
	err = filepath.WalkDir(dotGit, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			link = p
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return err
	}
	if link != "" {
		return fmt.Errorf("repo provision: %s has a symlink inside its .git (%s); satelle will not refresh it; re-provision into a fresh path, then re-run", PathLiteral(path), PathLiteral(link))
	}
	return nil
}

var inertKeys = map[string]bool{
	"core.repositoryformatversion": true,
	"core.filemode":                true,
	"core.bare":                    true,
	"core.logallrefupdates":        true,
	"core.ignorecase":              true,
	"core.precomposeunicode":       true,
	"core.symlinks":                true,
	"core.sparsecheckout":          true,
	"core.sparsecheckoutcone":      true,
	"index.sparse":                 true,
	"extensions.objectformat":      true,
	"extensions.refstorage":        true,
	"extensions.worktreeconfig":    true,
	"user.name":                    true,
	"user.email":                   true,
}

func inertConfigKey(key, remote string) bool {
	if inertKeys[key] {
		return true
	}
	section, rest, ok := strings.Cut(key, ".")
	if !ok {
		return false
	}
	i := strings.LastIndex(rest, ".")
	if i <= 0 {
		return false
	}
	sub, name := rest[:i], rest[i+1:]
	switch section {
	case "remote":
		return sub == remote && (name == "url" || name == "fetch")
	case "branch":
		return name == "remote" || name == "merge"
	}
	return false
}

func checkoutConfig(repo gitfacts.Repo, path, remote string) error {
	keys, err := repo.LocalConfigKeys()
	if err != nil {
		return err
	}
	var bad []string
	for _, k := range keys {
		if shown := withoutUserinfo(k); !inertConfigKey(k, remote) && !slices.Contains(bad, shown) {
			bad = append(bad, shown)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("repo provision: %s has checkout-local git configuration that could run a program or redirect git (%s); remove those entries, or re-provision into a fresh path, then re-run", PathLiteral(path), Literals(bad))
	}
	common, err := repo.CommonDir()
	if err != nil {
		return err
	}
	attrs := filepath.Join(common, "info", "attributes")
	info, err := os.Lstat(attrs)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil && (!info.Mode().IsRegular() || info.Size() > 0) {
		return fmt.Errorf("repo provision: %s has %s; remove it, or re-provision into a fresh path, then re-run", PathLiteral(path), PathLiteral(attrs))
	}
	return nil
}

func skipWorktreeChanged(repo gitfacts.Repo, path string) (string, error) {
	entries, err := repo.SkipWorktree()
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		file := filepath.Join(path, filepath.FromSlash(e.Path))
		info, err := os.Lstat(file)
		if errors.Is(err, fs.ErrNotExist) {
			if !e.SkipWorktree {
				return e.Path, nil
			}
			continue
		}
		if err != nil {
			return "", err
		}
		switch e.Mode {
		case "160000":
			continue
		case "120000":
			if info.Mode()&fs.ModeSymlink == 0 {
				return e.Path, nil
			}
			target, err := os.Readlink(file)
			if err != nil {
				return "", err
			}
			blobs, err := repo.Blobs(e.OID)
			if err != nil {
				return "", err
			}
			if string(blobs[e.OID]) != filepath.ToSlash(target) {
				return e.Path, nil
			}
		default:
			if !info.Mode().IsRegular() {
				return e.Path, nil
			}
			oid, err := repo.HashFile(e.Path)
			if err != nil {
				return "", err
			}
			if oid != e.OID {
				return e.Path, nil
			}
		}
	}
	return "", nil
}

func treeAt(repo gitfacts.Repo, rev string) (map[string]gitfacts.TreeEntry, error) {
	oid, err := repo.Resolve(rev)
	if err != nil {
		return nil, err
	}
	entries, err := repo.Tree(oid)
	if err != nil {
		return nil, err
	}
	out := map[string]gitfacts.TreeEntry{}
	for _, e := range entries {
		if e.Type == "blob" || e.Type == "commit" {
			out[e.Path] = e
		}
	}
	return out, nil
}

func refreshPaths(repo gitfacts.Repo, path, remote string, exclude []string) ([]string, error) {
	head, err := treeAt(repo, "HEAD")
	if err != nil {
		return nil, err
	}
	next, err := treeAt(repo, remote)
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, side := range []map[string]gitfacts.TreeEntry{head, next} {
		for p := range side {
			h, inH := head[p]
			n, inN := next[p]
			if inH != inN || h.Mode != n.Mode || h.OID != n.OID {
				set[p] = true
			}
			if inN && !Excluded(exclude, p) {
				set[p] = true
			}
			if Excluded(exclude, p) {
				if _, err := os.Lstat(filepath.Join(path, filepath.FromSlash(p))); err == nil {
					set[p] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(set)), nil
}
