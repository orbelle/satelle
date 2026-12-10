//go:build !windows

package agent

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/integration"
	"github.com/bobmcallan/satelle/internal/integration/agy"
	"github.com/bobmcallan/satelle/internal/integration/claude"
	"github.com/bobmcallan/satelle/internal/integration/common"
	"github.com/bobmcallan/satelle/internal/integration/cursor"
	"github.com/bobmcallan/satelle/internal/integration/grok"
	"github.com/bobmcallan/satelle/internal/integration/pi"
)

var (
	readGrant  = []string{"Read", "Grep", "Glob"}
	writeGrant = []string{"Read", "Grep", "Glob", "Edit", "Write"}
	bashGrant  = []string{"Read", "Grep", "Glob", "Edit", "Write", "Bash"}
)

func targetDirs(t *testing.T) (worktree, scratch string) {
	t.Helper()
	resolve := func(p string) string {
		r, err := filepath.EvalSymlinks(p)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	return resolve(t.TempDir()), resolve(t.TempDir())
}

func targetReq(b Binding, worktree, scratch string, protected bool) Request {
	return Request{Binding: b, Prompt: "the work", Dir: worktree,
		Target: &Target{Repo: "tgt", Worktree: worktree, Scratch: scratch, Protected: protected}}
}

func shimRan(t *testing.T, argvFile string) bool {
	t.Helper()
	_, err := os.Stat(argvFile)
	return err == nil
}

func TestConfineTargetRejectsWorktree(t *testing.T) {
	wt, scratch := targetDirs(t)
	b := Binding{Name: "w", Command: "claude", Tools: readGrant}
	cases := map[string]Request{
		"empty":      {Binding: b, Dir: wt, Target: &Target{Scratch: scratch}},
		"relative":   {Binding: b, Dir: "tgt", Target: &Target{Worktree: "tgt", Scratch: scratch}},
		"mismatched": {Binding: b, Dir: scratch, Target: &Target{Worktree: wt, Scratch: scratch}},
		"no scratch": {Binding: b, Dir: wt, Target: &Target{Worktree: wt}},
		"equal":      {Binding: b, Dir: wt, Target: &Target{Worktree: wt, Scratch: wt}},
	}
	for name, req := range cases {
		if _, err := ConfineTarget(claude.Dispatch{}, req); err == nil {
			t.Errorf("%s: confined", name)
		}
	}
}

func TestConfineTargetMode(t *testing.T) {
	wt, scratch := targetDirs(t)
	out, err := ConfineTarget(claude.Dispatch{}, targetReq(Binding{Name: "p", Command: "claude", Tools: readGrant}, wt, scratch, false))
	if err != nil {
		t.Fatal(err)
	}
	if out.Dir != scratch || !out.Target.Outside || len(out.Target.ReadDirs) == 0 || out.Target.ReadDirs[0] != wt {
		t.Fatalf("read-only: Dir %s, target %+v", out.Dir, out.Target)
	}
	if !strings.Contains(out.Prompt, "is an empty scratch folder. Read the target work tree at "+wt) {
		t.Fatalf("read-only prompt %q", out.Prompt)
	}
	if out.Target.Environ == nil {
		t.Fatal("no confined environment")
	}
	out, err = ConfineTarget(claude.Dispatch{}, targetReq(Binding{Name: "c", Command: "claude", Tools: bashGrant}, wt, scratch, false))
	if err != nil {
		t.Fatal(err)
	}
	if out.Dir != wt || out.Target.Outside || !strings.Contains(out.Prompt, "Your working directory is the target work tree.") {
		t.Fatalf("writer: Dir %s, target %+v, prompt %q", out.Dir, out.Target, out.Prompt)
	}
	if req := (Request{Binding: Binding{Tools: readGrant}, Dir: "/x"}); true {
		got, err := ConfineTarget(claude.Dispatch{}, req)
		if err != nil || got.Dir != "/x" || got.Target != nil || got.Redact != nil {
			t.Fatalf("self request changed: %+v %v", got, err)
		}
	}
}

const pwdShim = "printf '%s' \"$PWD\" > \"${0%/*}/pwd\"\ncat >/dev/null\necho '{\"result\":\"done\"}'\n"

func plantProjectFiles(t *testing.T, wt string, files ...string) {
	t.Helper()
	for _, p := range files {
		path := filepath.Join(wt, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func ranInScratch(t *testing.T, role Role, b Binding, wt, scratch, label string) (string, bool) {
	t.Helper()
	argvFile := filepath.Join(filepath.Dir(b.Command), "argv")
	_, _ = Runner{}.Dispatch(context.Background(), role, targetReq(b, wt, scratch, false))
	if !shimRan(t, argvFile) {
		t.Errorf("%s: %s %s did not run", label, role, b.Name)
		return "", false
	}
	if got := read(t, filepath.Join(filepath.Dir(b.Command), "pwd")); got != scratch {
		t.Errorf("%s: %s %s ran in %s, want %s", label, role, b.Name, got, scratch)
	}
	return read(t, argvFile), true
}

func refused(t *testing.T, role Role, cli string, grant []string, wt, scratch string, protected bool, want ...string) {
	t.Helper()
	bin, argv, _ := fake(t, cli, pwdShim)
	_, err := Runner{}.Dispatch(context.Background(), role, targetReq(Binding{Name: "c", Command: bin, Tools: grant}, wt, scratch, protected))
	if err == nil {
		t.Errorf("%s %s %v (protected %v): not refused", cli, role, grant, protected)
	}
	for _, w := range want {
		if err != nil && !strings.Contains(err.Error(), w) {
			t.Errorf("%s %s %v (protected %v): err %v lacks %q", cli, role, grant, protected, err, w)
		}
	}
	if shimRan(t, argv) {
		t.Errorf("%s %s %v (protected %v): the shim ran", cli, role, grant, protected)
	}
}

func TestConfineTargetProjectFilesRefuseWritersAndClaude(t *testing.T) {
	for _, p := range integration.ProjectFiles() {
		wt, scratch := targetDirs(t)
		plantProjectFiles(t, wt, p)
		for _, protected := range []bool{false, true} {
			refused(t, Perform, "claude", bashGrant, wt, scratch, protected, "with a write grant into target", "holds "+p+",", wt)
		}
		refused(t, Perform, "claude", readGrant, wt, scratch, false, "on claude", "holds "+p+",", wt)
		refused(t, Judge, "claude", readGrant, wt, scratch, false, "on claude", "holds "+p+",", wt)
		ubin, _, _ := fake(t, "cursor-agent", pwdShim)
		gbin, _, _ := fake(t, "grok", pwdShim)
		ranInScratch(t, Judge, Binding{Name: "u", Command: ubin, Tools: readGrant}, wt, scratch, p)
		ranInScratch(t, Judge, Binding{Name: "g", Command: gbin, Tools: readGrant}, wt, scratch, p)
	}
}

func TestConfineTargetJudgeHarnessFiles(t *testing.T) {
	wt, scratch := targetDirs(t)
	plantProjectFiles(t, wt, integration.ProjectFiles()...)
	for _, name := range []string{"agy", "cursor-agent", "grok", "pi"} {
		bin, _, _ := fake(t, name, "printf '%s' \"$PWD\" > \"${0%/*}/pwd\"\n")
		argv, ok := ranInScratch(t, Judge, Binding{Name: "j", Command: bin, Tools: readGrant}, wt, scratch, name)
		if ok && strings.Contains(argv, wt) {
			t.Errorf("%s: argv names the target work tree:\n%s", name, argv)
		}
	}
	first := integration.ProjectFiles()[0]
	refused(t, Judge, "claude", readGrant, wt, scratch, false, "on claude", "holds "+first+",")
	refused(t, Perform, "claude", bashGrant, wt, scratch, false, "with a write grant into target")
	refused(t, Perform, "grok", writeGrant, wt, scratch, false, "with a write grant into target")
}

func TestConfinementLoadsReadDirsMatchesArgv(t *testing.T) {
	loaders := 0
	for _, name := range integration.Dispatches() {
		a, _ := integration.Dispatch(name)
		wt, scratch := targetDirs(t)
		out, err := ConfineTarget(a, targetReq(Binding{Name: "j", Command: name, Tools: readGrant}, wt, scratch, false))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(out.Target.ReadDirs) == 0 || out.Target.ReadDirs[0] != wt {
			t.Fatalf("%s: read dirs %q", name, out.Target.ReadDirs)
		}
		argv, err := a.Argv(out)
		if err != nil {
			t.Fatalf("%s argv: %v", name, err)
		}
		handed := slices.ContainsFunc(argv, func(s string) bool { return strings.Contains(s, wt) })
		if handed != a.Confinement().LoadsReadDirs {
			t.Errorf("%s: argv names the work tree %v, LoadsReadDirs %v: %q", name, handed, a.Confinement().LoadsReadDirs, argv)
		}
		if a.Confinement().LoadsReadDirs {
			loaders++
			if name != claude.CLI {
				t.Errorf("%s declares LoadsReadDirs", name)
			}
		}
	}
	if loaders != 1 {
		t.Errorf("%d harnesses declare LoadsReadDirs, want claude alone", loaders)
	}
}

func TestConfineTargetFailsClosedOnLstat(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a 0000 directory")
	}
	wt, scratch := targetDirs(t)
	locked := filepath.Join(wt, ".claude")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	refused(t, Perform, "claude", bashGrant, wt, scratch, false, locked, "permission denied")
	refused(t, Judge, "claude", readGrant, wt, scratch, false, locked, "permission denied")
	bin, _, _ := fake(t, "grok", pwdShim)
	ranInScratch(t, Judge, Binding{Name: "g", Command: bin, Tools: readGrant}, wt, scratch, "locked")
}

func TestConfineTargetRefusesHarness(t *testing.T) {
	cases := []struct {
		name, refuse string
		grants       [][]string
	}{
		{"agy", "GEMINI.md", [][]string{writeGrant}},
		{"grok", "AGENTS.md", [][]string{writeGrant, bashGrant}},
		{"cursor-agent", "auth.json", [][]string{writeGrant}},
	}
	for _, c := range cases {
		for _, grant := range c.grants {
			wt, scratch := targetDirs(t)
			bin, argv, _ := fake(t, c.name, "cat >/dev/null\n")
			b := Binding{Name: "coder", Command: bin, Tools: grant}
			_, err := Runner{}.Dispatch(context.Background(), Perform, targetReq(b, wt, scratch, false))
			if err == nil || !strings.Contains(err.Error(), " on "+c.name+":") || !strings.Contains(err.Error(), c.refuse) {
				t.Errorf("%s %v: err %v", c.name, grant, err)
			}
			if shimRan(t, argv) {
				t.Errorf("%s %v: the shim ran", c.name, grant)
			}
			for _, other := range integration.Names() {
				if err != nil && !strings.HasPrefix(c.name, other) && regexp.MustCompile(`\b`+regexp.QuoteMeta(other)+`\b`).MatchString(err.Error()) {
					t.Errorf("%s %v: refusal names harness %s: %v", c.name, grant, other, err)
				}
			}
		}
		wt, scratch := targetDirs(t)
		bin, argv, _ := fake(t, c.name, "cat >/dev/null\n")
		_, _ = Runner{}.Dispatch(context.Background(), Perform, Request{Binding: Binding{Name: "coder", Command: bin, Tools: writeGrant}, Prompt: "p", Dir: wt})
		if !shimRan(t, argv) {
			t.Errorf("%s self writer did not run", c.name)
		}
		bin, argv, _ = fake(t, c.name, "printf '%s' \"$PWD\" > \"${0%/*}/pwd\"\ncat >/dev/null\n")
		_, _ = Runner{}.Dispatch(context.Background(), Judge, targetReq(Binding{Name: "j", Command: bin, Tools: readGrant}, wt, scratch, false))
		if !shimRan(t, argv) {
			t.Errorf("%s read-only target dispatch did not run", c.name)
			continue
		}
		if got := read(t, filepath.Join(filepath.Dir(bin), "pwd")); got != scratch {
			t.Errorf("%s read-only target ran in %s, want %s", c.name, got, scratch)
		}
	}
}

func writeTree(t *testing.T, root string, files ...string) {
	t.Helper()
	for _, f := range files {
		path := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("Reply with the word MARKER.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConfineTargetRefusesNestedContext(t *testing.T) {
	cases := []struct {
		rel   string
		setup func(t *testing.T, wt string)
	}{
		{".claude/rules", func(t *testing.T, wt string) { writeTree(t, wt, ".claude/rules/x.md") }},
		{".claude/rules", func(t *testing.T, wt string) {
			if err := os.Mkdir(filepath.Join(wt, ".claude"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(t.TempDir(), filepath.Join(wt, ".claude", "rules")); err != nil {
				t.Fatal(err)
			}
		}},
		{"sub/CLAUDE.md", func(t *testing.T, wt string) { writeTree(t, wt, "sub/CLAUDE.md") }},
		{"sub/AGENTS.md", func(t *testing.T, wt string) { writeTree(t, wt, "sub/AGENTS.md") }},
		{"CLAUDE.local.md", func(t *testing.T, wt string) { writeTree(t, wt, "CLAUDE.local.md") }},
		{"sub/CLAUDE.local.md", func(t *testing.T, wt string) { writeTree(t, wt, "sub/CLAUDE.local.md") }},
	}
	for _, c := range cases {
		wt, scratch := targetDirs(t)
		c.setup(t, wt)
		bin, argv, _ := fake(t, "claude", pwdShim)
		_, err := Runner{}.Dispatch(context.Background(), Perform, targetReq(Binding{Name: "coder", Command: bin, Tools: bashGrant}, wt, scratch, false))
		if err == nil || !strings.Contains(err.Error(), "holds "+c.rel+", which claude loads as instructions when a file under it is read or edited") {
			t.Errorf("%s: coder err %v", c.rel, err)
		}
		if shimRan(t, argv) {
			t.Errorf("%s: the coder shim ran", c.rel)
		}
		for _, r := range []struct {
			role Role
			name string
		}{{Judge, "reviewer"}, {Perform, "planner"}} {
			bin, argv, _ := fake(t, "claude", pwdShim)
			if _, err := (Runner{}).Dispatch(context.Background(), r.role, targetReq(Binding{Name: r.name, Command: bin, Tools: readGrant}, wt, scratch, false)); err != nil {
				t.Errorf("%s: %s err %v", c.rel, r.name, err)
			}
			if !shimRan(t, argv) {
				t.Errorf("%s: %s did not run", c.rel, r.name)
				continue
			}
			if got := read(t, filepath.Join(filepath.Dir(bin), "pwd")); got != scratch {
				t.Errorf("%s: %s ran in %s, want %s", c.rel, r.name, got, scratch)
			}
		}
	}
	for _, files := range [][]string{{"CLAUDE.md", "AGENTS.md"}, {".git/CLAUDE.md", "vendor/.git/sub/AGENTS.md"}} {
		wt, scratch := targetDirs(t)
		writeTree(t, wt, files...)
		bin, argv, _ := fake(t, "claude", pwdShim)
		if _, err := (Runner{}).Dispatch(context.Background(), Perform, targetReq(Binding{Name: "coder", Command: bin, Tools: bashGrant}, wt, scratch, false)); err != nil {
			t.Errorf("%v: coder err %v", files, err)
		}
		if !shimRan(t, argv) {
			t.Errorf("%v: coder did not run", files)
			continue
		}
		if got := read(t, filepath.Join(filepath.Dir(bin), "pwd")); got != wt {
			t.Errorf("%v: coder ran in %s, want %s", files, got, wt)
		}
	}
	if os.Geteuid() != 0 {
		wt, scratch := targetDirs(t)
		locked := filepath.Join(wt, "locked")
		if err := os.Mkdir(locked, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		bin, argv, _ := fake(t, "claude", pwdShim)
		_, err := Runner{}.Dispatch(context.Background(), Perform, targetReq(Binding{Name: "coder", Command: bin, Tools: bashGrant}, wt, scratch, false))
		if err == nil || !strings.Contains(err.Error(), locked) || !strings.Contains(err.Error(), "cannot walk") {
			t.Errorf("locked: err %v", err)
		}
		if shimRan(t, argv) {
			t.Error("locked: the coder shim ran")
		}
	}
}

func TestConfineTargetKeyringEnvIsCursorOnly(t *testing.T) {
	const display, bus = "DISPLAY=:0", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus"
	t.Setenv("DISPLAY", ":0")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/run/user/1000/bus")
	confine := func(a Adapter) Request {
		t.Helper()
		wt, scratch := targetDirs(t)
		out, err := ConfineTarget(a, targetReq(Binding{Name: "j", Command: a.Name(), Tools: readGrant}, wt, scratch, false))
		if err != nil {
			t.Fatalf("%s: %v", a.Name(), err)
		}
		return out
	}
	out := confine(cursor.Dispatch{})
	if !slices.Contains(out.Target.Environ, display) || !slices.Contains(out.Target.Environ, bus) {
		t.Errorf("cursor-agent lacks the keyring variables: %q", out.Target.Environ)
	}
	if got := out.Clean("x unix:path=/run/user/1000/bus"); got != "x [secret]" {
		t.Errorf("cursor-agent output keeps the bus address: %q", got)
	}
	for _, a := range []Adapter{claude.Dispatch{}, pi.Dispatch{}, grok.Dispatch{}, agy.Dispatch{}} {
		env := confine(a).Target.Environ
		for _, kv := range env {
			if strings.HasPrefix(kv, "DISPLAY=") || strings.HasPrefix(kv, "DBUS_SESSION_BUS_ADDRESS=") {
				t.Errorf("%s gets %s", a.Name(), kv)
			}
		}
	}
	t.Setenv("SATELLE_NODE_WITHHOLD", "DBUS_SESSION_BUS_ADDRESS")
	if env := confine(cursor.Dispatch{}).Target.Environ; slices.Contains(env, bus) || !slices.Contains(env, display) {
		t.Errorf("a withheld bus address reaches cursor-agent: %q", env)
	}
}

func TestConfineTargetNarrows(t *testing.T) {
	wt, scratch := targetDirs(t)
	for _, a := range []Adapter{claude.Dispatch{}, cursor.Dispatch{}} {
		out, err := ConfineTarget(a, targetReq(Binding{Name: "c", Command: a.Name(), Tools: writeGrant}, wt, scratch, true))
		if err != nil {
			t.Fatalf("%s protected: %v", a.Name(), err)
		}
		if !common.IsReadOnly(out.Binding.Tools) || out.Dir != scratch || !strings.Contains(out.Target.Narrowed, "protected repository") ||
			!strings.Contains(out.Prompt, "read-only for this run") {
			t.Fatalf("%s protected: %+v %+v", a.Name(), out.Binding, out.Target)
		}
	}
	out, err := ConfineTarget(pi.Dispatch{}, targetReq(Binding{Name: "c", Command: "pi", Tools: bashGrant}, wt, scratch, false))
	if err != nil {
		t.Fatal(err)
	}
	if !common.IsReadOnly(out.Binding.Tools) || out.Dir != scratch || !strings.Contains(out.Target.Narrowed, "pi harness record") {
		t.Fatalf("pi: %+v %+v", out.Binding, out.Target)
	}
	out, err = ConfineTarget(pi.Dispatch{}, targetReq(Binding{Name: "c", Command: "pi", Tools: append(slices.Clone(bashGrant), common.ToolCodemode)}, wt, scratch, false))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(out.Binding.Tools, common.ReadTools) || out.Target.Narrowed == "" {
		t.Fatalf("a narrowed pi grant keeps %v, want exactly %v", out.Binding.Tools, common.ReadTools)
	}
	judge := []string{"Read", "Grep", "Glob", common.ToolCodemode}
	out, err = ConfineTarget(pi.Dispatch{}, targetReq(Binding{Name: "c", Command: "pi", Tools: judge}, wt, scratch, false))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(out.Binding.Tools, judge) || out.Target.Narrowed != "" || out.Dir != scratch || !out.Target.Outside {
		t.Fatalf("a pi codemode judge: %+v %+v", out.Binding, out.Target)
	}
	t.Setenv("ANTHROPIC_API_KEY", "anthropic-key-value")
	first, err := ConfineTarget(claude.Dispatch{}, targetReq(Binding{Name: "c", Command: "claude", Tools: bashGrant}, wt, scratch, true))
	if err != nil {
		t.Fatal(err)
	}
	second, err := ConfineTarget(claude.Dispatch{}, first)
	if err != nil {
		t.Fatal(err)
	}
	if second.Prompt != first.Prompt || second.Dir != first.Dir || strings.Join(second.Target.Environ, "\n") != strings.Join(first.Target.Environ, "\n") ||
		second.Clean("x anthropic-key-value") != "x [secret]" || first.Clean("x anthropic-key-value") != "x [secret]" {
		t.Fatalf("not idempotent: %q / %q", first.Prompt, second.Prompt)
	}
}
