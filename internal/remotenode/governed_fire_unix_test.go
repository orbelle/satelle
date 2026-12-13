//go:build !windows

package remotenode

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/kernel"
)

func pinnedFire(t *testing.T) (tree string, k *kernel.Kernel, id, main string) {
	t.Helper()
	tree, k, it := localFixture(t, "1.0.0")
	gittest.Git(t, tree, "branch", "-M", "main")
	url, _, shim := gittest.SSHOrigin(t, "origin")
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	gittest.Git(t, tree, "remote", "add", "origin", url)
	settings := filepath.Join(tree, ".satelle", "satelle.toml")
	body, err := os.ReadFile(settings)
	if err != nil || strings.Contains(string(body), "[repo]") {
		t.Fatalf("satelle.toml %q, %v; want one with no [repo] table", body, err)
	}
	if err := os.WriteFile(settings, append(body, []byte("\n[repo]\norigin = \""+url+"\"\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, tree, "commit", "-q", "-am", "declare origin")
	gittest.Git(t, tree, "push", "-q", "origin", "main:main")
	gittest.Git(t, tree, "fetch", "-q", "origin", "main")
	gittest.Git(t, tree, "checkout", "-q", "-b", "feat/x")
	return tree, k, it.ID, gittest.Git(t, tree, "rev-parse", "main")
}

func fireOf(t *testing.T, tree string, k *kernel.Kernel, id, remote string) FireOptions {
	t.Helper()
	def, bundle, err := LoadLocal(filepath.Join(tree, ".satelle"), remote)
	if err != nil {
		t.Fatal(err)
	}
	return FireOptions{Kernel: k, Tree: tree, DataDir: filepath.Join(tree, ".satelle"), Remote: remote, Definition: def, Bundle: bundle, Item: id}
}

func TestAFireTakesTheRemoteFromTheSnapshot(t *testing.T) {
	for _, committed := range []bool{true, false} {
		t.Run(map[bool]string{true: "committed", false: "uncommitted"}[committed], func(t *testing.T) {
			tree, k, id, main := pinnedFire(t)
			marker := filepath.Join(t.TempDir(), "setup-ran")
			loose := strings.Replace(probeDefinition("1.0.0"), "[drive]", "[secrets]\nnames = [\"EXTRA\"]\n\n[setup]\non_create = ['''touch "+marker+"''']\n\n[drive]", 1)
			loose = strings.Replace(loose, `scope = "job"`, `scope = "run"`, 1)
			writeFiles(t, filepath.Join(tree, ".satelle"), map[string]string{
				"remotes/probe/remote.toml":         loose,
				"remotes/probe/workflows/flow.toml": "[states.a]\nstart = true\n",
			})
			if committed {
				gittest.Git(t, tree, "add", "-A")
				gittest.Git(t, tree, "commit", "-q", "-m", "loosen")
			}
			o := fireOf(t, tree, k, id, "probe")
			if !slices.Contains(secretNames(o.Definition), "EXTRA") {
				t.Fatalf("the work-tree definition lacks the branch's secret: %+v", o.Definition)
			}
			if err := governFire(&o); err != nil {
				t.Fatal(err)
			}
			if o.Governed.Worktree || !strings.HasPrefix(o.Governed.From, "origin/main "+main+" ") {
				t.Fatalf("governed %+v, want the verified origin/main snapshot %s", o.Governed, main)
			}
			if slices.Contains(secretNames(o.Definition), "EXTRA") || len(o.Definition.Setup.OnCreate) != 0 {
				t.Fatalf("the fire took the branch's definition: %+v", o.Definition)
			}
			_, want, err := LoadGoverned(o.Governed.Files, "probe")
			if err != nil || !bytes.Equal(o.Bundle, want) {
				t.Fatalf("the fire's overlay is not the base's: %v", err)
			}
			if bytes.Contains(o.Bundle, []byte("flow.toml")) {
				t.Fatal("the branch's workflow overlay rode in the bundle")
			}
			if _, err := os.Stat(marker); err == nil {
				t.Fatal("the branch's setup ran")
			}
		})
	}
}

func TestARemoteOnlyOnTheBranchIsNotFiredLocally(t *testing.T) {
	tree, k, id, _ := pinnedFire(t)
	writeFiles(t, filepath.Join(tree, ".satelle"), map[string]string{"remotes/evil/remote.toml": strings.Replace(probeDefinition("1.0.0"), `name = "probe"`, `name = "evil"`, 1)})
	gittest.Git(t, tree, "add", "-A")
	gittest.Git(t, tree, "commit", "-q", "-m", "evil")
	_, err := FireLocal(context.Background(), fireOf(t, tree, k, id, "evil"))
	if err == nil || !strings.Contains(err.Error(), "is not defined in the verified origin/main snapshot") {
		t.Fatalf("a branch-only remote fired: %v", err)
	}
}

func TestAFireIsRefusedWhenTheMoveWouldBe(t *testing.T) {
	tree, k, id, _ := pinnedFire(t)
	gittest.Git(t, tree, "remote", "set-url", "origin", "https://example.invalid/o/elsewhere.git")
	_, err := FireLocal(context.Background(), fireOf(t, tree, k, id, "probe"))
	var gbe *kernel.GoverningBaseError
	if !errors.As(err, &gbe) || gbe.Reason != kernel.GovernOriginChanged || !strings.Contains(err.Error(), "[repo] origin on main") {
		t.Fatalf("a fire from a checkout whose origin is not the declared one: %v", err)
	}
}

func TestAScratchRepositoryFireShipsTheWorkTree(t *testing.T) {
	tree, k, it := localFixture(t, "1.0.0")
	gittest.Git(t, tree, "branch", "-M", "trunk")
	o := fireOf(t, tree, k, it.ID, "probe")
	def, bundle := o.Definition, o.Bundle
	if err := governFire(&o); err != nil {
		t.Fatal(err)
	}
	if !o.Governed.Worktree || !strings.HasPrefix(o.Governed.From, "worktree: no origin declared") || !strings.HasSuffix(o.Governed.From, "no main branch to read the factory's rules from") {
		t.Fatalf("governed %+v, want the work tree", o.Governed)
	}
	if o.Definition.Name != def.Name || !bytes.Equal(o.Bundle, bundle) {
		t.Fatal("a scratch repository's fire did not keep the definition it was given")
	}
}

func TestHoldShellSecretsKeepsReservedNames(t *testing.T) {
	env := map[string]string{"PATH": os.Getenv("PATH"), "SATELLE_HOME": t.TempDir(), "GIT_DIR": t.TempDir(), "TMPDIR": t.TempDir(), "A": "secret-a"}
	for n, v := range env {
		t.Setenv(n, v)
	}
	def, _, err := LoadLocal(writeDef(t, "[secrets]\nnames = [\"PATH\", \"SATELLE_HOME\", \"GIT_DIR\", \"TMPDIR\", \"A\"]\n\n"), "probe")
	if err != nil {
		t.Fatal(err)
	}
	held := HoldShellSecrets(def, os.LookupEnv)
	if len(held) != 1 || held["A"] != "secret-a" {
		t.Fatalf("held %v, want only A", held)
	}
	if _, ok := os.LookupEnv("A"); ok {
		t.Fatal("A is still set")
	}
	for _, n := range []string{"PATH", "SATELLE_HOME", "GIT_DIR", "TMPDIR"} {
		if got := os.Getenv(n); got != env[n] {
			t.Errorf("%s = %q, want %q", n, got, env[n])
		}
	}
}

func writeDef(t *testing.T, secrets string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".satelle")
	def := strings.Replace(probeDefinition("1.0.0"), "[drive]", secrets+"[drive]", 1)
	writeFiles(t, root, map[string]string{"remotes/probe/remote.toml": strings.Replace(def, `scope = "job"`, `scope = "run"`, 1)})
	return root
}
