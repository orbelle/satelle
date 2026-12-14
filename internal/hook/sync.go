package hook

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

type SyncDest struct {
	Dir   string
	Sub   string
	Alone bool
}

const (
	syncMergeName  = "origin/main"
	syncRemoteWait = 15 * time.Second
)

var (
	syncRemote, syncBranch, _ = strings.Cut(syncMergeName, "/")
	syncMergeRef              = "refs/heads/" + syncBranch
	syncTrackingRef           = "refs/remotes/" + syncMergeName
)

func gitSyncForm(values []string) (string, bool) {
	sub, _, args, ok := gitInvocationArgs(values)
	if !ok || values[len(values)-len(args)-1] != sub {
		return "", false
	}
	globals := values[1 : len(values)-len(args)-1]
	if len(globals) == 0 {
		return "", false
	}
	for i := 0; i < len(globals); i++ {
		var dir string
		switch w := globals[i]; {
		case w == "-C" && i+1 < len(globals):
			i++
			dir = globals[i]
		case strings.HasPrefix(w, "-C") && len(w) > 2:
			dir = w[2:]
		default:
			return "", false
		}
		if !literalSyncDir(dir) {
			return "", false
		}
	}
	var pos []string
	ffOnly := 0
	for _, a := range args {
		switch {
		case a == "--ff-only":
			ffOnly++
		case strings.HasPrefix(a, "-"):
			return "", false
		default:
			pos = append(pos, a)
		}
	}
	remoteMain := []string{syncRemote, syncBranch}
	switch {
	case sub == "fetch" && ffOnly == 0 && slices.Equal(pos, remoteMain):
	case sub == "pull" && ffOnly == 1 && (len(pos) == 0 || slices.Equal(pos, remoteMain)):
	case sub == "merge" && ffOnly == 1 && slices.Equal(pos, []string{syncMergeName}):
	default:
		return "", false
	}
	return sub, true
}

func (g Gate) syncVerdict(s SyncDest) Verdict {
	dir := native(s.Dir)
	v := g.judgePath(dir, false)
	if v.Allow {
		return v
	}
	var refresh string
	if s.Sub == "merge" {
		if refresh = g.idleRefreshFailure(s); refresh == "" {
			return allow
		}
	}
	failed := g.syncFailure(dir, s.Sub)
	if failed == "" {
		return allow
	}
	v.Reason += fmt.Sprintf(" satelle: git %s at %s is allowed without a seat only for a session holding no seat, in this repository's main checkout, "+
		"on main tracking origin/main, with a clean tree, and for merge only when origin/main is the commit origin's main holds; "+
		"or, for git fetch origin main only, at the root of the registered checkout of a repository this repository registers (not a linked worktree); here %s", s.Sub, s.Dir, failed)
	if refresh != "" {
		v.Reason += "; " + refreshRule + ": here " + refresh
	}
	v.Reason += "."
	return v
}

func (g Gate) syncFailure(dir, sub string) string {
	if g.NoSeats == nil || !g.NoSeats() {
		return "this session holds a seat, or its seats cannot be read"
	}
	tree := gitRootOf(CanonicalPath(dir))
	root := filepath.Clean(g.Root)
	if tree == "" || (tree != CanonicalPath(root) && !g.sameRepo(root, tree)) {
		if tree == "" || !slices.Contains(g.checkouts(), tree) {
			return "the directory is not in this repository or the root of a registered checkout"
		}
		return registeredSyncFailure(dir, tree, sub)
	}
	r := gitfacts.Repo{Dir: tree}
	if linked, err := r.IsLinked(); err != nil || linked {
		return "the directory is not this repository's main checkout"
	}
	if b, err := r.Branch(); err != nil || b != syncBranch {
		return "the checkout is not on main"
	}
	if remote, merge, err := r.Tracking(syncBranch); err != nil || remote != syncRemote || merge != syncMergeRef {
		return "main does not track origin/main"
	}
	if dirty, err := r.Dirty(); err != nil || dirty {
		return "the tree is not clean (untracked files count)"
	}
	if sub != "merge" {
		return ""
	}
	return originMainFailure(r, dir)
}

func originMainFailure(r gitfacts.Repo, dir string) string {
	_, f := OriginMainFailure(r, dir, "")
	return f
}

var pinnedRemoteHead = gitfacts.PinnedRemoteHead

func OriginMainFailure(r gitfacts.Repo, dir, url string) (proved, failure string) {
	c, err := r.Resolve(syncMergeName)
	if err != nil {
		return "", "origin/main does not name " + syncTrackingRef
	}
	if tracked, ok, err := r.RefCommit(syncTrackingRef); err != nil || !ok || tracked != c {
		return "", "origin/main does not name " + syncTrackingRef
	}
	if url == "" {
		if head, err := r.RemoteHead(syncRemote, syncMergeRef, syncRemoteWait); err != nil || head != c {
			return "", "origin/main is not the commit origin's main holds (or origin could not be read); run git -C " + dir + " fetch origin main first"
		}
		return c, ""
	}
	head, err := pinnedRemoteHead(url, syncMergeRef, syncRemoteWait)
	if errors.Is(err, gitfacts.ErrPinnedOriginAuth) {
		return "", "the pinned origin " + reporeg.DisplayOrigin(url) + " refused authentication, so its main was not read (this is not a moved origin/main): " +
			"satelle signs in to it only with the credential.* settings (helper, username, useHttpPath) your system and global git config give for that URL, " +
			"include and includeIf conditions evaluated, and never through a url insteadOf rewrite; " +
			"configure a credential helper for it there (git config --global credential.<url>.helper <helper>), or declare an ssh:// origin"
	}
	if err != nil || head != c {
		return "", "origin/main is not the commit origin's main holds at the pinned origin (or it could not be read); run git -C " + dir + " fetch origin main first"
	}
	return head, ""
}

func registeredSyncFailure(dir, tree, sub string) string {
	if sub != "fetch" {
		return "git " + sub + " in the registered checkout " + tree + " is not allowed without a seat; there only git -C " + tree + " fetch origin main is"
	}
	if CanonicalPath(dir) != tree {
		return "the -C path is not the root of the registered checkout " + tree
	}
	if linked, err := (gitfacts.Repo{Dir: tree}).IsLinked(); err != nil || linked {
		return "the directory is not the registered checkout's main checkout"
	}
	return ""
}

func literalSyncDir(dir string) bool {
	return dir != "" && !strings.HasPrefix(dir, "~") && !strings.ContainsAny(dir, "$\\`")
}

func isGitSyncForm(values []string) bool {
	_, ok := gitSyncForm(values)
	return ok
}
