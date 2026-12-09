package hook

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/bobmcallan/satelle/internal/gitfacts"
)

type RefreshState struct {
	Tip    string
	Behind int
	Own    bool
	Dirty  bool
	Why    string
}

func (r RefreshState) Idle() bool { return r.Why == "" && !r.Own && !r.Dirty }

func WorktreeRefresh(tree string) RefreshState {
	r := gitfacts.Repo{Dir: tree}
	var rf RefreshState
	tip, ok, err := r.RefCommit(syncTrackingRef)
	if err != nil || !ok {
		return RefreshState{Why: "origin/main is not fetched here (" + syncTrackingRef + " could not be read)"}
	}
	rf.Tip = tip
	head, err := r.Head()
	if err != nil || head == "" {
		return RefreshState{Why: "HEAD could not be read here"}
	}
	mb, err := r.MergeBase(head, tip)
	if err != nil || mb == "" {
		return RefreshState{Why: "the merge base of HEAD and origin/main could not be read here"}
	}
	if rf.Behind, err = r.CountBetween(mb, tip); err != nil {
		return RefreshState{Why: "the commits between HEAD and origin/main could not be counted here"}
	}
	rf.Own = head != mb
	if rf.Dirty, err = r.Dirty(); err != nil {
		return RefreshState{Why: "git status could not be read here"}
	}
	return rf
}

const refreshRule = "an idle seated worktree may be fast-forwarded only on a line of its own, at its root, on the seated item's branch, clean, " +
	"holding no commit origin/main lacks, and only when origin/main is the commit origin's main holds"

func (g Gate) idleRefreshFailure(s SyncDest) string {
	if !s.Alone {
		return "the line holds other commands beside the merge, which the gate would judge against refs as they are before the line runs; run the merge on a line of its own"
	}
	if g.SeatedAt == nil {
		return "this session's seats cannot be read"
	}
	dir := CanonicalPath(native(s.Dir))
	tree := gitRootOf(dir)
	if tree == "" {
		return "the directory is not in a git work tree"
	}
	if dir != tree {
		return "the -C path is not the root of the worktree " + tree
	}
	if g.Targets != nil {
		for _, t := range g.Targets() {
			if t.Problem != "" {
				return "this session's seats cannot be resolved: " + t.Problem
			}
		}
	}
	seated := g.SeatedAt(tree)
	if len(seated) == 0 {
		return "this session holds no seat at " + tree
	}
	var fenced []SeatedItem
	for _, it := range seated {
		if it.Self && g.sameRepo(filepath.Clean(g.Root), tree) {
			fenced = append(fenced, it)
			continue
		}
		if !it.Self && slices.ContainsFunc(g.checkouts(), func(c string) bool { return g.sameRepo(c, tree) }) {
			fenced = append(fenced, it)
		}
	}
	if len(fenced) == 0 {
		return "the worktree is not in this repository or a worktree of a registered checkout"
	}
	r := gitfacts.Repo{Dir: tree}
	if linked, err := r.IsLinked(); err != nil || !linked {
		return "the directory is not a linked worktree (or git could not tell); the main checkout follows the sync rule"
	}
	b, err := r.Branch()
	if err != nil || b == "" || !slices.ContainsFunc(fenced, func(it SeatedItem) bool {
		return slices.Contains(ItemBranches(it.ID, g.BranchPrefixes), b)
	}) {
		return "the worktree is not on the seated item's branch (or its branch could not be read)"
	}
	rf := WorktreeRefresh(tree)
	switch {
	case rf.Why != "":
		return rf.Why
	case rf.Own:
		return "the branch holds commits origin/main lacks"
	case rf.Dirty:
		return "the tree is not clean (untracked files count)"
	}
	if why := originMainFailure(r, s.Dir); why != "" {
		if strings.HasSuffix(why, " fetch origin main first") {
			why += "; a session that holds no seat fetches it with git -C <main checkout> fetch origin main"
		}
		return why
	}
	return ""
}
