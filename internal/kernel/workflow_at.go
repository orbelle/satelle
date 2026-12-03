package kernel

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/workflow"
)

type WorkflowNotAtCommit struct {
	Name, Commit string
}

func (e *WorkflowNotAtCommit) Error() string {
	return fmt.Sprintf("workflow %s is not defined at commit %s", reporeg.Literal(e.Name), shortOID(e.Commit))
}

func shortOID(oid string) string {
	if len(oid) > 12 {
		return oid[:12]
	}
	return oid
}

func CommittedWorkflow(dir, commit, name string) (*workflow.Workflow, error) {
	x, _, isPart := strings.Cut(name, "/")
	isPart = isPart && reporeg.ValidName(x)
	wdir := path.Join(config.DefaultDataDir, WorkflowsDir)
	if isPart {
		wdir = path.Join(config.DefaultDataDir, PartsDir, x, WorkflowsDir)
	}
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
