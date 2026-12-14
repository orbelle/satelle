//go:build !windows

package kernel

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/item"
)

const parkedCheck = "---\ntype: check\n---\n```sh\necho 'parked: ok'\nexit 0\n```\n"

func parkFix(t *testing.T) (*baseFix, string) {
	t.Helper()
	f := newBaseFix(t, true)
	gittest.Git(t, f.dir, "checkout", "-q", "main")
	flow := strings.Replace(baseFlow, "[states.c]\n", "[states.held]\npark = true\n[states.c]\n", 1) +
		"[gates.parked]\nskill = \"parked\"\n[[transition]]\nfrom = [\"a\"]\nto = \"held\"\ngroups = [{ gates = [\"parked\"] }]\n"
	commitFile(t, f.dir, ".satelle/workflows/flow.toml", flow)
	main := commitFile(t, f.dir, ".satelle/skills/parked.md", parkedCheck)
	gittest.Git(t, f.dir, "push", "-q", "origin", "main")
	gittest.Git(t, f.dir, "fetch", "-q", "origin", "main")
	gittest.Git(t, f.dir, "checkout", "-q", "feat/x")
	gittest.Git(t, f.dir, "merge", "-q", "--no-edit", "origin/main")
	f.main = main
	f.seat(t, "origin/main")
	return f, main
}

func failProof(t *testing.T, fail string) {
	t.Helper()
	prove := proveOriginMain
	t.Cleanup(func() { proveOriginMain = prove })
	proveOriginMain = func(gitfacts.Repo, string, string) (string, string) {
		if fail == "" {
			t.Error("the origin proof was dialled")
			return "", "not dialled"
		}
		return "", fail
	}
}

func (f *baseFix) wantParked(t *testing.T, res TransitionResult, err error, substrate string) {
	t.Helper()
	if err != nil {
		t.Fatalf("the park move was refused: %v", err)
	}
	if !res.Moved {
		t.Fatalf("the park move did not move: %+v", res)
	}
	if it, _ := f.k.Get(f.it.ID); it.Status != "held" {
		t.Errorf("the item is at %s; want held", it.Status)
	}
	run := lastRun(t, f.k, f.it.ID)
	if run.Gate != "parked" || !strings.HasPrefix(run.Substrate, substrate) {
		t.Errorf("gate.run %s judged from %q; want parked from %q", run.Gate, run.Substrate, substrate)
	}
	if left := f.snapshotCopies(t); len(left) != 0 {
		t.Errorf("snapshot copies left behind: %v", left)
	}
}

const privateRepo = "ls-remote of the pinned origin refs/heads/main: exit status 128"

func TestAParkMoveNeverDependsOnTheOriginProof(t *testing.T) {
	t.Run("a failed proof does not block a park move", func(t *testing.T) {
		f, main := parkFix(t)
		failProof(t, privateRepo)
		res, err := f.k.Transition(context.Background(), f.it.ID, "held", "ada")
		f.wantParked(t, res, err, "main "+main+"; park move to held; origin proof "+GovernUnproved+": ")
		if run := lastRun(t, f.k, f.it.ID); !strings.Contains(run.Substrate, privateRepo) {
			t.Errorf("substrate %q does not record the proof failure", run.Substrate)
		}
	})

	t.Run("a changed remote.origin.url does not block a park move", func(t *testing.T) {
		f, main := parkFix(t)
		gittest.Git(t, f.dir, "remote", "set-url", "origin", "https://example.invalid/o/other.git")
		failProof(t, "")
		res, err := f.k.Transition(context.Background(), f.it.ID, "held", "ada")
		f.wantParked(t, res, err, "main "+main+"; park move to held; origin proof "+GovernOriginChanged+": ")
	})

	t.Run("a broken declaration does not block a park move", func(t *testing.T) {
		f, _ := parkFix(t)
		tip := f.publish(t, ".satelle/satelle.toml", "[workflows]\ndefault = \"flow\"\n[repo]\norigin = \"https://tok-SECRET@h.invalid/o/r.git\"\n")
		failProof(t, "")
		res, err := f.k.Transition(context.Background(), f.it.ID, "held", "ada")
		f.wantParked(t, res, err, "main "+tip+"; park move to held; origin proof "+GovernBadDeclaration+": ")
		if run := lastRun(t, f.k, f.it.ID); strings.Contains(run.Substrate, "SECRET") {
			t.Errorf("substrate %q names the credential", run.Substrate)
		}
	})

	t.Run("a pin inside the work tree does not block a park move", func(t *testing.T) {
		f, main := parkFix(t)
		f.runtime = filepath.Join(f.root, "runtime")
		f.open(t)
		it, err := f.k.Create(item.Fields{Kind: ptr("story"), Title: ptr("t")}, "ada")
		if err != nil {
			t.Fatal(err)
		}
		f.it = it
		f.seat(t, "origin/main")
		failProof(t, "")
		res, err := f.k.Transition(context.Background(), f.it.ID, "held", "ada")
		f.wantParked(t, res, err, "main "+main+"; park move to held; origin proof "+GovernPinInTree+": ")
	})

	t.Run("a non-park move is still refused", func(t *testing.T) {
		f, _ := parkFix(t)
		failProof(t, privateRepo)
		res, err := f.k.Transition(context.Background(), f.it.ID, "b", "ada")
		if res.Moved {
			t.Error("the non-park move moved")
		}
		f.wantRefusedClean(t, err, GovernUnproved, privateRepo)
	})

	t.Run("a proved park move is judged by the proved tip", func(t *testing.T) {
		f, _ := parkFix(t)
		res, err := f.k.Transition(context.Background(), f.it.ID, "held", "ada")
		f.wantParked(t, res, err, f.substrate())
		if run := lastRun(t, f.k, f.it.ID); run.Substrate != f.substrate() {
			t.Errorf("substrate %q; want %q", run.Substrate, f.substrate())
		}
	})

	t.Run("a branch cannot make a state park", func(t *testing.T) {
		f, _ := parkFix(t)
		cur := gittest.Git(t, f.dir, "show", "HEAD:.satelle/workflows/flow.toml")
		commitFile(t, f.dir, ".satelle/workflows/flow.toml", strings.Replace(cur, "[states.b]\n", "[states.b]\npark = true\n", 1)+"\n")
		failProof(t, privateRepo)
		_, err := f.k.Transition(context.Background(), f.it.ID, "b", "ada")
		f.wantRefusedClean(t, err, GovernUnproved, privateRepo)
	})

	t.Run("a park move with no committed main to read is still refused", func(t *testing.T) {
		f, _ := parkFix(t)
		if _, _, err := PinOrigin(PinRequest{Runtime: f.runtime, Top: f.dir}); err != nil {
			t.Fatal(err)
		}
		gittest.Git(t, f.dir, "branch", "-q", "-D", "main")
		f.open(t)
		failProof(t, privateRepo)
		res, err := f.k.Transition(context.Background(), f.it.ID, "held", "ada")
		if res.Moved {
			t.Error("the park move was judged by the work tree")
		}
		f.wantRefusedClean(t, err, GovernUnproved, privateRepo)
	})
}
