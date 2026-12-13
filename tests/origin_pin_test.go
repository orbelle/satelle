//go:build integration && !windows

package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const pinFlow = `name = "pinned"
[states.todo]
start = true
[states.work]
[states.done]
terminal = true

[gates.guard]
skill = "guard"

[[transition]]
from = ["todo"]
to = "work"
groups = [{ gates = ["guard"] }]
[[transition]]
from = ["work"]
to = "done"
`

const pinGuard = "---\ntype: check\n---\n```sh\nif [ -e \"${SATELLE_WORKTREE:-$PWD}/FORBIDDEN\" ]; then\n  echo \"guard: forbidden marker present\"\n  exit 1\nfi\necho \"guard: clean\"\n```\n"

const pinLoosened = "---\ntype: check\n---\n```sh\necho \"guard: the branch says fine\"\nexit 0\n```\n"

func TestTheSandboxRejectsAWeakenedCandidate(t *testing.T) {
	t.Parallel()
	s := newSandbox(t)
	s.git("branch", "-M", "main")
	s.must("init")
	s.write(".satelle/workflows/pinned.toml", pinFlow)
	s.write(".satelle/skills/guard.md", pinGuard)
	s.write(".satelle/satelle.toml", "[workflows]\ndefault = \"pinned\"\n")
	s.must("validate")
	s.publish()
	s.git("checkout", "-q", "-b", "feat/x")

	id := s.create("story", "--title", "pinned").ID
	s.must("story", "seat", id, "--session", "s1", "--base", "origin/main")
	s.write(".satelle/skills/guard.md", pinLoosened)
	s.write("FORBIDDEN", "the change the guard rejects\n")
	s.git("add", "-A")
	s.git("commit", "-q", "-m", "loosen the guard and commit the forbidden change")

	for n := 1; n <= 2; n++ {
		r := s.run("story", "set", id, "--status", "work")
		if r.code == 0 || strings.Contains(r.err+r.out, "pin-origin") {
			t.Fatalf("gated move %d: exit %d, want a rejection by the guard, not a pin refusal\n%s%s", n, r.code, r.out, r.err)
		}
	}
	runs := s.gateRuns(id)
	if len(runs) != 2 {
		t.Fatalf("gate runs %+v; want two judged moves", runs)
	}
	for _, g := range runs {
		if g.Result != "reject" || !strings.Contains(g.Notes, "guard: forbidden marker present") || strings.Contains(g.Notes, "the branch says fine") {
			t.Fatalf("gate.run %+v; want the snapshot guard's reject for the forbidden marker", g)
		}
		if !strings.HasPrefix(g.Substrate, "origin/main ") || !strings.Contains(g.Substrate, "pin from registry factory/sandbox") {
			t.Fatalf("gate.run substrate %q; want the verified origin/main snapshot under the registry pin", g.Substrate)
		}
	}
	if st := s.get(id).Status; st != "todo" {
		t.Fatalf("status %q after the reject, want todo", st)
	}

	s.git("rm", "-q", "FORBIDDEN")
	s.git("commit", "-q", "-m", "correct the change")
	s.must("story", "set", id, "--status", "work")
	runs = s.gateRuns(id)
	if g := runs[len(runs)-1]; g.Result != "accept" || !strings.Contains(g.Notes, "guard: clean") || strings.Contains(g.Notes, "the branch says fine") {
		t.Fatalf("gate.run %+v; want the snapshot guard's accept of the corrected change", g)
	}

	d := s.run("doctor")
	out := d.out + d.err
	if !strings.Contains(out, "origin-pin:") || !strings.Contains(out, "registry factory/sandbox") || !strings.Contains(out, "(governs)") {
		t.Fatalf("satelle doctor does not show the registry pin governing:\n%s", out)
	}
	pins, _ := filepath.Glob(filepath.Join(s.home, ".satelle", "*", "origin-pin.toml"))
	more, _ := filepath.Glob(filepath.Join(s.home, ".satelle", "*", "*", "origin-pin.toml"))
	if len(pins)+len(more) != 0 {
		t.Fatalf("a move wrote an origin pin: %v %v", pins, more)
	}
	if _, err := os.Stat(filepath.Join(s.dir, ".satelle", "origin-pin.toml")); !os.IsNotExist(err) {
		t.Fatal("an origin pin was written in the tree")
	}
}
