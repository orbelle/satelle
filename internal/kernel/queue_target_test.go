package kernel

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bobmcallan/satelle/internal/cache"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

const partRunbook = `name = "runbook"
[states.queued]
start = true
[states.shipped]
terminal = true
[[transition]]
from = ["queued"]
to = "shipped"
`

func targetQueueKernel(t *testing.T) (string, func(enqueue ...string) *Kernel) {
	t.Helper()
	root, open := queueKernel(t)
	write(t, filepath.Join(root, reporeg.TrackedFile), "[repos.x]\norigin = \"https://github.com/o/x\"\n")
	write(t, filepath.Join(root, PartsDir, "x", SettingsFile), "[[workflows.rule]]\nworkflow = \"runbook\"\nkind = \"execution\"\n")
	write(t, filepath.Join(root, PartsDir, "x", WorkflowsDir, "runbook.toml"), partRunbook)
	return root, open
}

func taskQueue(t *testing.T, k *Kernel, repo string) (item.Item, item.Item, item.Item) {
	t.Helper()
	f := item.Fields{Kind: ptr("task"), Title: ptr("release"), Inputs: &item.Selection{Tag: "t"}}
	if repo != "" {
		f.Repo = ptr(repo)
	}
	task := mustCreate(t, k, f)
	s := mustCreate(t, k, item.Fields{Kind: ptr("story"), Title: ptr("s"), Tags: ptr([]string{"t"})})
	q := newQueue(t, k, &item.Selection{Tag: "t"}, item.Trigger{Task: task.ID, MinSize: 1})
	return task, s, q
}

func runs(t *testing.T, k *Kernel) []item.Item {
	t.Helper()
	out, err := k.List(cache.Query{Kind: ExecutionKind})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func createdFields(t *testing.T, k *Kernel, id string) item.Fields {
	t.Helper()
	events, err := k.Ledger.Read(id)
	if err != nil || len(events) == 0 || events[0].Kind != item.KindCreated {
		t.Fatalf("ledger of %s: %v %v", id, events, err)
	}
	var f item.Fields
	if err := events[0].Decode(&f); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestQueueFireCarriesTaskRepo(t *testing.T) {
	_, open := targetQueueKernel(t)
	k := open()
	task, _, q := taskQueue(t, k, "x")
	out, err := k.Fire(q.ID, "", "by hand", "me")
	if err != nil || out.Run == "" {
		t.Fatalf("fire %+v %v", out, err)
	}
	run, err := k.Get(out.Run)
	if err != nil || run.Repo != "x" || run.Workflow != "x/runbook" || run.Status != "queued" || run.Parent != task.ID {
		t.Fatalf("run %+v %v", run, err)
	}
	if f := createdFields(t, k, run.ID); f.Repo == nil || *f.Repo != "x" {
		t.Fatalf("item.created of %s: repo %v", run.ID, f.Repo)
	}
}

func TestQueueFireTaskRepoWithSelfMembers(t *testing.T) {
	_, open := targetQueueKernel(t)
	k := open()
	_, s, q := taskQueue(t, k, "x")
	s2 := mustCreate(t, k, item.Fields{Kind: ptr("story"), Title: ptr("s2"), Tags: ptr([]string{"t"})})
	out, err := k.Fire(q.ID, "", "by hand", "me")
	if err != nil || out.Run == "" {
		t.Fatalf("fire %+v %v", out, err)
	}
	run, err := k.Get(out.Run)
	if err != nil || run.Repo != "x" {
		t.Fatalf("run %+v %v", run, err)
	}
	if rec := runRecord(t, k, run.ID); !slices.Equal(rec.Inputs, []string{s.ID, s2.ID}) {
		t.Fatalf("inputs %v", rec.Inputs)
	}
}

func TestTaskRunCarriesTaskRepo(t *testing.T) {
	_, open := targetQueueKernel(t)
	k := open()
	task, _, _ := taskQueue(t, k, "x")
	run, _, err := k.TaskRun(task.ID, "", "me")
	if err != nil || run.Repo != "x" || run.Workflow != "x/runbook" || run.Parent != task.ID {
		t.Fatalf("run %+v %v", run, err)
	}
}

func TestSelfTaskRunUnchanged(t *testing.T) {
	_, open := targetQueueKernel(t)
	k := open()
	task, _, q := taskQueue(t, k, "")
	out, err := k.Fire(q.ID, "", "by hand", "me")
	if err != nil || out.Run == "" {
		t.Fatalf("fire %+v %v", out, err)
	}
	fired, err := k.Get(out.Run)
	if err != nil {
		t.Fatal(err)
	}
	direct, _, err := k.TaskRun(task.ID, "", "me")
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range []item.Item{fired, direct} {
		if run.Repo != "" || run.Workflow != "runbook" || run.Parent != task.ID {
			t.Errorf("self run %+v", run)
		}
		if f := createdFields(t, k, run.ID); f.Repo != nil {
			t.Errorf("item.created of %s carries repo %q", run.ID, *f.Repo)
		}
	}
}

func TestQueueFireRefusesUnresolvedTaskPart(t *testing.T) {
	root, open := targetQueueKernel(t)
	k := open()
	task, _, q := taskQueue(t, k, "x")
	k.Close()
	write(t, filepath.Join(root, PartsDir, "x", SettingsFile), "[workflows]\ndefault = \"ghost\"\n[[workflows.rule]]\nworkflow = \"runbook\"\nkind = \"execution\"\n")
	k = open()
	before := len(firedClaims(t, k, q.ID))
	var refused *PartUnresolved
	if _, err := k.Fire(q.ID, "", "by hand", "me"); !errors.As(err, &refused) {
		t.Fatalf("fire over an unresolved part: %v", err)
	}
	if n := len(firedClaims(t, k, q.ID)); n != before {
		t.Fatalf("a refused fire wrote a claim: %d, was %d", n, before)
	}
	if _, _, err := k.TaskRun(task.ID, "", "me"); !errors.As(err, &refused) {
		t.Fatalf("task run over an unresolved part: %v", err)
	}
	if got := runs(t, k); len(got) != 0 {
		t.Fatalf("executions %v", got)
	}
}

func TestWorkflowQueueFireKeepsSelf(t *testing.T) {
	_, open := targetQueueKernel(t)
	k := open()
	mustCreate(t, k, item.Fields{Kind: ptr("story"), Title: ptr("s"), Tags: ptr([]string{"t"})})
	q := newQueue(t, k, &item.Selection{Tag: "t"}, item.Trigger{Workflow: "runbook", MinSize: 1})
	out, err := k.Fire(q.ID, "", "by hand", "me")
	if err != nil || out.Run == "" {
		t.Fatalf("fire %+v %v", out, err)
	}
	run, err := k.Get(out.Run)
	if err != nil || run.Repo != "" || run.Workflow != "runbook" || run.Parent != q.ID {
		t.Fatalf("run %+v %v", run, err)
	}
}
