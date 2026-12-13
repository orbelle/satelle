//go:build !windows

package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/remotenode"
)

func probeRemote(secrets string) string {
	return "version = 1\nname = \"probe\"\nprovider = \"docker-local\"\nsatelle_version = \"1.0.0\"\n\n[secrets]\nnames = [" + secrets + "]\n\n[drive]\nkind = \"item\"\n\n[lifecycle]\nscope = \"run\"\n"
}

func fireBase(t *testing.T, branch string) (dir, id string) {
	t.Helper()
	dir = isolate(t)
	must(t, "init")
	writeFile(t, filepath.Join(dir, ".satelle", "remotes", "probe", "remote.toml"), probeRemote(`"A"`))
	pinFixture(t, dir)
	id = createID(t, "story", "create", "--title", "fire")
	gittest.Git(t, dir, "checkout", "-q", "-b", "feat/x")
	writeFile(t, filepath.Join(dir, ".satelle", "remotes", "probe", "remote.toml"), probeRemote(branch))
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "branch remote")
	return dir, id
}

func TestFireSecretsFollowTheSnapshotDefinition(t *testing.T) {
	_, id := fireBase(t, `"A", "EXTRA"`)
	t.Setenv("A", "value-a")
	t.Setenv("EXTRA", "value-extra")
	k, r, err := openKernel()
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	gs, def, _, local, err := governedRemote(k, r, "probe", id)
	if err != nil || !local || gs.Worktree {
		t.Fatalf("governedRemote = %+v local %v, %v", gs, local, err)
	}
	if got := def.Secrets.Names; !slices.Equal(got, []string{"A"}) {
		t.Fatalf("the fire's definition declares %v, want the base's [A]", got)
	}
	s, err := remotenode.TakeSecrets(def, heldThenEnv(nil), r.DataDir)
	if err != nil || !slices.Equal(s.Names, []string{"A"}) || s.Values["A"] != "value-a" {
		t.Fatalf("taken %+v, %v", s, err)
	}
	if _, ok := s.Values["EXTRA"]; ok {
		t.Fatal("a secret only the branch declares was taken")
	}
	if _, _, _, local, err := governedRemote(k, r, "nope", id); local || err != nil {
		t.Fatalf("a remote the base lacks: local %v, %v", local, err)
	}
}

func TestAWorkTreeRemoteCannotWithholdLocatingNames(t *testing.T) {
	dir, id := fireBase(t, `"PATH", "SATELLE_HOME", "GIT_DIR"`)
	t.Setenv("GIT_DIR", filepath.Join(dir, ".git"))
	before := map[string]string{}
	for _, n := range []string{"PATH", "SATELLE_HOME", "GIT_DIR"} {
		before[n] = os.Getenv(n)
	}
	holdFireSecrets("probe")
	for n, v := range before {
		if got := os.Getenv(n); got != v {
			t.Fatalf("%s = %q after holding, want %q", n, got, v)
		}
	}
	k, r, err := openKernel()
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if k.Git == nil || !strings.HasPrefix(k.OriginPinFile, os.Getenv("SATELLE_HOME")) {
		t.Fatalf("the kernel lost git (%v) or its pin %s", k.Git, k.OriginPinFile)
	}
	gs, def, _, _, err := governedRemote(k, r, "probe", id)
	if err != nil || gs.Worktree || !strings.HasPrefix(gs.From, "origin/main ") || !slices.Equal(def.Secrets.Names, []string{"A"}) {
		t.Fatalf("governed %+v def %v, %v", gs, def.Secrets.Names, err)
	}
}
