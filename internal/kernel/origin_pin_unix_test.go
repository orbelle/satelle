//go:build !windows

package kernel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/gittest"
)

func (f *baseFix) wantJudgedFrom(t *testing.T, source string) {
	t.Helper()
	res, err := f.k.Transition(context.Background(), f.it.ID, "b", "ada")
	if err != nil {
		t.Fatal(err)
	}
	if res.Moved || len(res.Gates) != 1 || res.Gates[0].Result != gate.Reject || !strings.Contains(res.Gates[0].Notes, "base guard") {
		t.Fatalf("moved %v, gates %+v; want the base guard to reject", res.Moved, res.Gates)
	}
	runs := f.gateRuns(t)
	if want := "; pin from " + source + ")"; len(runs) == 0 || !strings.HasSuffix(runs[len(runs)-1].Substrate, want) {
		t.Fatalf("gate.run substrate %+v; want it to end %q", runs, want)
	}
	if _, err := os.Stat(OriginPinPath(f.runtime)); !errors.Is(err, os.ErrNotExist) {
		t.Error("a move wrote an origin pin file")
	}
}

func TestTheAutomaticPinSources(t *testing.T) {
	t.Run("registry only", func(t *testing.T) {
		f := newBaseFix(t, true)
		f.wantJudgedFrom(t, "registry factory/base")
	})

	t.Run("only a committed registry change moves the pin", func(t *testing.T) {
		f := newBaseFix(t, true)
		e, _ := sshOrigin(t, "e")
		tracked := filepath.Join(f.factories[0], ".satelle", "repos.toml")
		write(t, tracked, "[repos.base]\norigin = \""+e+"\"\n")
		f.wantJudgedFrom(t, "registry factory/base")
		gittest.Git(t, f.factories[0], "commit", "-q", "-am", "repoint")
		_, err := f.k.Transition(context.Background(), f.it.ID, "b", "ada")
		wantGoverning(t, err, GovernOriginChanged, gittest.SSHHost+"/"+gittest.SSHOwner+"/e", "registry factory/base")
	})

	t.Run("registries that disagree refuse", func(t *testing.T) {
		f := newBaseFix(t, true)
		e, _ := sshOrigin(t, "e")
		f.k.PinSources.Factories = append(f.k.PinSources.Factories, gittest.Factory(t, t.TempDir(), map[string]gittest.Registered{"other": {Origin: e, Path: f.dir}}))
		_, err := f.k.Transition(context.Background(), f.it.ID, "b", "ada")
		f.wantRefusedClean(t, err, GovernPinConflict, "registry factory/base", "registry factory/other", f.origin)
	})

	t.Run("binding only", func(t *testing.T) {
		f := newBaseFix(t, false)
		gittest.Git(t, f.dir, "remote", "set-url", "origin", "https://github.com/orbelle/beta.git")
		f.k.PinSources = PinSources{Bound: true, BindingSlug: "beta", BindingRepos: []string{"Orbelle/Beta"}}
		seam := proveOriginMain
		t.Cleanup(func() { proveOriginMain = seam })
		var dialled string
		proveOriginMain = func(_ gitfacts.Repo, _, url string) (string, string) {
			dialled = url
			return f.main, ""
		}
		f.wantJudgedFrom(t, "binding beta")
		if dialled != "https://github.com/orbelle/beta.git" {
			t.Errorf("the proof dialled %q; want the bound live origin", dialled)
		}
	})

	t.Run("a person's override outranks the registry", func(t *testing.T) {
		f := newBaseFix(t, true)
		if _, _, err := PinOrigin(PinRequest{Runtime: f.runtime, Top: f.dir}); err != nil {
			t.Fatal(err)
		}
		cands, chosen, _, err := f.k.OriginPins(gitfacts.Repo{Dir: f.dir}, f.dir)
		if err != nil || chosen != 0 || len(cands) != 2 || cands[0].Pin.Source != "person" || cands[1].Pin.Source != "registry factory/base" {
			t.Fatalf("OriginPins = %+v, %d, %v; want the person's pin first and governing", cands, chosen, err)
		}
		res, err := f.k.Transition(context.Background(), f.it.ID, "b", "ada")
		if err != nil || res.Moved {
			t.Fatalf("moved %v, err %v", res.Moved, err)
		}
		if s := f.gateRuns(t)[0].Substrate; !strings.HasSuffix(s, "; pin from person)") {
			t.Errorf("substrate %q; want the person's pin", s)
		}
	})

	t.Run("a linked worktree takes its main checkout's registration", func(t *testing.T) {
		f := newBaseFix(t, true)
		linked := filepath.Join(t.TempDir(), "wt")
		gittest.Git(t, f.dir, "worktree", "add", "-q", "-b", "feat/y", linked, "origin/main")
		cands, chosen, _, err := f.k.OriginPins(gitfacts.Repo{Dir: linked}, linked)
		if err != nil || chosen < 0 || cands[chosen].Pin.Source != "registry factory/base" {
			t.Fatalf("OriginPins from a linked worktree = %+v, %d, %v; want the main checkout's registration", cands, chosen, err)
		}
	})

	t.Run("a factory that is the checkout itself contributes nothing", func(t *testing.T) {
		f := newBaseFix(t, false)
		write(t, filepath.Join(f.root, "repos.toml"), "[repos.base]\norigin = \""+f.url+"\"\n")
		write(t, filepath.Join(f.root, "repos.local.toml"), "[repos.base]\npath = \""+f.dir+"\"\n")
		gittest.Git(t, f.dir, "add", ".satelle/repos.toml")
		gittest.Git(t, f.dir, "commit", "-q", "-m", "self registry")
		f.k.PinSources.Factories = []string{f.dir}
		if cands, chosen, _, err := f.k.OriginPins(gitfacts.Repo{Dir: f.dir}, f.dir); err != nil || chosen != -1 || len(cands) != 0 {
			t.Fatalf("OriginPins = %+v, %d, %v; want nothing from the checkout's own registry", cands, chosen, err)
		}
	})
}
