package hook

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/bobmcallan/satelle/internal/gitfacts"
)

type WorktreeDest struct {
	Dir    string
	Moved  bool
	Alone  bool
	Values []string
}

var itemIDShape = regexp.MustCompile(`^[a-z]+_[0-9a-f]+$`)

func isGitWorktree(values []string) bool {
	sub, _, ok := gitInvocation(values)
	return ok && sub == "worktree"
}

func gitWorktreeForm(values []string) (branch, path, why string) {
	sub, _, args, ok := gitInvocationArgs(values)
	if !ok || sub != "worktree" || values[len(values)-len(args)-1] != sub {
		return "", "", "the line is not git worktree"
	}
	var dirs []string
	globals := values[1 : len(values)-len(args)-1]
	for i := 0; i < len(globals); i++ {
		switch w := globals[i]; {
		case w == "-C" && i+1 < len(globals):
			i++
			dirs = append(dirs, globals[i])
		case strings.HasPrefix(w, "-C") && len(w) > 2:
			dirs = append(dirs, w[2:])
		default:
			return "", "", "git options other than -C are not allowed"
		}
	}
	if len(args) == 0 {
		return "", "", "git worktree with no subcommand is not allowed without a seat"
	}
	if args[0] != "add" {
		return "", "", "git worktree " + args[0] + " is not allowed without a seat"
	}
	var pos []string
	hasBranch := false
	rest := args[1:]
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		switch {
		case a == "-b" && !hasBranch && i+1 < len(rest):
			hasBranch = true
			i++
			branch = rest[i]
		case a == "-B" || strings.HasPrefix(a, "-B"):
			return "", "", "-B resets an existing branch; use -b <id>"
		case strings.HasPrefix(a, "-"):
			return "", "", a + " is not allowed"
		default:
			pos = append(pos, a)
		}
	}
	if !hasBranch {
		return "", "", "no new branch: pass -b <id>"
	}
	switch {
	case len(pos) == 0:
		return "", "", "no <path> is given"
	case len(pos) == 1:
		return "", "", "the base is none, not " + syncMergeName
	case pos[1] != syncMergeName:
		return "", "", "the base is " + pos[1] + ", not " + syncMergeName
	case len(pos) > 2:
		return "", "", "the argument " + pos[2] + " is not allowed"
	}
	path = pos[0]
	for _, d := range dirs {
		if why := literalWorktreePath(d); why != "" {
			return "", "", why
		}
	}
	if why := literalWorktreeWord(branch); why != "" {
		return "", "", why
	}
	if why := literalWorktreePath(path); why != "" {
		return "", "", why
	}
	parts := strings.Split(path, "/")
	last := ""
	for _, p := range parts {
		if p != "" {
			last = p
		}
	}
	if last == "" || last == "." {
		return "", "", path + " names no new directory"
	}
	return branch, path, ""
}

func literalWorktreeWord(v string) string {
	if strings.TrimSpace(v) != v || strings.IndexFunc(v, unicode.IsSpace) >= 0 {
		return fmt.Sprintf("%q contains whitespace; pass -C, <id> and <path> as single words with no spaces", v)
	}
	return ""
}

func literalWorktreePath(v string) string {
	if why := literalWorktreeWord(v); why != "" {
		return why
	}
	if !literalSyncDir(v) {
		return v + " is not a literal path"
	}
	if slices.Contains(strings.Split(v, "/"), "..") {
		return v + " has a .. component; name the path without .."
	}
	return ""
}

func nearestExisting(p string) string {
	for {
		if _, err := os.Lstat(p); err == nil {
			return p
		}
		parent := filepath.Dir(p)
		if parent == p {
			return p
		}
		p = parent
	}
}

func (g Gate) worktreeVerdict(w WorktreeDest) Verdict {
	dir := native(w.Dir)
	today := func() Verdict {
		if w.Moved {
			return g.judgePath(dir, false)
		}
		return allow
	}
	if g.NoSeats == nil || !g.NoSeats() {
		return today()
	}
	tree, self, inScope, why := g.worktreeScope(dir)
	if !inScope {
		return today()
	}
	if why == "" {
		why = g.worktreeFailure(w, tree, self)
	}
	if why == "" {
		return allow
	}
	return Verdict{Path: tree, Reason: fmt.Sprintf("satelle: git worktree at %s blocked: %s. "+
		"A session that holds no seat may run only git [-C <checkout>] worktree add -b <id> <path> origin/main (or -b <prefix><id> for a prefix in [repo] branch_prefixes), "+
		"in this repository's main checkout or the registered checkout of the item's repository, "+
		"for an item at its workflow's start state that no session is seated on, with no branch <id>, "+
		"-C, <id> and <path> single literal words with no whitespace and no .. component, "+
		"and <path> not existing and outside the control repository, every registered checkout and every git working tree after following symlinks; "+
		"then satelle story seat <id> --location local:<path> --base origin/main --session <session>. "+
		"See satelle help edit-gate --session <session>.", tree, why)}
}

func (g Gate) worktreeScope(dir string) (tree string, self, inScope bool, why string) {
	tree = gitRootOf(CanonicalPath(dir))
	if tree == "" {
		return "", false, false, ""
	}
	root := filepath.Clean(g.Root)
	self = tree == CanonicalPath(root) || g.sameRepo(root, tree)
	if !self && !slices.Contains(g.checkouts(), tree) {
		return tree, false, false, ""
	}
	linked, err := gitfacts.Repo{Dir: tree}.IsLinked()
	if err != nil {
		return tree, self, true, "whether " + tree + " is a linked worktree cannot be read: " + err.Error()
	}
	if linked {
		return tree, self, false, ""
	}
	return tree, self, true, ""
}

func (g Gate) checkouts() []string {
	if g.Checkouts == nil {
		return nil
	}
	return g.Checkouts()
}

func (g Gate) worktreeFailure(w WorktreeDest, tree string, self bool) string {
	if !w.Alone {
		return "the line holds other commands beside git worktree add, which the gate would judge against the tree as it is before the line runs; run git worktree add on a line of its own"
	}
	branch, path, why := gitWorktreeForm(w.Values)
	if why != "" {
		return why
	}
	id, why := BranchItem(branch, g.BranchPrefixes)
	if why != "" {
		return why
	}
	raw := native(JoinRaw(w.Dir, path))
	forms := pathForms(raw)
	type labelled struct{ root, label string }
	var roots []labelled
	addRoot := func(r, label string) {
		for _, x := range roots {
			if x.root == r {
				return
			}
		}
		roots = append(roots, labelled{r, label})
	}
	root := filepath.Clean(g.Root)
	addRoot(root, "the control repository")
	addRoot(CanonicalPath(root), "the control repository")
	addRoot(tree, "the checkout")
	for _, c := range g.checkouts() {
		addRoot(c, "the registered checkout")
	}
	for _, r := range roots {
		for _, p := range forms {
			if within(r.root, p) {
				return fmt.Sprintf("%s is inside %s %s", path, r.label, r.root)
			}
		}
	}
	for _, p := range forms {
		if t := gitRootOf(nearestExisting(p)); t != "" {
			return fmt.Sprintf("%s is inside the git working tree %s", path, t)
		}
	}
	for _, p := range []string{raw, CanonicalPath(raw)} {
		_, err := os.Lstat(p)
		switch {
		case err == nil:
			return path + " already exists"
		case !errors.Is(err, fs.ErrNotExist):
			return fmt.Sprintf("%s cannot be read: %v", path, err)
		}
	}
	r := gitfacts.Repo{Dir: tree}
	if _, found, err := r.RefCommit("refs/heads/" + branch); err != nil {
		return "the branches of " + tree + " cannot be read: " + err.Error()
	} else if found {
		return "branch " + branch + " already exists"
	}
	c, err := r.Resolve(syncMergeName)
	tracked, ok, terr := r.RefCommit(syncTrackingRef)
	if err != nil || terr != nil || !ok || tracked != c {
		return syncMergeName + " does not name " + syncTrackingRef + "; run git -C " + tree + " fetch origin main first"
	}
	if g.FreshItem == nil {
		return "the item cannot be read"
	}
	return g.FreshItem(id, self, tree)
}
