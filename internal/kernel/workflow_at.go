package kernel

import (
	"errors"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/workflow"
)

type WorkflowNotAtCommit struct {
	Name, Commit string
}

func (e *WorkflowNotAtCommit) Error() string {
	return fmt.Sprintf("workflow %s is not defined at commit %s", reporeg.Literal(e.Name), shortOID(e.Commit))
}

func CommittedServes(w *workflow.Workflow, commit string, it item.Item) error {
	if w.Part == "" || w.Part == it.Target() {
		return nil
	}
	return fmt.Errorf("workflow %s at commit %.12s serves repository %s, not %s", reporeg.Literal(it.Workflow), commit, reporeg.Literal(w.Part), reporeg.Literal(it.Target()))
}

func shortOID(oid string) string {
	if len(oid) > 12 {
		return oid[:12]
	}
	return oid
}

type WorkflowNotInHistory struct {
	Name, Dir string
}

func (e *WorkflowNotInHistory) Error() string {
	return fmt.Sprintf("workflow %s is defined at no commit in the history from HEAD that touches %s", reporeg.Literal(e.Name), e.Dir)
}

func committedWorkflowDir(name string) (wdir, part string) {
	x, _, isPart := strings.Cut(name, "/")
	if isPart && reporeg.ValidName(x) {
		return path.Join(config.DefaultDataDir, PartsDir, x, WorkflowsDir), x
	}
	return path.Join(config.DefaultDataDir, WorkflowsDir), ""
}

func LastCommittedWorkflow(dir, name string) (*workflow.Workflow, string, error) {
	wdir, _ := committedWorkflowDir(name)
	g := gitfacts.Repo{Dir: dir, Env: ruleGitEnv(os.Environ())}
	commits, err := g.PathHistory("HEAD", wdir)
	if err != nil {
		return nil, "", err
	}
	for _, c := range commits {
		w, err := CommittedWorkflow(dir, c, name)
		var missing *WorkflowNotAtCommit
		if errors.As(err, &missing) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		return w, c, nil
	}
	return nil, "", &WorkflowNotInHistory{Name: name, Dir: wdir}
}

func CommittedWorkflow(dir, commit, name string) (*workflow.Workflow, error) {
	wdir, x := committedWorkflowDir(name)
	isPart := x != ""
	t, err := OpenCommitTree(dir, commit, wdir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, p := range t.Files(wdir) {
		rest := strings.TrimPrefix(p, wdir+"/")
		if !strings.Contains(rest, "/") && strings.HasSuffix(rest, ".toml") {
			files = append(files, p)
		}
	}
	sort.Strings(files)
	var found *workflow.Workflow
	for _, p := range files {
		data, _, err := t.Read(p)
		if err != nil {
			return nil, err
		}
		var w *workflow.Workflow
		if isPart {
			w, err = parsePartWorkflow(p, data, x)
		} else {
			w, err = workflow.ParseData(p, data)
			err = partSafe(err)
		}
		if err != nil {
			return nil, err
		}
		if w.Name != name {
			continue
		}
		if found != nil {
			return nil, partErr("%s: workflow %s is also defined in %s at commit %s", p, name, found.File, shortOID(commit))
		}
		w.File = p
		found = w
	}
	if found == nil {
		return nil, &WorkflowNotAtCommit{Name: name, Commit: commit}
	}
	return found, nil
}
