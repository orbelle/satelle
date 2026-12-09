package kernel

import (
	"fmt"
	"strings"

	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/workflow"
)

func latestChange(results []gate.Result) (gate.Result, bool) {
	for i := len(results) - 1; i >= 0; i-- {
		r := results[i]
		if r.Change != nil && (r.Result == gate.Accept || r.Result == gate.Carried) {
			return r, true
		}
	}
	return gate.Result{}, false
}

func (k *Kernel) runSpan(events []ledger.Event, sp span) gate.Change {
	c := gate.Change{Base: sp.base, Head: sp.head}
	if sp.head != "" {
		if col, ok := collected(events); ok {
			c.Branch = col.Branch
		}
		return c
	}
	c.Head, _ = sp.git.Head()
	if bg, ok := sp.git.(BranchGit); ok {
		c.Branch, _ = bg.Branch()
	}
	return c
}

type changeRead struct {
	head, diff, pushed string
}

func pushedRef(branch string) string {
	remote, _, _ := strings.Cut(DefaultBaseBranch, "/")
	return "refs/remotes/" + remote + "/" + branch
}

func pushedOf(bg BranchGit, branch, local string) (pushed string, behind bool, err error) {
	p, rerr := bg.Resolve(pushedRef(branch))
	if rerr != nil || p == local {
		return "", false, nil
	}
	in, err := bg.IsAncestor(local, p)
	if err != nil {
		return "", false, fmt.Errorf("is %s an ancestor of %s: %w", ledger.ShortHash(local), pushedRef(branch), err)
	}
	return p, in, nil
}

func (k *Kernel) changeNow(rec gate.Change, sp span, paths []string) (changeRead, error) {
	if bg, ok := sp.git.(BranchGit); ok && rec.Branch != "" {
		if h, rerr := bg.Resolve(rec.Branch); rerr == nil {
			pushed, behind, err := pushedOf(bg, rec.Branch, h)
			if err != nil {
				return changeRead{}, err
			}
			if behind {
				diff, err := k.diffSpan(span{base: rec.Base, head: pushed, git: sp.git}, paths)
				return changeRead{head: pushed, diff: diff}, err
			}
			if cur, _ := bg.Branch(); sp.head == "" && cur == rec.Branch {
				head, err := sp.git.Head()
				if err != nil {
					return changeRead{}, err
				}
				diff, err := k.diffSpan(span{base: rec.Base, git: sp.git}, paths)
				return changeRead{head: head, diff: diff, pushed: pushed}, err
			}
			diff, err := k.diffSpan(span{base: rec.Base, head: h, git: sp.git}, paths)
			return changeRead{head: h, diff: diff, pushed: pushed}, err
		}
	}
	head := sp.head
	if head == "" {
		var err error
		if head, err = sp.git.Head(); err != nil {
			return changeRead{}, err
		}
	}
	diff, err := k.diffSpan(span{base: rec.Base, head: sp.head, git: sp.git}, paths)
	return changeRead{head: head, diff: diff}, err
}

func gatePaths(w *workflow.Workflow, name string) []string {
	if g, ok := w.Gates[name]; ok {
		return g.Paths
	}
	return nil
}

func (k *Kernel) frozenSpan(it item.Item, w *workflow.Workflow, sp span, results []gate.Result) (*item.Span, error) {
	rec, ok := latestChange(results)
	if !ok || rec.Change.Base == "" {
		head := sp.head
		if head == "" {
			head, _ = sp.git.Head()
		}
		if sp.base == "" || head == "" {
			return nil, nil
		}
		return &item.Span{Base: sp.base, Head: head}, nil
	}
	read, err := k.changeNow(*rec.Change, sp, gatePaths(w, rec.Gate))
	if err != nil {
		return nil, fmt.Errorf("%s: reading the change gate %s accepted on %s: %w", it.ID, rec.Gate, rec.Transition, err)
	}
	return &item.Span{Base: rec.Change.Base, Head: read.head}, nil
}

type JudgedChange struct {
	Gate, Transition, Result, Attempt string
	Base, Branch                      string
	Judged, Now, NowHead, PushedHead  string
}

func (k *Kernel) JudgedChanges(id string) ([]JudgedChange, error) {
	it, events, err := k.load(id)
	if err != nil {
		return nil, err
	}
	w, err := k.workflowOf(it)
	if err != nil {
		return nil, err
	}
	out := []JudgedChange{}
	if w.States[it.Status].Terminal {
		return out, nil
	}
	wt, err := k.worktreeOf(it, events)
	if err != nil {
		return nil, err
	}
	if wt.git == nil {
		return out, nil
	}
	sp := k.spanOf(wt, it, events)
	type now struct{ hash, head, pushed string }
	seen := map[string]now{}
	for _, r := range GateRuns(events) {
		if r.Change == nil {
			continue
		}
		paths := gatePaths(w, r.Gate)
		key := strings.Join([]string{r.Change.Base, r.Change.Branch, r.Change.Head, strings.Join(paths, "\x1f")}, "\x00")
		n, ok := seen[key]
		if !ok {
			read, err := k.changeNow(*r.Change, sp, paths)
			if err != nil {
				return nil, fmt.Errorf("%s: reading the change gate %s saw on %s: %w", id, r.Gate, r.Transition, err)
			}
			n = now{hash: changeHash(read.diff), head: read.head, pushed: read.pushed}
			seen[key] = n
		}
		out = append(out, JudgedChange{
			Gate: r.Gate, Transition: r.Transition, Result: r.Result, Attempt: r.Attempt,
			Base: r.Change.Base, Branch: r.Change.Branch,
			Judged: r.Change.Hash, Now: n.hash, NowHead: n.head, PushedHead: n.pushed,
		})
	}
	return out, nil
}
