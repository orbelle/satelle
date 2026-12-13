//go:build !windows

package kernel

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/item"
)

const gatedLine = `
[states.a]
start = true
[states.b]
terminal = true
[gates.base-ok]
skill = "base-ok"
[[transition]]
from = ["a"]
to = "b"
groups = [{ gates = ["base-ok"] }]
`

func baseTargetKernel(t *testing.T) (*targetFix, *Kernel) {
	t.Helper()
	f := targetFixture(t, true)
	first, _ := f.open(t)
	first.Close()
	root := filepath.Join(f.ctl, ".satelle")
	write(t, filepath.Join(root, "skills", "base-ok.md"), "---\ntype: check\n---\n```sh\nexit 0\n```\n")
	write(t, filepath.Join(root, "workflows", "line.toml"), gatedLine)
	k, err := Open(Options{Root: root, Runtime: outsideRuntime(t, root), Dir: f.ctl})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	return f, k
}

func webTask(t *testing.T, k *Kernel, repo string) item.Item {
	t.Helper()
	f := item.Fields{Kind: ptr("task"), Title: ptr("release"), Inputs: &item.Selection{Tag: "t"}}
	if repo != "" {
		f.Repo = ptr(repo)
	}
	task := mustCreate(t, k, f)
	mustCreate(t, k, item.Fields{Kind: ptr("story"), Title: ptr("s"), Tags: ptr([]string{"t"})})
	return task
}

func revParse(t *testing.T, dir, ref string) string {
	t.Helper()
	return strings.TrimSpace(gittest.Git(t, dir, "rev-parse", ref))
}

func firstGatedMove(t *testing.T, k *Kernel, run string) {
	t.Helper()
	_, err := k.Transition(context.Background(), run, "b", "me")
	var stale *StaleBaseError
	if errors.As(err, &stale) {
		t.Fatalf("first gated move of %s refused for its base: %v", run, err)
	}
	if err != nil {
		t.Fatalf("first gated move of %s: %v", run, err)
	}
	if m := lastMove(t, k, run); m.To != "b" {
		t.Fatalf("last move of %s = %+v, want to b", run, m)
	}
}

func TestQueueFireResolvesTriggerBaseInTarget(t *testing.T) {
	f, k := baseTargetKernel(t)
	commitFile(t, f.ctl, "ctl/b.go", "package ctl\n")
	gittest.Git(t, f.ctl, "update-ref", "refs/remotes/origin/main", revParse(t, f.ctl, "HEAD"))
	tgtMain, ctlMain := revParse(t, f.tgt, "origin/main"), revParse(t, f.ctl, "origin/main")
	if tgtMain == ctlMain {
		t.Fatal("fixture: control and target origin/main must differ")
	}
	task := webTask(t, k, "web")
	q := newQueue(t, k, &item.Selection{Tag: "t"}, item.Trigger{Task: task.ID, MinSize: 1, Base: "origin/main"})
	out, err := k.Fire(q.ID, "", "by hand", "me")
	if err != nil || out.Run == "" {
		t.Fatalf("fire %+v %v", out, err)
	}
	run, err := k.Get(out.Run)
	if err != nil {
		t.Fatal(err)
	}
	if run.Base != tgtMain || run.Base == ctlMain {
		t.Fatalf("run base = %s, want target origin/main %s (control is %s)", run.Base, tgtMain, ctlMain)
	}
	if out.Base != run.Base || out.BaseRef != "origin/main" {
		t.Fatalf("fire outcome base %s (%s), want %s (origin/main)", out.Base, out.BaseRef, run.Base)
	}
	if rec := runRecord(t, k, run.ID); rec.BaseRef != "origin/main" {
		t.Fatalf("task.run base_ref = %q", rec.BaseRef)
	}
	firstGatedMove(t, k, run.ID)
}

func TestQueueFireChecksBaseInTargetBeforeClaim(t *testing.T) {
	f, k := baseTargetKernel(t)
	release := commitFile(t, f.tgt, "web/r.go", "package web\n")
	gittest.Git(t, f.tgt, "update-ref", "refs/remotes/origin/release", release)
	gittest.Git(t, f.ctl, "update-ref", "refs/remotes/origin/ctl-only", revParse(t, f.ctl, "HEAD"))
	task := webTask(t, k, "web")
	q := newQueue(t, k, &item.Selection{Tag: "t"}, item.Trigger{Task: task.ID, MinSize: 1})

	claims := len(firedClaims(t, k, q.ID))
	if _, err := k.Fire(q.ID, "origin/ctl-only", "by hand", "me"); err == nil || !strings.Contains(err.Error(), "names no commit here") {
		t.Fatalf("fire with a control-only base: %v", err)
	}
	if n := len(firedClaims(t, k, q.ID)); n != claims {
		t.Fatalf("a refused fire wrote a claim: %d claims, want %d", n, claims)
	}

	out, err := k.Fire(q.ID, "origin/release", "by hand", "me")
	if err != nil || out.Run == "" {
		t.Fatalf("fire with a target-only base %+v %v", out, err)
	}
	if run, err := k.Get(out.Run); err != nil || run.Base != release {
		t.Fatalf("run %+v %v, want base %s", run, err, release)
	}
}

func TestTaskRunResolvesBaseInTarget(t *testing.T) {
	f, k := baseTargetKernel(t)
	task := webTask(t, k, "web")
	commitFile(t, f.tgt, "web/b.go", "package web\n")
	tgtMain, ctlMain := revParse(t, f.tgt, "origin/main"), revParse(t, f.ctl, "origin/main")

	run, rec, err := k.TaskRun(task.ID, "origin/main", "me")
	if err != nil {
		t.Fatal(err)
	}
	if run.Base != tgtMain || run.Base == ctlMain || rec.BaseRef != "origin/main" {
		t.Fatalf("run base %s (%s), want target origin/main %s (control is %s)", run.Base, rec.BaseRef, tgtMain, ctlMain)
	}
	firstGatedMove(t, k, run.ID)

	publishTarget(t, f.tgt)
	run, rec, err = k.TaskRun(task.ID, "", "me")
	if err != nil {
		t.Fatal(err)
	}
	if head := revParse(t, f.tgt, "HEAD"); run.Base != head || rec.BaseRef != "main" {
		t.Fatalf("run without --base: base %s (%s), want target HEAD %s (main)", run.Base, rec.BaseRef, head)
	}
}

func TestSelfTaskRunBaseUnchanged(t *testing.T) {
	f, k := baseTargetKernel(t)
	commitFile(t, f.ctl, "ctl/b.go", "package ctl\n")
	ctlMain := revParse(t, f.ctl, "origin/main")
	task := webTask(t, k, "")
	run, rec, err := k.TaskRun(task.ID, "origin/main", "me")
	if err != nil {
		t.Fatal(err)
	}
	if run.Base != ctlMain || rec.BaseRef != "origin/main" {
		t.Fatalf("self run base %s (%s), want control origin/main %s", run.Base, rec.BaseRef, ctlMain)
	}
}
