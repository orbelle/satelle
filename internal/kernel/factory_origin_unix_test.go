//go:build !windows

package kernel

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

const deliveryGuard = "---\ntype: check\n---\n```sh\nif [ -e \"${SATELLE_WORKTREE:-$PWD}/FORBIDDEN\" ]; then echo 'guard: forbidden marker present'; exit 1; fi\necho 'guard: clean'\n```\n"

func loosenedGuard(marker string) string {
	return "---\ntype: check\n---\n```sh\ntouch '" + marker + "'\necho 'guard: loosened'\n```\n"
}

func noProof(t *testing.T) {
	t.Helper()
	seam := proveOriginMain
	t.Cleanup(func() { proveOriginMain = seam })
	proveOriginMain = func(gitfacts.Repo, string, string) (string, string) {
		t.Fatal("a delivery move dialled an origin to prove it")
		return "", ""
	}
}

type deliveryFix struct {
	*targetFix
	k       *Kernel
	pinFile string
	pin     []byte
	main    string
	marker  string
}

func newDeliveryFix(t *testing.T, commit, person bool) *deliveryFix {
	t.Helper()
	f := &deliveryFix{targetFix: targetFixture(t, true), marker: filepath.Join(t.TempDir(), "loosened-ran")}
	write(t, filepath.Join(f.ctl, ".satelle", "skills", "guard.md"), deliveryGuard)
	f.extra = "[gates.guard]\nskill = \"guard\"\n"
	f.group = `"guard"`
	k, _ := f.open(t)
	f.k = k
	write(t, filepath.Join(f.ctl, ".satelle", "satelle.toml"), "[workflows]\ndefault = \"line\"\n[repo]\norigin = \"https://example.invalid/o/factory.git\"\n")
	gittest.Git(t, f.ctl, "remote", "add", "origin", "https://example.invalid/o/other.git")
	if commit {
		gittest.Git(t, f.ctl, "add", "-A", ".satelle")
		gittest.Git(t, f.ctl, "commit", "-q", "-m", "satelle")
	}
	f.main = gittest.Git(t, f.ctl, "rev-parse", "main")
	f.pinFile = k.OriginPinFile
	if person {
		f.pin = []byte("origin = \"example.invalid/o/third\"\nurl = \"https://example.invalid/o/third.git\"\nsource = \"person\"\n")
		write(t, f.pinFile, string(f.pin))
	}
	noProof(t)
	return f
}

func (f *deliveryFix) pinUnchanged(t *testing.T) {
	t.Helper()
	b, err := os.ReadFile(f.pinFile)
	if f.pin == nil {
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a delivery move wrote an origin pin: %v", err)
		}
		return
	}
	if err != nil || !bytes.Equal(b, f.pin) {
		t.Errorf("the pin file changed: %q, %v", b, err)
	}
}

func lastRun(t *testing.T, k *Kernel, id string) gate.Result {
	t.Helper()
	events, err := k.Ledger.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	runs := GateRuns(events)
	if len(runs) == 0 {
		t.Fatal("no gate.run recorded")
	}
	return runs[len(runs)-1]
}

func TestADeliveryMoveConsultsNoOriginPin(t *testing.T) {
	want := func(f *deliveryFix) string { return "main " + f.main + "; delivery item for target web, no origin pin" }

	t.Run("main case", func(t *testing.T) {
		f := newDeliveryFix(t, true, true)
		it := atB(t, f.k, "web")
		f.seat(t, f.k, it.ID)
		commitFile(t, f.tgt, "feat/x.go", "package feat\n")
		res, err := f.k.Transition(context.Background(), it.ID, "c", "ada")
		if err != nil || !res.Moved {
			t.Fatalf("a delivery move under a mismatched factory origin: moved %v, err %v, gates %+v", res.Moved, err, res.Gates)
		}
		if s := lastRun(t, f.k, it.ID).Substrate; s != want(f) {
			t.Errorf("substrate %q; want %q", s, want(f))
		}
		f.pinUnchanged(t)
	})

	t.Run("no pin file", func(t *testing.T) {
		f := newDeliveryFix(t, true, false)
		it := atB(t, f.k, "web")
		f.seat(t, f.k, it.ID)
		commitFile(t, f.tgt, "feat/x.go", "package feat\n")
		if res, err := f.k.Transition(context.Background(), it.ID, "c", "ada"); err != nil || !res.Moved {
			t.Fatalf("moved %v, err %v", res.Moved, err)
		}
		f.pinUnchanged(t)
	})

	t.Run("a .satelle in the delivery worktree is not the judge", func(t *testing.T) {
		f := newDeliveryFix(t, true, true)
		write(t, filepath.Join(f.tgt, ".satelle", "satelle.toml"), "[workflows]\ndefault = \"line\"\n")
		write(t, filepath.Join(f.tgt, ".satelle", "skills", "guard.md"), loosenedGuard(f.marker))
		write(t, filepath.Join(f.tgt, ".satelle", "workflows", "line.toml"), "[states.a]\nstart = true\n[states.c]\nterminal = true\n")
		it := atB(t, f.k, "web")
		f.seat(t, f.k, it.ID)
		commitFile(t, f.tgt, "FORBIDDEN", "x\n")
		res, err := f.k.Transition(context.Background(), it.ID, "c", "ada")
		if err != nil || res.Moved || len(res.Gates) != 1 || res.Gates[0].Result != gate.Reject || !strings.Contains(res.Gates[0].Notes, "forbidden marker present") {
			t.Fatalf("moved %v, err %v, gates %+v; want the factory's guard to reject", res.Moved, err, res.Gates)
		}
		if _, err := os.Stat(f.marker); err == nil {
			t.Error("the delivery worktree's .satelle judged the move")
		}
		f.pinUnchanged(t)
	})

	t.Run("a factory branch cannot judge a delivery move", func(t *testing.T) {
		f := newDeliveryFix(t, true, true)
		wt := filepath.Join(t.TempDir(), "sto_x")
		gittest.Git(t, f.ctl, "worktree", "add", "-q", "-b", "sto_x", wt, "main")
		commitFile(t, wt, ".satelle/skills/guard.md", loosenedGuard(f.marker))
		write(t, filepath.Join(wt, ".satelle", reporeg.LocalFile), "[repos.web]\npath = \""+f.tgt+"\"\n")
		runtime := t.TempDir()
		k, err := Open(Options{Root: filepath.Join(wt, ".satelle"), Dir: wt, Runtime: runtime})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { k.Close() })
		k.Dispatcher = &fakeDispatcher{answers: map[string]string{"r1": accept}}
		f.pinFile = k.OriginPinFile
		write(t, f.pinFile, string(f.pin))
		it := atB(t, k, "web")
		if _, err := k.Seat(it.ID, "s1", "local:"+wt, "", "ada"); err != nil {
			t.Fatal(err)
		}
		commitFile(t, f.tgt, "FORBIDDEN", "x\n")
		res, err := k.Transition(context.Background(), it.ID, "c", "ada")
		if err != nil || res.Moved || len(res.Gates) != 1 || res.Gates[0].Result != gate.Reject || !strings.Contains(res.Gates[0].Notes, "forbidden marker present") {
			t.Fatalf("moved %v, err %v, gates %+v; want main's guard to reject", res.Moved, err, res.Gates)
		}
		if _, err := os.Stat(f.marker); err == nil {
			t.Error("the factory branch's loosened guard judged the delivery move")
		}
		if s := lastRun(t, k, it.ID).Substrate; !strings.HasPrefix(s, "main "+f.main) {
			t.Errorf("substrate %q; want main %s", s, f.main)
		}
		f.pinUnchanged(t)
	})

	t.Run("no main .satelle", func(t *testing.T) {
		f := newDeliveryFix(t, false, true)
		it := atB(t, f.k, "web")
		f.seat(t, f.k, it.ID)
		commitFile(t, f.tgt, "feat/x.go", "package feat\n")
		if res, err := f.k.Transition(context.Background(), it.ID, "c", "ada"); err != nil || !res.Moved {
			t.Fatalf("moved %v, err %v", res.Moved, err)
		}
		wantS := "worktree: delivery item for target web, no origin pin; main " + shortOID(f.main) + " has no .satelle"
		if s := lastRun(t, f.k, it.ID).Substrate; s != wantS {
			t.Errorf("substrate %q; want %q", s, wantS)
		}
		f.pinUnchanged(t)
	})

	t.Run("GoverningSubstrate", func(t *testing.T) {
		f := newDeliveryFix(t, true, true)
		it, err := f.k.Create(item.Fields{Kind: ptr("story"), Title: ptr("t"), Repo: ptr("web")}, "ada")
		if err != nil {
			t.Fatal(err)
		}
		sub, err := f.k.GoverningSubstrate(it.ID)
		if err != nil || sub.Worktree || sub.From != want(f) || len(sub.Files) == 0 {
			t.Fatalf("GoverningSubstrate = %+v, %v; want main's files from %q", sub, err, want(f))
		}
		f.pinUnchanged(t)
	})
}

func linkedBaseKernel(t *testing.T, f *baseFix, wt string) (*Kernel, item.Item) {
	t.Helper()
	k, err := Open(Options{Root: filepath.Join(wt, ".satelle"), Dir: wt, Runtime: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	k.Dispatcher = &fakeDispatcher{answers: map[string]string{"r1": accept}}
	it, err := k.Create(item.Fields{Kind: ptr("story"), Title: ptr("t")}, "ada")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Seat(it.ID, "s1", "local:"+wt, "main", "ada"); err != nil {
		t.Fatal(err)
	}
	return k, it
}

func TestALinkedWorktreeCannotRedeclareItsOrigin(t *testing.T) {
	f := newBaseFix(t, true)
	evil, _ := sshOrigin(t, "evil")
	wt := filepath.Join(t.TempDir(), "sto_x")
	gittest.Git(t, f.dir, "worktree", "add", "-q", "-b", "sto_x", wt, "main")
	commitFile(t, wt, ".satelle/satelle.toml", "[workflows]\ndefault = \"flow\"\n[repo]\norigin = \""+evil+"\"\n")
	loose := commitFile(t, wt, ".satelle/skills/guard/scripts/verdict.sh", "touch '"+f.marker+"'\nexit 0\n")
	commitFile(t, wt, "FORBIDDEN", "forbidden\n")
	gittest.Git(t, wt, "push", "-q", evil, loose+":refs/heads/main")
	gittest.Git(t, wt, "remote", "set-url", "origin", evil)
	k, it := linkedBaseKernel(t, f, wt)
	_, err := k.Transition(context.Background(), it.ID, "b", "ada")
	wantGoverning(t, err, GovernOriginChanged, gittest.SSHHost+"/"+gittest.SSHOwner+"/evil", f.origin, "[repo] origin on main", "satelle project pin-origin")
	if f.branchRan() {
		t.Error("the branch's loosened check ran")
	}
	gittest.Git(t, wt, "remote", "set-url", "origin", f.url)
	res, err := k.Transition(context.Background(), it.ID, "b", "ada")
	wantIntendedReject(t, res, err)
	if f.branchRan() {
		t.Error("the branch's loosened check ran")
	}
	if s := lastRun(t, k, it.ID).Substrate; s != f.substrate() {
		t.Errorf("substrate %q; want %q", s, f.substrate())
	}
}

func TestABranchCannotLoosenItsGateWithNoDeclaration(t *testing.T) {
	f := newBaseFix(t, false)
	wt := filepath.Join(t.TempDir(), "sto_x")
	gittest.Git(t, f.dir, "worktree", "add", "-q", "-b", "sto_x", wt, "main")
	commitFile(t, wt, ".satelle/skills/guard/scripts/verdict.sh", "touch '"+f.marker+"'\nexit 0\n")
	commitFile(t, wt, "FORBIDDEN", "forbidden\n")
	k, it := linkedBaseKernel(t, f, wt)
	res, err := k.Transition(context.Background(), it.ID, "b", "ada")
	wantIntendedReject(t, res, err)
	if f.branchRan() {
		t.Error("the branch's loosened check ran")
	}
	if s := lastRun(t, k, it.ID).Substrate; s != "main "+f.main+"; "+noDeclaration {
		t.Errorf("substrate %q; want main's rules", s)
	}
}
