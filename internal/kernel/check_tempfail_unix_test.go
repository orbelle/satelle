//go:build !windows

package kernel

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/item"
)

func checkCapped(t *testing.T, exit string) *Kernel {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".satelle")
	write(t, filepath.Join(root, "satelle.toml"), "[workflows]\ndefault = \"checked\"\n[items]\nprefix = { thing = \"th\" }\n")
	write(t, filepath.Join(root, "skills", "svc.md"), "---\ntype: check\n---\n```sh\necho outside service down\nexit "+exit+"\n```\n")
	write(t, filepath.Join(root, "workflows", "checked.toml"), `
[states.a]
start = true
hold = { rounds = 2, to = "held" }
[states.held]
park = true
resumes = true
[states.z]
terminal = true

[gates.svc]
skill = "svc"

[[transition]]
from = ["a"]
to = "z"
groups = [{ gates = ["svc"] }]
[[transition]]
from = ["a"]
to = "held"
[[transition]]
from = ["held"]
to = "@prior"
`)
	k, err := Open(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	k.Git = fakeGit{}
	return k
}

func recordedRuns(t *testing.T, k *Kernel, id string) string {
	t.Helper()
	ev, err := k.Ledger.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	var recorded []string
	for _, e := range ev {
		var r gate.Result
		if e.Kind == gate.KindRun && e.Decode(&r) == nil {
			recorded = append(recorded, r.Gate+"="+r.Result)
		}
	}
	return strings.Join(recorded, " ")
}

func TestCheckTempFailIsAnErrorNotARound(t *testing.T) {
	k := checkCapped(t, "75")
	ctx := context.Background()
	it, err := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("t")}, "me")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		res, err := k.Transition(ctx, it.ID, "z", "me")
		if err != nil || res.Moved || res.Held != nil || res.Item.Status != "a" {
			t.Fatalf("attempt %d: %v moved=%v held=%+v status=%s", i+1, err, res.Moved, res.Held, res.Item.Status)
		}
		if len(res.Rejects()) != 0 || len(res.Errors()) != 1 || res.Errors()[0].Gate != "svc" {
			t.Fatalf("attempt %d: rejects %+v errors %+v", i+1, res.Rejects(), res.Errors())
		}
		if n := res.Errors()[0].Notes; !strings.Contains(n, "check exited 75 (temporary failure)") || !strings.Contains(n, "outside service down") {
			t.Fatalf("attempt %d: notes %q", i+1, n)
		}
	}
	if got := recordedRuns(t, k, it.ID); got != "svc=error svc=error svc=error" {
		t.Fatalf("recorded %v", got)
	}
	if h, err := k.HoldOf(it.ID); err != nil || h != nil {
		t.Fatalf("temporary failures counted toward the hold: %+v %v", h, err)
	}
}

func TestCheckFailureStillRejectsAndCounts(t *testing.T) {
	k := checkCapped(t, "1")
	ctx := context.Background()
	it, err := k.Create(item.Fields{Kind: ptr("thing"), Title: ptr("t")}, "me")
	if err != nil {
		t.Fatal(err)
	}
	res, err := k.Transition(ctx, it.ID, "z", "me")
	if err != nil || res.Moved || res.Held != nil || res.Item.Status != "a" {
		t.Fatalf("round 1: %v moved=%v held=%+v status=%s", err, res.Moved, res.Held, res.Item.Status)
	}
	if len(res.Errors()) != 0 || len(res.Rejects()) != 1 || res.Rejects()[0].Gate != "svc" {
		t.Fatalf("round 1: rejects %+v errors %+v", res.Rejects(), res.Errors())
	}
	res, err = k.Transition(ctx, it.ID, "z", "me")
	if err != nil || res.Moved || res.Held == nil || res.Held.Rounds != 2 || res.Item.Status != "held" {
		t.Fatalf("round 2: %v moved=%v held=%+v status=%s", err, res.Moved, res.Held, res.Item.Status)
	}
	if got := recordedRuns(t, k, it.ID); got != "svc=reject svc=reject" {
		t.Fatalf("recorded %v", got)
	}
}
