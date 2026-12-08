package cli

import (
	"fmt"
	"strings"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/workflow"
)

type unresolvedJudge struct {
	tree          string
	useBase       bool
	base, baseWhy string
	atBase        map[string]judgedWorkflow
	atHead        map[string]judgedWorkflow
}

type judgedWorkflow struct {
	w      *workflow.Workflow
	commit string
	err    error
}

func (j *unresolvedJudge) judge(it item.Item) (terminal, judged bool, why string) {
	if it.TerminalMark {
		return true, true, ""
	}
	tried := []string{"its last move carries no terminal mark"}
	if j.useBase {
		if j.base == "" {
			tried = append(tried, j.baseWhy)
		} else {
			b := j.read(&j.atBase, it, func() (*workflow.Workflow, string, error) {
				w, err := kernel.CommittedWorkflow(j.tree, j.base, it.Workflow)
				return w, j.base, err
			})
			if b.err == nil {
				return b.w.IsTerminal(it.Status), true, ""
			}
			tried = append(tried, fmt.Sprintf("nor at the seat's base commit %.12s (%v)", j.base, b.err))
		}
	}
	h := j.read(&j.atHead, it, func() (*workflow.Workflow, string, error) {
		return kernel.LastCommittedWorkflow(j.tree, it.Workflow)
	})
	if h.err == nil {
		return h.w.IsTerminal(it.Status), true, ""
	}
	tried = append(tried, fmt.Sprintf("nor in the history from HEAD (%v)", h.err))
	return false, false, strings.Join(tried, "; ")
}

func (j *unresolvedJudge) read(memo *map[string]judgedWorkflow, it item.Item, load func() (*workflow.Workflow, string, error)) judgedWorkflow {
	if *memo == nil {
		*memo = map[string]judgedWorkflow{}
	}
	r, ok := (*memo)[it.Workflow]
	if !ok {
		r.w, r.commit, r.err = load()
		(*memo)[it.Workflow] = r
	}
	if r.err == nil && r.w.Part != "" && r.w.Part != it.Target() {
		r.err = fmt.Errorf("workflow %s at commit %.12s serves repository %s, not %s", reporeg.Literal(it.Workflow), r.commit, reporeg.Literal(r.w.Part), reporeg.Literal(it.Target()))
	}
	return r
}
