//go:build !windows

package scripts_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type auditFixture struct {
	base, root, sub, other, factory, part, empty, file, pwnedSkill string
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newAuditFixture(t *testing.T) auditFixture {
	t.Helper()
	base := t.TempDir()
	fx := auditFixture{
		base:    base,
		root:    filepath.Join(base, "tree"),
		sub:     filepath.Join(base, "sub"),
		other:   filepath.Join(base, "other"),
		factory: filepath.Join(base, "factory"),
		empty:   filepath.Join(base, "empty"),
		file:    filepath.Join(base, "afile"),
	}
	fx.part = filepath.Join(fx.factory, "repos", "satelle")
	fx.pwnedSkill = filepath.Join(fx.factory, "skills", "$(touch pwned).md")
	script, err := os.ReadFile("audit-literals.sh")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(fx.root, "scripts", "audit-literals.sh"), string(script))
	writeFile(t, filepath.Join(fx.root, "cmd", "c", "c.go"), "package c\n")
	writeFile(t, filepath.Join(fx.sub, "workflows", "w.toml"), "[states.plantedstate]\n")
	writeFile(t, filepath.Join(fx.other, "workflows", "w.toml"), "[states.otherstate]\n")
	writeFile(t, filepath.Join(fx.factory, "repos.toml"), "")
	writeFile(t, filepath.Join(fx.factory, "satelle.toml"), "")
	writeFile(t, filepath.Join(fx.part, "workflows", "w.toml"), "[states.plantedstate]\n\n[gates.g]\nskill = \"plantedskill\"\n")
	writeFile(t, filepath.Join(fx.factory, "skills", "sharedonly.md"), "")
	writeFile(t, filepath.Join(fx.factory, "skills", "dirskill", "SKILL.md"), "")
	writeFile(t, fx.pwnedSkill, "")
	writeFile(t, fx.file, "")
	if err := os.MkdirAll(fx.empty, 0o755); err != nil {
		t.Fatal(err)
	}
	return fx
}

func (fx auditFixture) literals(t *testing.T, names ...string) {
	t.Helper()
	var b strings.Builder
	b.WriteString("package p\n\nvar X = []string{")
	for _, n := range names {
		b.WriteString(strconv.Quote(n) + ", ")
	}
	b.WriteString("}\n")
	writeFile(t, filepath.Join(fx.root, "internal", "p", "p.go"), b.String())
}

func runAudit(t *testing.T, fx auditFixture, env ...string) (int, string, string) {
	t.Helper()
	cmd := exec.Command("sh", filepath.Join(fx.root, "scripts", "audit-literals.sh"))
	cmd.Dir = fx.root
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "SATELLE_SUBSTRATE=") || strings.HasPrefix(kv, "SATELLE_SUBSTRATE_DIR=") {
			continue
		}
		cmd.Env = append(cmd.Env, kv)
	}
	cmd.Env = append(cmd.Env, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0, stdout.String(), stderr.String()
	case errors.As(err, &ee):
		return ee.ExitCode(), stdout.String(), stderr.String()
	default:
		t.Fatalf("run audit-literals: %v", err)
		return -1, "", ""
	}
}

func namesChecked(t *testing.T, out string) int {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if rest, ok := strings.CutPrefix(line, "names checked: "); ok {
			n, err := strconv.Atoi(strings.TrimSpace(rest))
			if err != nil {
				t.Fatalf("names checked line %q: %v", line, err)
			}
			return n
		}
	}
	t.Fatalf("no names checked line in %q", out)
	return 0
}

const auditClean = "no Go string literal names this repo's workflow"

func TestAuditLiteralsReadsTheSubstrateGiven(t *testing.T) {
	fx := newAuditFixture(t)
	fx.literals(t, "plantedstate")
	cases := []struct {
		name string
		env  []string
		want int
	}{
		{"SATELLE_SUBSTRATE names the planted substrate", []string{"SATELLE_SUBSTRATE=" + fx.sub}, 1},
		{"SATELLE_SUBSTRATE names another substrate", []string{"SATELLE_SUBSTRATE=" + fx.other}, 0},
		{"gate check reads repos/satelle", []string{"SATELLE_SUBSTRATE_DIR=" + fx.factory}, 1},
		{"SATELLE_SUBSTRATE wins over SATELLE_SUBSTRATE_DIR", []string{"SATELLE_SUBSTRATE=" + fx.other, "SATELLE_SUBSTRATE_DIR=" + fx.base}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, out, errOut := runAudit(t, fx, c.env...)
			if code != c.want {
				t.Fatalf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", code, c.want, out, errOut)
			}
			if c.want == 1 && (!strings.Contains(out, "internal/p/p.go:") || !strings.Contains(out, `"plantedstate"`)) {
				t.Fatalf("hit does not name internal/p/p.go and \"plantedstate\":\n%s", out)
			}
			if c.want == 0 && !strings.Contains(out, auditClean) {
				t.Fatalf("clean run does not say %q:\n%s", auditClean, out)
			}
		})
	}
}

func TestAuditLiteralsAuditsSharedRootAndWorkflowSkills(t *testing.T) {
	for _, lit := range []struct {
		name string
		want int
	}{
		{"sharedonly", 1},
		{"dirskill", 1},
		{"plantedskill", 1},
		{"unrelated", 0},
	} {
		for _, mode := range []string{"SATELLE_SUBSTRATE", "SATELLE_SUBSTRATE_DIR"} {
			t.Run(lit.name+"/"+mode, func(t *testing.T) {
				fx := newAuditFixture(t)
				fx.literals(t, lit.name)
				env := "SATELLE_SUBSTRATE=" + fx.part
				if mode == "SATELLE_SUBSTRATE_DIR" {
					env = "SATELLE_SUBSTRATE_DIR=" + fx.factory
				}
				code, out, errOut := runAudit(t, fx, env)
				if code != lit.want {
					t.Fatalf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", code, lit.want, out, errOut)
				}
				if lit.want == 1 && (!strings.Contains(out, "internal/p/p.go:") || !strings.Contains(out, strconv.Quote(lit.name))) {
					t.Fatalf("hit does not name internal/p/p.go and %q:\n%s", lit.name, out)
				}
			})
		}
	}
}

func TestAuditLiteralsDoesNotRunSkillNames(t *testing.T) {
	fx := newAuditFixture(t)
	fx.literals(t, "unrelated")
	env := "SATELLE_SUBSTRATE=" + fx.part
	code, out, errOut := runAudit(t, fx, env)
	if code != 0 || !strings.Contains(out, auditClean) {
		t.Fatalf("exit %d, want 0 and %q\nstdout:\n%s\nstderr:\n%s", code, auditClean, out, errOut)
	}
	if strings.Contains(errOut, "grep:") {
		t.Fatalf("stderr holds a grep error:\n%s", errOut)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{fx.root, fx.base, fx.factory, fx.part, filepath.Join(fx.factory, "skills"), wd} {
		if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
			t.Fatalf("a skill name ran as a command: %s/pwned exists", dir)
		}
	}
	with := namesChecked(t, out)
	if err := os.Remove(fx.pwnedSkill); err != nil {
		t.Fatal(err)
	}
	_, out, _ = runAudit(t, fx, env)
	if without := namesChecked(t, out); with != without+1 {
		t.Fatalf("names checked %d with the $(touch pwned) skill, %d without; want one more", with, without)
	}
}

func TestAuditLiteralsWithoutSubstrateExits2(t *testing.T) {
	fx := newAuditFixture(t)
	fx.literals(t, "unrelated")
	cases := []struct {
		name string
		env  []string
		want string
	}{
		{"neither variable", nil, "SATELLE_SUBSTRATE"},
		{"SATELLE_SUBSTRATE_DIR without repos/satelle", []string{"SATELLE_SUBSTRATE_DIR=" + fx.empty}, "SATELLE_SUBSTRATE"},
		{"SATELLE_SUBSTRATE without workflows", []string{"SATELLE_SUBSTRATE=" + fx.empty}, "holds no workflows"},
		{"SATELLE_SUBSTRATE names a file", []string{"SATELLE_SUBSTRATE=" + fx.file}, "is not a directory"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, out, errOut := runAudit(t, fx, c.env...)
			if code != 2 || !strings.Contains(out+errOut, c.want) {
				t.Fatalf("exit %d, want 2 naming %q\nstdout:\n%s\nstderr:\n%s", code, c.want, out, errOut)
			}
		})
	}
}
