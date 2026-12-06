//go:build !windows

package kernel

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPartCheckReads(t *testing.T) {
	root := skillRoot(t, skillRepos)
	dir := filepath.Join(root, PartsDir, "x", SkillsDir)
	write(t, filepath.Join(dir, "rd.md"), "---\ntype: check\n---\n```sh\ncat .satelle/x\ntest -f ./.satelle/y\n```\n")
	write(t, filepath.Join(dir, "ok.md"), "---\ntype: check\n---\n```sh\ncat \"$SATELLE_SUBSTRATE_DIR/x\"\n```\n")
	write(t, filepath.Join(dir, "prose.md"), "Prose.\n\n```sh\ncat .satelle/z\n```\n")
	write(t, filepath.Join(root, SkillsDir, "shared-rd.md"), "---\ntype: check\n---\n```sh\ncat .satelle/x\n```\n")
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.PartCheckReads()
	want := []PartCheckRead{
		{Repo: "x", Skill: "rd", File: "skills/rd.md", Line: 5, Path: ".satelle/x", Use: `"$SATELLE_SUBSTRATE_DIR"/'x'`},
		{Repo: "x", Skill: "rd", File: "skills/rd.md", Line: 6, Path: "./.satelle/y", Use: `"$SATELLE_SUBSTRATE_DIR"/'y'`},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if u := cfg.Unresolved()["x"]; len(u) != 0 {
		t.Errorf("part x unresolved: %v", u)
	}
	if s := got[0].String(); !strings.Contains(s, "repos/x/skills/rd.md:5:") || !strings.Contains(s, "SATELLE_SUBSTRATE_DIR") {
		t.Errorf("String() = %q", s)
	}
}

func TestPartCheckReadsSuggestNoCommandForAnUnsafePath(t *testing.T) {
	root := skillRoot(t, skillRepos)
	write(t, filepath.Join(root, PartsDir, "x", SkillsDir, "rd.md"), "---\ntype: check\n---\n```sh\ncat '.satelle/$(id)' '.satelle/`id`' '.satelle/a\x1b'\n```\n")
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.PartCheckReads()
	if len(got) != 3 {
		t.Fatalf("got %+v, want three entries", got)
	}
	for _, r := range got {
		s := r.String()
		if r.Use != "" || !strings.HasSuffix(s, `read the control substrate through "$SATELLE_SUBSTRATE_DIR"`) {
			t.Errorf("entry %+v suggests a command: %q", r, s)
		}
		if strings.ContainsRune(s, 0x1b) {
			t.Errorf("String() carries a raw ESC: %q", s)
		}
	}
	if s := got[2].String(); !strings.Contains(s, `'.satelle/a\x1b'`) {
		t.Errorf("String() = %q, want the ESC escaped inside quotes", s)
	}
}

func TestPartCheckReadsIgnoresCasePatterns(t *testing.T) {
	root := skillRoot(t, skillRepos)
	write(t, filepath.Join(root, PartsDir, "x", SkillsDir, "cp.md"), "---\ntype: check\n---\n```sh\n"+
		"satelle \"$kind\" diff \"$item\" --json | jq -r '.paths[]' | while IFS= read -r p; do\n"+
		"  case \"$p\" in\n"+
		"    .satelle/volatile.toml) continue ;;\n"+
		"    .satelle/repos/*/volatile.toml|.satelle/x) continue ;;\n"+
		"    .satelle/*) ;;\n"+
		"    *) continue ;;\n"+
		"  esac\n"+
		"done\n```\n")
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.PartCheckReads(); len(got) != 0 {
		t.Fatalf("case patterns reported as reads: %+v", got)
	}
}

func TestPartCheckReadsVariableRoot(t *testing.T) {
	root := skillRoot(t, skillRepos)
	write(t, filepath.Join(root, PartsDir, "x", SkillsDir, "rd.md"), "---\ntype: check\n---\n```sh\n"+
		"cat \"$root/.satelle/satelle.toml\"\n"+
		"cat \"$SATELLE_SUBSTRATE_DIR/x\"\n"+
		"cat \"$SATELLE_PROJECT_DIR/.satelle/x\"\n"+
		"cat \"${SATELLE_PROJECT_DIR}/.satelle/x\"\n```\n")
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.PartCheckReads()
	want := PartCheckRead{Repo: "x", Skill: "rd", File: "skills/rd.md", Line: 5, Path: "$root/.satelle/satelle.toml", Use: `"$SATELLE_SUBSTRATE_DIR"/'satelle.toml'`}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("got %+v, want [%+v]", got, want)
	}
	if s := got[0].String(); !strings.Contains(s, "through a shell variable") || !strings.Contains(s, `"$SATELLE_SUBSTRATE_DIR"/'satelle.toml'`) {
		t.Errorf("String() = %q", s)
	}
}

func TestPartCheckReadsIgnoresMessageText(t *testing.T) {
	root := skillRoot(t, skillRepos)
	write(t, filepath.Join(root, PartsDir, "x", SkillsDir, "msg.md"), "---\ntype: check\n---\n```sh\n"+
		"echo \".satelle/x is missing\" >&2\n"+
		"echo missing .satelle/x\n"+
		"printf '%s\\n' .satelle/x\n"+
		"echo \"missing .satelle/x\" >&2\n"+
		"test -f .satelle/y || echo \".satelle/y is missing\"\n```\n")
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.PartCheckReads()
	want := PartCheckRead{Repo: "x", Skill: "msg", File: "skills/msg.md", Line: 9, Path: ".satelle/y", Use: `"$SATELLE_SUBSTRATE_DIR"/'y'`}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("got %+v, want [%+v]", got, want)
	}
}
