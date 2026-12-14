package workflow

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeSkillFile(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestIsFraming(t *testing.T) {
	for name, tc := range map[string]struct {
		text string
		want bool
	}{
		"a framing principle":       {"---\ntype: principle\nframing: true\ndescription: d\n---\n\nbody\n", true},
		"a quoted marker":           {"---\ntype: principle\nframing: \"true\"\n---\n", true},
		"a skill with the marker":   {"---\ntype: skill\nframing: true\n---\n\nbody\n", false},
		"another value":             {"---\ntype: principle\nframing: yes\n---\n", false},
		"a principle with no key":   {"---\ntype: principle\n---\n", false},
		"the marker with no type":   {"---\nframing: true\n---\n", false},
		"no frontmatter":            {"type: principle\nframing: true\n", false},
		"the marker below the body": {"---\ntype: principle\n---\n\nframing: true\n", false},
	} {
		sk, err := ParseSkill("f", tc.text)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := sk.IsFraming(); got != tc.want {
			t.Errorf("%s: IsFraming %v, want %v", name, got, tc.want)
		}
	}
}

func TestLoadSkillsDirectories(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	writeSkillFile(t, dir, "flat.md", "---\nname: flat\ntype: skill\ndescription: single file\n---\n\nflat body\n")
	writeSkillFile(t, dir, "dir-check/SKILL.md", "---\nname: dir-check\ntype: check\ndescription: directory check\n---\n\n# Check\n\n```sh\nsh scripts/run.sh\n```\n")
	writeSkillFile(t, dir, "dir-check/scripts/run.sh", "echo ok\n")
	writeSkillFile(t, dir, "dir-prose/SKILL.md", "---\nname: dir-prose\ntype: skill\ndescription: directory prose\n---\n\nFollow the rubric.\n")
	writeSkillFile(t, dir, "empty-sub/notes.md", "---\nname: empty-sub\ntype: skill\n---\n\nnot a skill\n")
	writeSkillFile(t, dir, "testdata/SKILL.md", "---\nname: testdata\ntype: skill\n---\n\nignored\n")

	got, err := LoadSkills(dir)
	if err != nil {
		t.Fatalf("LoadSkills: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("loaded %d skills (%v), want 3", len(got), got)
	}
	flat := got["flat"]
	if flat.IsDir() || flat.Dir != "" || flat.Path != filepath.Join(dir, "flat.md") {
		t.Errorf("flat skill: %+v", flat)
	}
	dc := got["dir-check"]
	if !dc.IsDir() || dc.Name != "dir-check" || dc.Dir != filepath.Join(dir, "dir-check") || dc.Path != filepath.Join(dir, "dir-check", SkillFile) {
		t.Errorf("dir-check paths: %+v", dc)
	}
	if !dc.IsCheck() || dc.Meta[KeyDescription] != "directory check" || dc.Script != "sh scripts/run.sh\n" {
		t.Errorf("dir-check parsed fields: %+v", dc)
	}
	dp := got["dir-prose"]
	if !dp.IsDir() || dp.IsCheck() || dp.Dir != filepath.Join(dir, "dir-prose") || !strings.Contains(dp.Body, "Follow the rubric.") {
		t.Errorf("dir-prose: %+v", dp)
	}
	if _, ok := got["empty-sub"]; ok {
		t.Error("subdirectory without SKILL.md was loaded as a skill")
	}
	if _, ok := got["testdata"]; ok {
		t.Error("testdata directory was loaded as a skill")
	}
}

func TestLoadSkillsStrict(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	writeSkillFile(t, dir, "flat.md", "---\ntype: skill\n---\n\nflat body\n")
	writeSkillFile(t, dir, "dir-check/SKILL.md", "---\ntype: check\n---\n\n```sh\nsh scripts/run.sh\n```\n")
	writeSkillFile(t, dir, "dir-check/scripts/run.sh", "echo ok\n")
	writeSkillFile(t, dir, "empty-sub/notes.md", "not a skill\n")
	writeSkillFile(t, dir, "testdata/SKILL.md", "ignored\n")
	writeSkillFile(t, dir, "README.md", "readme\n")
	loose, err := LoadSkills(dir)
	if err != nil {
		t.Fatal(err)
	}
	strict, err := LoadSkillsStrict(dir, os.ReadFile)
	if err != nil || !reflect.DeepEqual(loose, strict) {
		t.Fatalf("strict load %+v %v, want %+v", strict, err, loose)
	}
	if got, err := LoadSkillsStrict(filepath.Join(dir, "absent"), os.ReadFile); err != nil || len(got) != 0 {
		t.Errorf("absent dir: %v %v", got, err)
	}

	outside := t.TempDir()
	writeSkillFile(t, outside, "secret.md", "SECRET\n")
	for _, c := range []struct{ at, want string }{
		{"linked.md", `skills: "linked.md" is not a regular file or directory`},
		{"dir-check/scripts/more.sh", `skills/dir-check: "scripts/more.sh" is not a regular file or directory`},
	} {
		at := filepath.Join(dir, filepath.FromSlash(c.at))
		if err := os.Symlink(filepath.Join(outside, "secret.md"), at); err != nil {
			t.Skip(err)
		}
		got, err := LoadSkillsStrict(dir, os.ReadFile)
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), outside) {
			t.Errorf("link %s: %v", c.at, err)
		}
		if _, ok := got["linked"]; ok {
			t.Errorf("link %s loaded", c.at)
		}
		if err := os.Remove(at); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "skills")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	if _, err := LoadSkillsStrict(link, os.ReadFile); err == nil || err.Error() != "skills: not a directory" {
		t.Errorf("linked skills dir: %v", err)
	}
	failing := func(string) ([]byte, error) { return nil, errors.New("not a regular file") }
	if _, err := LoadSkillsStrict(dir, failing); err == nil || !strings.Contains(err.Error(), "skills/flat.md: not a regular file") || strings.Contains(err.Error(), dir) {
		t.Errorf("read error: %v", err)
	}
}

func TestLoadSkillsDuplicate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	writeSkillFile(t, dir, "dup.md", "---\nname: dup\ntype: skill\ndescription: file\n---\n\nfile\n")
	writeSkillFile(t, dir, "dup/SKILL.md", "---\nname: dup\ntype: skill\ndescription: dir\n---\n\ndir\n")

	got, err := LoadSkills(dir)
	if err == nil {
		t.Fatal("LoadSkills accepted duplicate skill")
	}
	msg := err.Error()
	for _, want := range []string{"dup", "skills/dup.md", "skills/dup/SKILL.md"} {
		if !strings.Contains(msg, want) {
			t.Errorf("duplicate error %q lacks %q", msg, want)
		}
	}
	if _, ok := got["dup"]; !ok {
		t.Error("duplicate skill was dropped from map instead of retained")
	}
}

func TestSkillDirPathProblemsMissing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	writeSkillFile(t, dir, "good/SKILL.md", "---\nname: good\ntype: check\ndescription: ok\n---\n\nUse `scripts/run.sh` with `assets/rules.txt` and `scripts/<file>`.\n\n```sh\nsh scripts/run.sh assets/rules.txt\n# scripts/commented.sh\n```\n")
	writeSkillFile(t, dir, "good/scripts/run.sh", "exit 0\n")
	writeSkillFile(t, dir, "good/assets/rules.txt", "ok\n")

	writeSkillFile(t, dir, "missing/SKILL.md", "---\nname: missing\ntype: check\ndescription: bad\n---\n\nRun `scripts/prose-missing.sh` and read `assets/prose-missing.txt`.\nIgnore `scripts/<placeholder>` and `scripts/` and `assets/`.\n\n```sh\nsh scripts/sh-missing.sh assets/sh-missing.txt\n```\n")

	writeSkillFile(t, dir, "flat.md", "---\nname: flat\ntype: check\ndescription: single file\n---\n\nRun `scripts/repo-level.sh`.\n\n```sh\nsh scripts/repo-level.sh\n```\n")

	got, err := LoadSkills(dir)
	if err != nil {
		t.Fatalf("LoadSkills: %v", err)
	}
	if probs := got["good"].Problems(); len(probs) != 0 {
		t.Errorf("good skill problems: %v", probs)
	}
	if probs := got["flat"].Problems(); len(probs) != 0 {
		t.Errorf("single-file skill problems: %v", probs)
	}
	probs := got["missing"].Problems()
	joined := errors.Join(probs...).Error()
	for _, want := range []string{
		"skill missing:",
		"scripts/prose-missing.sh",
		"assets/prose-missing.txt",
		"scripts/sh-missing.sh",
		"assets/sh-missing.txt",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing problems lack %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "<placeholder>") {
		t.Errorf("placeholder was reported:\n%s", joined)
	}
	if len(probs) != 4 {
		t.Errorf("got %d missing problems, want 4:\n%s", len(probs), joined)
	}
}

func TestSkillDirPathProblemsForeign(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	writeSkillFile(t, dir, "self-ok/SKILL.md", "---\nname: self-ok\ntype: check\ndescription: ok\n---\n\nAfter this, follow `.satelle/skills/other/SKILL.md` and run `scripts/own.sh`.\n\n```sh\nsh scripts/own.sh\n```\n")
	writeSkillFile(t, dir, "self-ok/scripts/own.sh", "exit 0\n")

	writeSkillFile(t, dir, "foreign/SKILL.md", "---\nname: foreign\ntype: check\ndescription: bad\n---\n\nSee `.satelle/scripts/shared.sh`, `.satelle/skills/other/scripts/run.sh`, `skills/other/assets/data.txt`, `../other/scripts/run.sh`, `scripts/../../other/scripts/run.sh`.\n\n```sh\ncat .satelle/skills/other/SKILL.md\n```\n")

	got, err := LoadSkills(dir)
	if err != nil {
		t.Fatalf("LoadSkills: %v", err)
	}
	if probs := got["self-ok"].Problems(); len(probs) != 0 {
		t.Errorf("self-ok skill problems: %v", probs)
	}
	probs := got["foreign"].Problems()
	joined := errors.Join(probs...).Error()
	for _, want := range []string{
		".satelle/scripts/shared.sh",
		".satelle/skills/other/scripts/run.sh",
		"skills/other/assets/data.txt",
		"../other/scripts/run.sh",
		"scripts/../../other/scripts/run.sh",
		".satelle/skills/other/SKILL.md",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("foreign problems lack %q:\n%s", want, joined)
		}
	}
	for _, p := range probs {
		if !strings.Contains(p.Error(), "skill foreign:") || !strings.Contains(p.Error(), "not its own") {
			t.Errorf("unexpected foreign error wording: %v", p)
		}
	}
	if len(probs) != 6 {
		t.Errorf("got %d foreign problems, want 6:\n%s", len(probs), joined)
	}
}

func TestShellBlockLinesReturnsShellFenceLinesWithFileLineNumbers(t *testing.T) {
	text := "---\nname: x\n---\n```sh\na 1\n```\n```toml\nb = 2\n```\n```bash\nc 3\n```\n````check\nd \"4 5\" # e\n````\n"
	got := ShellBlockLines(text)
	want := []ShellLine{{Line: 5, Words: []string{"a", "1"}}, {Line: 11, Words: []string{"c", "3"}}, {Line: 14, Words: []string{"d", "4 5"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ShellBlockLines = %+v, want %+v", got, want)
	}
}

func TestShellScriptLinesSkipsQuotedHeredocBodies(t *testing.T) {
	text := "cat <<'EOF'\nquoted body\nEOF\na 5\ncat <<-\"X\" <<\\Y\n\tq1\n\tX\nq2\nY\ncat <<Z\nopen body\nZ\necho a<<<b\nc 15"
	var got []int
	for _, l := range ShellScriptLines(text) {
		got = append(got, l.Line)
	}
	want := []int{1, 4, 5, 10, 11, 13, 14}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ShellScriptLines lines = %v, want %v", got, want)
	}
}

func TestShellBlockLinesSkipsAQuotedHeredocBodyInsideAFence(t *testing.T) {
	text := "```sh\ncat <<'EOF'\nbody\n```\n```sh\nb 6\n```\n"
	got := ShellBlockLines(text)
	want := []ShellLine{{Line: 2, Words: []string{"cat", "EOF"}}, {Line: 6, Words: []string{"b", "6"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ShellBlockLines = %+v, want %+v", got, want)
	}
}

func TestCheckScriptArgsReadsTheBlockTheCheckRuns(t *testing.T) {
	text := "---\ntype: check\n---\n\n```check\ncat .satelle/x\n```\n\nProse.\n\n```sh\ncat .satelle/y\n```\n"
	got := wordLines(CheckScriptArgs(text))
	want := []ShellLine{{Line: 6, Words: []string{"cat", ".satelle/x"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CheckScriptArgs words = %+v, want %+v", got, want)
	}
	s, err := ParseSkill("c", text)
	if err != nil || s.Script != "cat .satelle/x\n" {
		t.Fatalf("ParseSkill Script = %q, %v", s.Script, err)
	}
	got = wordLines(CheckScriptArgs("intro\n```sh\ncat .satelle/x\n```\n"))
	want = []ShellLine{{Line: 3, Words: []string{"cat", ".satelle/x"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CheckScriptArgs words without frontmatter = %+v, want %+v", got, want)
	}
}

func TestCheckScriptArgsNamesTheCommand(t *testing.T) {
	type arg struct{ text, cmd string }
	for _, c := range []struct {
		block string
		want  []arg
	}{
		{"echo \".satelle/x is missing\" >&2\n", []arg{{"echo", ""}, {".satelle/x is missing", "echo"}, {"2", ""}}},
		{"printf '%s\\n' .satelle/x\n", []arg{{"printf", ""}, {"%s\\n", "printf"}, {".satelle/x", "printf"}}},
		{"test -f .satelle/y || echo .satelle/y\n", []arg{{"test", ""}, {"-f", "test"}, {".satelle/y", "test"}, {"echo", ""}, {".satelle/y", "echo"}}},
		{"x=$(echo .satelle/x)\n", []arg{{"x=$", ""}, {"echo", ""}, {".satelle/x", "echo"}}},
		{"echo \"$(cat .satelle/x)\"\n", []arg{{"echo", ""}, {"cat", ""}, {".satelle/x", "cat"}}},
		{"FOO=1 echo .satelle/x\n", []arg{{"FOO=1", ""}, {"echo", ""}, {".satelle/x", "echo"}}},
		{"if test -f .satelle/x; then echo .satelle/x; fi\n", []arg{{"if", ""}, {"test", ""}, {"-f", "test"}, {".satelle/x", "test"}, {"then", ""}, {"echo", ""}, {".satelle/x", "echo"}, {"fi", ""}}},
		{"cat <<EOF\necho .satelle/x\nEOF\n", []arg{{"cat", ""}, {"EOF", ""}, {"echo", ""}, {".satelle/x", ""}}},
	} {
		var got []arg
		for _, l := range CheckScriptArgs(checkText(c.block)) {
			for _, a := range l.Args {
				got = append(got, arg{a.Text, a.Command})
			}
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("CheckScriptArgs(%q) = %q, want %q", c.block, got, c.want)
		}
	}
}

const caseLoopBlock = "while IFS= read -r p; do\n  case \"$p\" in\n    .satelle/volatile.toml) continue ;;\n    .satelle/repos/*/volatile.toml|.satelle/x) continue ;;\n    .satelle/*) ;;\n    *) continue ;;\n  esac\ndone\n"

func checkText(block string) string {
	return "---\ntype: check\n---\n```sh\n" + block + "```\n"
}

func wordLines(lines []ShellArgLine) []ShellLine {
	var out []ShellLine
	for _, l := range lines {
		var words []string
		for _, a := range l.Args {
			words = append(words, a.Text)
		}
		out = append(out, ShellLine{Line: l.Line, Words: words})
	}
	return out
}

func wordsWith(lines []ShellLine, prefix string) []string {
	var out []string
	for _, l := range lines {
		for _, w := range l.Words {
			if strings.HasPrefix(w, prefix) {
				out = append(out, w)
			}
		}
	}
	return out
}

func TestCheckScriptArgsDropsCasePatternWords(t *testing.T) {
	lines := wordLines(CheckScriptArgs(checkText(caseLoopBlock)))
	if got := wordsWith(lines, ".satelle/"); len(got) != 0 {
		t.Errorf("case-pattern words kept: %v", got)
	}
	want := map[int][]string{7: {"continue"}, 8: {"continue"}, 10: {"continue"}}
	for _, l := range lines {
		if w, ok := want[l.Line]; ok && !reflect.DeepEqual(l.Words, w) {
			t.Errorf("line %d words = %v, want %v", l.Line, l.Words, w)
		}
	}
	if got, want := ShellWords(`do case "$p" in .satelle/a) echo hit ;; esac`), []string{"do", "case", "$p", "in", "echo", "hit", "esac"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ShellWords one-line case = %v, want %v", got, want)
	}
	sub := wordLines(CheckScriptArgs(checkText("x=$(\ncase \"$p\" in\n.satelle/a) echo ;;\nesac\n)\n")))
	if got := wordsWith(sub, ".satelle/"); len(got) != 0 {
		t.Errorf("case inside a multi-line $( kept %v", got)
	}
}

func TestCheckScriptArgsKeepsReadsInsideCasePatterns(t *testing.T) {
	for name, tc := range map[string]struct {
		block, want string
	}{
		"a substitution in a pattern list": {"case \"$p\" in\n.satelle/x|$(cat .satelle/satelle.toml)) continue ;;\nesac\n", ".satelle/satelle.toml"},
		"backticks as a pattern":           {"case \"$p\" in\n`cat .satelle/satelle.toml`) ;;\nesac\n", ".satelle/satelle.toml"},
		"a quoted substitution":            {"case \"$p\" in\n\"$(cat .satelle/satelle.toml)\") ;;\nesac\n", ".satelle/satelle.toml"},
		"a multi-line subshell in an arm":  {"case \"$p\" in\n.satelle/a) y=$(\n  cat .satelle/real)\n;;\nesac\n", ".satelle/real"},
		"a case in a heredoc body":         {"cat <<EOF\ncase \"$p\" in\nEOF\nx=$(\n  cat .satelle/real)\n", ".satelle/real"},
		"a subshell outside any case":      {"x=$(\ncat .satelle/x)\n", ".satelle/x"},
	} {
		got := wordsWith(wordLines(CheckScriptArgs(checkText(tc.block))), ".satelle/")
		found := false
		for _, w := range got {
			found = found || w == tc.want
		}
		if !found {
			t.Errorf("%s: words %v lack %s", name, got, tc.want)
		}
		if strings.Contains(tc.block, ".satelle/a)") || strings.Contains(tc.block, ".satelle/x|") {
			for _, w := range got {
				if w == ".satelle/a" || w == ".satelle/x" {
					t.Errorf("%s: pattern word %s kept", name, w)
				}
			}
		}
	}
}

func TestShellTokensUnchangedByCaseMarking(t *testing.T) {
	for _, tc := range []struct {
		line        string
		strip, rest []string
	}{
		{`case "$p" in .satelle/a|.satelle/b) cat .satelle/c ;; esac`, []string{"case", "$p", "in", ".satelle/a", ".satelle/b", "cat", ".satelle/c", "esac"}, nil},
		{`.satelle/x|$(cat .satelle/satelle.toml)) continue ;;`, []string{".satelle/x", "$", "cat", ".satelle/satelle.toml", "continue"}, nil},
		{"`cat .satelle/satelle.toml`) ;;", []string{"cat", ".satelle/satelle.toml"}, nil},
		{`x=$(cat "$(echo .satelle/y)") ;& a;;&b`, []string{"x=$", "cat", "echo", ".satelle/y", "a", "b"}, nil},
		{`cat <<'EOF' >out # tail`, []string{"cat", "EOF", "out"}, []string{"cat", "EOF", "out", "#", "tail"}},
		{`echo 'a b' "c\"d" e\ f <x> a<b>c`, []string{"echo", "a b", "c\"d", "e f", "x", "a<b>c"}, nil},
		{`*) continue ;;`, []string{"*", "continue"}, nil},
	} {
		for _, strip := range []bool{true, false} {
			want := tc.strip
			if !strip && tc.rest != nil {
				want = tc.rest
			}
			if got := shellTokens(tc.line, strip); !reflect.DeepEqual(got, want) {
				t.Errorf("shellTokens(%q, %v) = %#v, want %#v", tc.line, strip, got, want)
			}
			st := shellState{cases: []caseFrame{{phase: casePattern}}}
			if got := tokenTexts(shellTokenize(tc.line, strip, &st), true); !reflect.DeepEqual(got, want) {
				t.Errorf("texts of %q inside a case = %#v, want %#v", tc.line, got, want)
			}
		}
	}
}

func commandNames(cs []Command) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Name)
	}
	return out
}

func TestScriptCommandsAndBlockCommands(t *testing.T) {
	script := strings.Join([]string{
		"#!/usr/bin/env bash",
		"FOO=1 BAR=\"a b\" go test ./...",
		"a | b && c; d",
		"# git push",
		"cat <<EOF",
		"curl body",
		"EOF",
		"case \"$x\" in",
		"  rm) jq . ;;",
		"esac",
		"./x.sh; \"$DIR\"/x; $(y)",
		"echo \"$(git rev-parse HEAD)\" 2>&1",
		"helper() {",
		"  make \\",
		"    build",
		"}",
		"helper",
		"if time gh pr list >/dev/null; then fi",
		"cmd 2>&1 >out.log",
		"$((x+1))",
		"awk 'BEGIN {",
		"  print 1",
		"}' file",
		"X=${Y:-z} run",
	}, "\n")
	got := ScriptCommands(script)
	wantNames := []string{"go", "a", "b", "c", "d", "cat", "jq", "y", "echo", "git", "make", "gh", "cmd", "awk", "run"}
	if names := commandNames(got); !reflect.DeepEqual(names, wantNames) {
		t.Fatalf("ScriptCommands names = %v, want %v", names, wantNames)
	}
	lines := map[string]int{}
	for _, c := range got {
		lines[c.Name] = c.Line
	}
	for name, line := range map[string]int{"go": 2, "d": 3, "cat": 5, "jq": 9, "git": 12, "make": 14, "gh": 18, "cmd": 19, "awk": 21, "run": 24} {
		if lines[name] != line {
			t.Errorf("%s at line %d, want %d", name, lines[name], line)
		}
	}

	md := "text\n```sh\nnpm ci\n```\n```bash\npnpm i\n```\n```shell\nyarn\n```\n```go\nfmt.Println()\n```\n````check\ndocker ps\n````\n"
	got = BlockCommands(md)
	want := []Command{{Line: 3, Name: "npm"}, {Line: 6, Name: "pnpm"}, {Line: 9, Name: "yarn"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("BlockCommands = %+v, want %+v", got, want)
	}
	toml := "[x]\nbody = '''\n  ```shell\n  make lint\n  ```\n'''\n"
	if got := BlockCommands(toml); !reflect.DeepEqual(got, []Command{{Line: 4, Name: "make"}}) {
		t.Fatalf("BlockCommands(toml) = %+v", got)
	}

	quoted := strings.Join([]string{
		`"FOO=1" bash`,
		`'FOO=1' bash`,
		`FOO\=1 bash`,
		`F"OO"=1 bash`,
		`"time" bash`,
		`'time' bash`,
		`\time bash`,
		`t"i"me bash`,
		`"if" bash`,
	}, "\n")
	if got, want := commandNames(ScriptCommands(quoted)), []string{"time", "time", "time", "time", "if"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ScriptCommands(quoted) = %v, want %v", got, want)
	}
}

func TestShellWordsUnchanged(t *testing.T) {
	if got, want := ShellWords("cmd 2>&1 >out.log"), []string{"cmd", "2", "1", "out.log"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ShellWords = %#v, want %#v", got, want)
	}
	md := "```sh\ncat .satelle/a\n```\n```check\nread .satelle/b\n```\n```shell\nskip .satelle/c\n```\n"
	wantBlocks := []ShellLine{{Line: 2, Words: []string{"cat", ".satelle/a"}}, {Line: 5, Words: []string{"read", ".satelle/b"}}}
	if got := ShellBlockLines(md); !reflect.DeepEqual(got, wantBlocks) {
		t.Errorf("ShellBlockLines = %#v, want %#v", got, wantBlocks)
	}
	script := "cat <<EOF\n.satelle/in\nEOF\necho .satelle/out"
	wantScript := []ShellLine{{Line: 1, Words: []string{"cat", "EOF"}}, {Line: 2, Words: []string{".satelle/in"}}, {Line: 4, Words: []string{"echo", ".satelle/out"}}}
	if got := ShellScriptLines(script); !reflect.DeepEqual(got, wantScript) {
		t.Errorf("ShellScriptLines = %#v, want %#v", got, wantScript)
	}
}

func TestCheckScriptSpan(t *testing.T) {
	for name, tc := range map[string]struct {
		text        string
		first, last int
		ok          bool
	}{
		"a check fence after frontmatter": {"---\ntype: check\n---\n\n```check\na\nb\n```\n\n```sh\nc\n```\n", 6, 7, true},
		"a sh fence with no frontmatter":  {"# t\n\n```sh\na\n```\n", 4, 4, true},
		"crlf line ends":                  {"---\r\ntype: check\r\n---\r\n```check\r\na\r\n```\r\n", 5, 5, true},
		"no fence":                        {"---\ntype: check\n---\n\nprose\n", 0, 0, false},
		"unterminated frontmatter":        {"---\ntype: check\n```check\na\n```\n", 0, 0, false},
		"an empty block":                  {"```check\n```\n", 0, 0, false},
	} {
		first, last, ok := CheckScriptSpan(tc.text)
		if first != tc.first || last != tc.last || ok != tc.ok {
			t.Errorf("%s: CheckScriptSpan = %d, %d, %v; want %d, %d, %v", name, first, last, ok, tc.first, tc.last, tc.ok)
		}
	}
}
