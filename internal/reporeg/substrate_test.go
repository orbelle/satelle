package reporeg

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

func TestOwnSubstrate(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("README.md", "r\n")
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-qm", "one")
	state := func(e Entry) string { return OwnSubstrate(dir, e, nil).State }

	if got := state(Entry{}); got != SubstrateUnchecked {
		t.Errorf("no origin/main ref: %s, want %s", got, SubstrateUnchecked)
	}
	write(".satelle/runtime/x", "x\n")
	if got := state(Entry{}); got != SubstrateUnchecked {
		t.Errorf("no origin/main ref with a working-tree .satelle: %s, want %s", got, SubstrateUnchecked)
	}
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	if got := state(Entry{}); got != SubstrateLeftover {
		t.Errorf("untracked .satelle without satelle.toml: %s, want %s", got, SubstrateLeftover)
	}
	write(".satelle/satelle.toml", "x\n")
	if got := state(Entry{}); got != SubstrateLeftover {
		t.Errorf("untracked .satelle with satelle.toml: %s, want %s", got, SubstrateLeftover)
	}
	if err := os.RemoveAll(filepath.Join(dir, ".satelle")); err != nil {
		t.Fatal(err)
	}
	if got := state(Entry{}); got != SubstrateNone {
		t.Errorf("no .satelle: %s, want %s", got, SubstrateNone)
	}
	write(".satelle/satelle.toml", "x\n")
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-qm", "two")
	if got := state(Entry{}); got != SubstrateLeftover {
		t.Errorf("committed on HEAD but not on origin/main: %s, want %s", got, SubstrateLeftover)
	}
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/trunk", "HEAD")
	s := OwnSubstrate(dir, Entry{Base: "trunk"}, nil)
	if s.State != SubstrateTracked || s.Base != "trunk" || s.Dir != filepath.Join(dir, ".satelle") {
		t.Errorf("origin/trunk tracks .satelle: %+v, want tracked on trunk", s)
	}
	if err := os.RemoveAll(filepath.Join(dir, ".satelle")); err != nil {
		t.Fatal(err)
	}
	if got := state(Entry{Base: "trunk"}); got != SubstrateTracked {
		t.Errorf("tracked on origin/trunk with no working-tree copy: %s, want %s", got, SubstrateTracked)
	}
	for _, base := range []string{"-x", "a..b", "main:x", "main^", "main~1", "ma in", "@{u}"} {
		if got := state(Entry{Base: base}); got != SubstrateUnchecked {
			t.Errorf("base %q: %s, want %s", base, got, SubstrateUnchecked)
		}
	}
}

func TestEntryBaseBranch(t *testing.T) {
	if got := (Entry{}).BaseBranch(); got != defaultBase {
		t.Errorf("no base: %q, want %q", got, defaultBase)
	}
	if got := (Entry{Base: "trunk"}).BaseBranch(); got != "trunk" {
		t.Errorf("base trunk: %q", got)
	}
	if ref, ok := (Entry{Base: "release/1"}).RemoteBaseRef(); !ok || ref != "refs/remotes/origin/release/1" {
		t.Errorf("release/1: %q %v", ref, ok)
	}
}
