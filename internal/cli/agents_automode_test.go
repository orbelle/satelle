package cli

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/substrate"
)

func TestAgentsAutoModeClaudePrintsWithoutWriting(t *testing.T) {
	dir := isolate(t)
	must(t, "init")

	custom := "\nCustom repo guidance line one.\r\n\n  Run commands with --session <session> && verify > log  \n\nCustom line three.\n"
	autoModePath := filepath.Join(dir, ".satelle", kernel.AutoModeFile)
	if err := os.WriteFile(autoModePath, []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}

	home := os.Getenv("HOME")
	userClaude := filepath.Join(home, ".claude", "settings.json")
	repoClaude := filepath.Join(dir, ".claude", "settings.json")

	checkOutput := func(args ...string) {
		t.Helper()
		stdout, stderr, err := runSplit(t, "", args...)
		if err != nil {
			t.Fatalf("satelle %s: %v\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), err, stdout, stderr)
		}
		if strings.Contains(stdout, `\u003c`) || strings.Contains(stdout, `\u0026`) {
			t.Errorf("stdout HTML-escaped prose:\n%s", stdout)
		}
		if !strings.Contains(stdout, "<session> && verify > log") {
			t.Errorf("stdout did not preserve raw characters:\n%s", stdout)
		}
		var top map[string]any
		if err := json.Unmarshal([]byte(stdout), &top); err != nil {
			t.Fatalf("stdout is not valid JSON: %v\n%s", err, stdout)
		}
		if len(top) != 1 {
			t.Fatalf("stdout top-level keys = %v, want only autoMode", top)
		}
		am, ok := top["autoMode"].(map[string]any)
		if !ok || len(am) != 1 {
			t.Fatalf("autoMode = %#v, want object with only environment", top["autoMode"])
		}
		var doc struct {
			AutoMode struct {
				Environment []string `json:"environment"`
			} `json:"autoMode"`
		}
		if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
			t.Fatalf("decode autoMode: %v", err)
		}
		want := []string{
			"$defaults",
			"Custom repo guidance line one.",
			"Run commands with --session <session> && verify > log",
			"Custom line three.",
		}
		if !slices.Equal(doc.AutoMode.Environment, want) {
			t.Errorf("environment = %#v, want %#v", doc.AutoMode.Environment, want)
		}
		if !strings.Contains(stderr, "~/.claude/settings.json") {
			t.Errorf("stderr = %q, want ~/.claude/settings.json named", stderr)
		}
	}

	checkOutput("agents", "auto-mode", "claude")
	checkOutput("agents", "auto-mode", "claude", "--session", "s-1")

	if _, err := os.Stat(userClaude); !os.IsNotExist(err) {
		t.Errorf("expected %s not to exist, got err %v", userClaude, err)
	}
	if _, err := os.Stat(repoClaude); !os.IsNotExist(err) {
		t.Errorf("expected %s not to exist, got err %v", repoClaude, err)
	}

	if err := os.MkdirAll(filepath.Dir(userClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	const existingSettings = "{\"theme\":\"dark\"}\n"
	if err := os.WriteFile(userClaude, []byte(existingSettings), 0o644); err != nil {
		t.Fatal(err)
	}
	fixedTime := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(userClaude, fixedTime, fixedTime); err != nil {
		t.Fatal(err)
	}
	checkOutput("agents", "auto-mode", "claude")
	afterBytes, err := os.ReadFile(userClaude)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterBytes) != existingSettings {
		t.Errorf("pre-existing %s content changed: %q", userClaude, string(afterBytes))
	}
	afterInfo, err := os.Stat(userClaude)
	if err != nil {
		t.Fatal(err)
	}
	if !afterInfo.ModTime().Equal(fixedTime) {
		t.Errorf("pre-existing %s mtime changed: got %v, want %v", userClaude, afterInfo.ModTime(), fixedTime)
	}
	afterGuidance, err := os.ReadFile(autoModePath)
	if err != nil || string(afterGuidance) != custom {
		t.Errorf(".satelle/%s changed (%v): %q", kernel.AutoModeFile, err, string(afterGuidance))
	}

	t.Run("unknown write flag refused", func(t *testing.T) {
		stdout, stderr, err := runSplit(t, "", "agents", "auto-mode", "claude", "--write")
		if err == nil {
			t.Fatalf("--write succeeded:\nstdout:%s\nstderr:%s", stdout, stderr)
		}
		if ExitCodeOf(err) != ExitError {
			t.Errorf("exit code = %d, want %d", ExitCodeOf(err), ExitError)
		}
		if !strings.Contains(err.Error(), "unknown flag") || !strings.Contains(err.Error(), "--write") {
			t.Errorf("error = %q, want unknown flag --write", err.Error())
		}
		if stdout != "" {
			t.Errorf("stdout not empty on unknown flag: %q", stdout)
		}
	})

	t.Run("missing guidance file refused", func(t *testing.T) {
		if err := os.Remove(autoModePath); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.WriteFile(autoModePath, []byte(custom), 0o644) })
		stdout, _, err := runSplit(t, "", "agents", "auto-mode", "claude")
		if err == nil {
			t.Fatalf("missing %s succeeded:\n%s", kernel.AutoModeFile, stdout)
		}
		if ExitCodeOf(err) != ExitError {
			t.Errorf("exit code = %d, want %d", ExitCodeOf(err), ExitError)
		}
		if stdout != "" {
			t.Errorf("stdout not empty on missing file: %q", stdout)
		}
		msg := err.Error()
		if !strings.Contains(msg, ".satelle/auto-mode.md") || !strings.Contains(msg, "satelle init --print") {
			t.Errorf("error = %q, want .satelle/auto-mode.md and satelle init --print", msg)
		}
	})

	t.Run("symlink guidance file refused", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks require elevated privileges on windows")
		}
		secret := filepath.Join(t.TempDir(), "secret.txt")
		const secretBody = "SUPER_SECRET_OUTSIDE_REPO_TOKEN"
		if err := os.WriteFile(secret, []byte(secretBody+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(autoModePath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(secret, autoModePath); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = os.Remove(autoModePath)
			_ = os.WriteFile(autoModePath, []byte(custom), 0o644)
		})
		stdout, stderr, err := runSplit(t, "", "agents", "auto-mode", "claude")
		if err == nil {
			t.Fatalf("symlinked %s succeeded:\n%s", kernel.AutoModeFile, stdout)
		}
		if ExitCodeOf(err) != ExitError {
			t.Errorf("exit code = %d, want %d", ExitCodeOf(err), ExitError)
		}
		if stdout != "" {
			t.Errorf("stdout not empty on symlink refusal: %q", stdout)
		}
		if strings.Contains(stdout+stderr+err.Error(), secretBody) {
			t.Errorf("symlink target contents leaked")
		}
		if !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("error = %q, want not a regular file", err.Error())
		}
	})

	t.Run("directory guidance path refused", func(t *testing.T) {
		if err := os.Remove(autoModePath); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(autoModePath, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = os.RemoveAll(autoModePath)
			_ = os.WriteFile(autoModePath, []byte(custom), 0o644)
		})
		stdout, _, err := runSplit(t, "", "agents", "auto-mode", "claude")
		if err == nil {
			t.Fatalf("directory %s succeeded:\n%s", kernel.AutoModeFile, stdout)
		}
		if stdout != "" || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("stdout=%q err=%v, want empty stdout and not a regular file", stdout, err)
		}
	})

	t.Run("non-repo directory refused", func(t *testing.T) {
		empty := t.TempDir()
		stdout, _, err := runSplit(t, "", "-C", empty, "agents", "auto-mode", "claude")
		if err == nil {
			t.Fatalf("non-repo succeeded:\n%s", stdout)
		}
		if ExitCodeOf(err) != ExitError {
			t.Errorf("exit code = %d, want %d", ExitCodeOf(err), ExitError)
		}
		if stdout != "" {
			t.Errorf("stdout not empty outside repo: %q", stdout)
		}
	})
}

func TestAgentsAutoModeOtherHarnessesUnavailable(t *testing.T) {
	isolate(t)
	must(t, "init")

	for _, h := range []string{hook.Pi, hook.Grok, hook.Cursor} {
		stdout, stderr, err := runSplit(t, "", "agents", "auto-mode", h)
		if err == nil {
			t.Fatalf("agents auto-mode %s succeeded:\n%s%s", h, stdout, stderr)
		}
		if ExitCodeOf(err) != ExitError {
			t.Errorf("%s: exit code = %d, want %d", h, ExitCodeOf(err), ExitError)
		}
		if stdout != "" || stderr != "" {
			t.Errorf("%s: stdout=%q stderr=%q, want both empty", h, stdout, stderr)
		}
		if !strings.Contains(err.Error(), h) || !strings.Contains(err.Error(), "unavailable") {
			t.Errorf("%s: error = %q, want harness name and unavailable", h, err.Error())
		}
	}

	stdout, _, err := runSplit(t, "", "agents", "auto-mode", "bogus")
	if err == nil || ExitCodeOf(err) != ExitError || stdout != "" {
		t.Fatalf("agents auto-mode bogus: stdout=%q err=%v", stdout, err)
	}
	if !strings.Contains(err.Error(), `unknown harness "bogus"`) {
		t.Errorf("bogus error = %q, want unknown harness", err.Error())
	}

	empty := t.TempDir()
	_, _, err = runSplit(t, "", "-C", empty, "agents", "auto-mode", hook.Cursor)
	if err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Errorf("unsupported harness outside repo: err = %v, want unavailable before repo lookup", err)
	}
}

func TestInitWritesAutoModeGuidance(t *testing.T) {
	dir := isolate(t)
	must(t, "init")

	shipped, err := kernel.Shipped(kernel.AutoModeFile)
	if err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(filepath.Join(dir, ".satelle", kernel.AutoModeFile))
	if err != nil {
		t.Fatalf("init did not write .satelle/%s: %v", kernel.AutoModeFile, err)
	}
	if string(written) != string(shipped) {
		t.Fatalf("init .satelle/%s differs from template:\ngot:\n%s\nwant:\n%s", kernel.AutoModeFile, written, shipped)
	}

	printed := must(t, "init", "--print", ".satelle/"+kernel.AutoModeFile)
	if printed != string(shipped) {
		t.Errorf("init --print .satelle/%s differs from template", kernel.AutoModeFile)
	}

	valOut := must(t, "validate", "--json")
	var valDoc struct {
		Valid    bool                `json:"valid"`
		Volatile []substrate.Finding `json:"volatile"`
	}
	if err := json.Unmarshal([]byte(valOut), &valDoc); err != nil {
		t.Fatalf("validate --json: %v\n%s", err, valOut)
	}
	if !valDoc.Valid || len(valDoc.Volatile) != 0 {
		t.Errorf("validate --json: valid=%v volatile=%v", valDoc.Valid, valDoc.Volatile)
	}

	stdout, stderr, err := runSplit(t, "", "agents", "auto-mode", "claude")
	if err != nil {
		t.Fatalf("agents auto-mode claude: %v\n%s%s", err, stdout, stderr)
	}
	var doc struct {
		AutoMode struct {
			Environment []string `json:"environment"`
		} `json:"autoMode"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("decode autoMode: %v\n%s", err, stdout)
	}
	want := append([]string{"$defaults"}, hook.AutoModeLines(shipped)...)
	if !slices.Equal(doc.AutoMode.Environment, want) {
		t.Errorf("environment = %#v, want %#v", doc.AutoMode.Environment, want)
	}
	if !strings.Contains(stderr, "~/.claude/settings.json") {
		t.Errorf("stderr = %q, want ~/.claude/settings.json", stderr)
	}
}

const mixedSettings = `{"theme":"dark","permissions":{"allow":["Bash(ls)"]},"hooks":{"Stop":[]},"big":12345678901234567890,"autoMode":{"soft_deny":["keep me"],"environment":["$defaults","old"]}}`

func userClaude(t *testing.T, seed string) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path := filepath.Join(home, ".claude", "settings.json")
	putFile(t, path, seed)
	return path
}

func commitGuidance(t *testing.T, dir, body string) {
	t.Helper()
	rel := config.DefaultDataDir + "/" + kernel.AutoModeFile
	putFile(t, filepath.Join(dir, filepath.FromSlash(rel)), body)
	gittest.Git(t, dir, "add", "--", rel)
	gittest.Git(t, dir, "commit", "-q", "-m", "guidance", "--", rel)
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
}

func decodeNumbers(t *testing.T, b []byte) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("decode: %v\n%s", err, b)
	}
	return m
}

func userEnvironment(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		AutoMode struct {
			Environment []string `json:"environment"`
		} `json:"autoMode"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return doc.AutoMode.Environment
}

func assertOthersKept(t *testing.T, path, seed string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	was, got := decodeNumbers(t, []byte(seed)), decodeNumbers(t, b)
	if len(got) != len(was) {
		t.Errorf("top-level keys = %v, want %v", got, was)
	}
	for k, v := range was {
		if k != "autoMode" && !reflect.DeepEqual(got[k], v) {
			t.Errorf("%s = %#v, want %#v", k, got[k], v)
		}
	}
	am, _ := got["autoMode"].(map[string]any)
	if !reflect.DeepEqual(am["soft_deny"], []any{"keep me"}) {
		t.Errorf("autoMode.soft_deny = %#v", am["soft_deny"])
	}
}

func TestAgentsRefreshAppliesCommittedAutoMode(t *testing.T) {
	isolate(t)
	p1 := harnessProject(t, true)
	p2 := harnessProject(t, true)
	commitGuidance(t, p1, "A one <x> & y\nShared line.\n")
	commitGuidance(t, p2, "Shared line.\nB two.\n")
	guides := []fileState{
		pin(t, filepath.Join(p1, config.DefaultDataDir, kernel.AutoModeFile)),
		pin(t, filepath.Join(p2, config.DefaultDataDir, kernel.AutoModeFile)),
	}
	path := userClaude(t, mixedSettings)
	out := must(t, "agents", "refresh")
	want := []string{"$defaults", "A one <x> & y", "Shared line.", "B two."}
	if got := userEnvironment(t, path); !slices.Equal(got, want) {
		t.Errorf("environment = %q, want %q\n%s", got, want, out)
	}
	assertOthersKept(t, path, mixedSettings)
	for _, w := range []string{"refreshed claude auto-mode guidance: " + path, `+ "A one <x> & y"`, `+ "B two."`, `- "old"`} {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
	for i, p := range []string{p1, p2} {
		if !guides[i].unchanged(t, filepath.Join(p, config.DefaultDataDir, kernel.AutoModeFile)) {
			t.Errorf("%s: auto-mode.md changed", p)
		}
		if b, err := os.ReadFile(filepath.Join(p, ".claude", "settings.json")); err == nil && strings.Contains(string(b), "autoMode") {
			t.Errorf("%s: project settings got autoMode:\n%s", p, b)
		}
	}
	state := pin(t, path)
	out = must(t, "agents", "refresh")
	if !strings.Contains(out, "claude auto-mode guidance is current: "+path) {
		t.Errorf("second refresh:\n%s", out)
	}
	if !state.unchanged(t, path) {
		t.Error("a current settings file was rewritten")
	}
}

func TestAgentsInstallClaudeAppliesCommittedAutoMode(t *testing.T) {
	isolate(t)
	dir := harnessProject(t, true)
	commitGuidance(t, dir, "A one.\nA two.\n")
	path := userClaude(t, mixedSettings)
	t.Chdir(dir)
	out := must(t, "agents", "install", "claude")
	if got, want := userEnvironment(t, path), []string{"$defaults", "A one.", "A two."}; !slices.Equal(got, want) {
		t.Errorf("environment = %q, want %q\n%s", got, want, out)
	}
	assertOthersKept(t, path, mixedSettings)
	if !strings.Contains(out, "refreshed claude auto-mode guidance:") {
		t.Errorf("output:\n%s", out)
	}
	putFile(t, path, mixedSettings)
	state := pin(t, path)
	out = must(t, "agents", "install", "cursor")
	if !state.unchanged(t, path) {
		t.Errorf("agents install cursor wrote the user settings:\n%s", out)
	}
}

func TestAgentsRefreshAppliesCommittedNotWorkingAutoMode(t *testing.T) {
	for _, tc := range []string{"working tree", "index", "local commit"} {
		t.Run(tc, func(t *testing.T) {
			isolate(t)
			dir := harnessProject(t, true)
			commitGuidance(t, dir, "L one.\nL two.\n")
			guide := filepath.Join(dir, config.DefaultDataDir, kernel.AutoModeFile)
			putFile(t, guide, "L3 never applied.\n")
			switch tc {
			case "index":
				gittest.Git(t, dir, "add", "-A")
			case "local commit":
				gittest.Git(t, dir, "add", "-A")
				gittest.Git(t, dir, "commit", "-q", "-m", "local")
			}
			status := gittest.Git(t, dir, "status", "--porcelain")
			head := gittest.Git(t, dir, "rev-parse", "HEAD")
			path := userClaude(t, mixedSettings)
			out := must(t, "agents", "refresh")
			if got, want := userEnvironment(t, path), []string{"$defaults", "L one.", "L two."}; !slices.Equal(got, want) {
				t.Errorf("environment = %q, want %q\n%s", got, want, out)
			}
			if !strings.Contains(out, "differs from its copy on refs/remotes/origin/main; the committed lines were applied") {
				t.Errorf("output lacks the note:\n%s", out)
			}
			if b, _ := os.ReadFile(guide); string(b) != "L3 never applied.\n" {
				t.Errorf("working copy = %q", b)
			}
			if got := gittest.Git(t, dir, "status", "--porcelain"); got != status {
				t.Errorf("status %q -> %q", status, got)
			}
			if got := gittest.Git(t, dir, "rev-parse", "HEAD"); got != head {
				t.Error("HEAD moved")
			}
		})
	}
}

func TestAgentsRefreshAutoModeRefuses(t *testing.T) {
	why := map[string]string{
		"claude dir symlink":      "is a symlink or not a directory",
		"settings symlink":        "is a symlink or not a regular file",
		"home in git tree":        "lies inside a git working tree",
		"guidance is a directory": "is not a regular file",
	}
	for _, tc := range []string{"claude dir symlink", "settings symlink", "home in git tree", "guidance is a directory"} {
		t.Run(tc, func(t *testing.T) {
			if runtime.GOOS == "windows" && strings.Contains(tc, "symlink") {
				t.Skip("symlinks need privileges on windows")
			}
			isolate(t)
			p1 := harnessProject(t, true)
			commitGuidance(t, p1, "Good line.\n")
			path := userClaude(t, mixedSettings)
			target := path
			switch tc {
			case "claude dir symlink":
				real := filepath.Join(t.TempDir(), "real")
				if err := os.Rename(filepath.Dir(path), real); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(real, filepath.Dir(path)); err != nil {
					t.Fatal(err)
				}
				target = filepath.Join(real, "settings.json")
			case "settings symlink":
				target = filepath.Join(t.TempDir(), "elsewhere.json")
				putFile(t, target, mixedSettings)
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			case "home in git tree":
				gittest.Git(t, os.Getenv("HOME"), "init", "-q")
			case "guidance is a directory":
				p2 := harnessProject(t, true)
				guide := filepath.Join(p2, config.DefaultDataDir, kernel.AutoModeFile)
				if err := os.Remove(guide); err != nil {
					t.Fatal(err)
				}
				putFile(t, filepath.Join(guide, "inner.md"), "Bad line.\n")
				gittest.Git(t, p2, "add", "-A")
				gittest.Git(t, p2, "commit", "-q", "-m", "dir")
				gittest.Git(t, p2, "update-ref", "refs/remotes/origin/main", "HEAD")
			}
			state := pin(t, target)
			out, err := run(t, "", "agents", "refresh")
			if err == nil || ExitCodeOf(err) != ExitError {
				t.Errorf("agents refresh: %v, want a non-zero exit\n%s", err, out)
			}
			if !strings.Contains(out, why[tc]) {
				t.Errorf("output lacks %q:\n%s", why[tc], out)
			}
			if !state.unchanged(t, target) {
				t.Errorf("the settings were written:\n%s", out)
			}
			if tmps, _ := filepath.Glob(filepath.Join(filepath.Dir(target), ".settings.json.*")); len(tmps) != 0 {
				t.Errorf("temp files left: %v", tmps)
			}
		})
	}
}

func TestAgentsRefreshAutoModeExactRefOnly(t *testing.T) {
	lookalike := func(t *testing.T) string {
		t.Helper()
		p1 := harnessProject(t, true)
		putFile(t, filepath.Join(p1, config.DefaultDataDir, kernel.AutoModeFile), "X lookalike.\n")
		gittest.Git(t, p1, "add", "-A")
		gittest.Git(t, p1, "commit", "-q", "-m", "x")
		gittest.Git(t, p1, "branch", "origin/main")
		gittest.Git(t, p1, "update-ref", "refs/remotes/origin/refs/remotes/origin/main", "HEAD")
		return p1
	}
	t.Run("with a second project", func(t *testing.T) {
		isolate(t)
		lookalike(t)
		p2 := harnessProject(t, true)
		commitGuidance(t, p2, "B one.\n")
		path := userClaude(t, mixedSettings)
		out := must(t, "agents", "refresh")
		if got, want := userEnvironment(t, path), []string{"$defaults", "B one."}; !slices.Equal(got, want) {
			t.Errorf("environment = %q, want %q\n%s", got, want, out)
		}
	})
	t.Run("alone", func(t *testing.T) {
		isolate(t)
		lookalike(t)
		path := userClaude(t, mixedSettings)
		state := pin(t, path)
		out := must(t, "agents", "refresh")
		if !state.unchanged(t, path) {
			t.Errorf("settings written from a lookalike ref:\n%s", out)
		}
	})
}

func commitOrigin(t *testing.T, dir, msg string) {
	t.Helper()
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", msg)
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
}

func deriveProject(t *testing.T, guidance string) string {
	t.Helper()
	dir := harnessProject(t, true)
	sd := filepath.Join(dir, config.DefaultDataDir)
	putFile(t, filepath.Join(sd, kernel.AutoModeFile), guidance)
	putFile(t, filepath.Join(sd, kernel.SkillsDir, "probe", "run.sh"), "#!/bin/sh\ngh pr list\nzzgone .x f\n")
	commitOrigin(t, dir, "derive")
	return dir
}

func satelleSnapshot(t *testing.T, dir string) (string, map[string]fileState) {
	t.Helper()
	files := map[string]fileState{}
	err := filepath.WalkDir(filepath.Join(dir, config.DefaultDataDir), func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		files[p] = pin(t, p)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return gittest.Git(t, dir, "status", "--porcelain", "--ignored", "--", config.DefaultDataDir) + gittest.Git(t, dir, "rev-parse", "HEAD"), files
}

func assertSatelleUnchanged(t *testing.T, dir, git string, files map[string]fileState) {
	t.Helper()
	if got := gittest.Git(t, dir, "status", "--porcelain", "--ignored", "--", config.DefaultDataDir) + gittest.Git(t, dir, "rev-parse", "HEAD"); got != git {
		t.Errorf("git state changed: %q -> %q", git, got)
	}
	n := 0
	_ = filepath.WalkDir(filepath.Join(dir, config.DefaultDataDir), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	if n != len(files) {
		t.Errorf(".satelle holds %d files, was %d", n, len(files))
	}
	for p, st := range files {
		if !st.unchanged(t, p) {
			t.Errorf("%s changed", p)
		}
	}
}

func TestAgentsInstallClaudeDerivesCommittedLines(t *testing.T) {
	isolate(t)
	committed := []string{"Votes stay with people.", "No session approves its own work."}
	dir := deriveProject(t, strings.Join(committed, "\n")+"\n")
	path := userClaude(t, mixedSettings)
	t.Chdir(dir)
	stdout, stderr, err := runSplit(t, "", "agents", "auto-mode", "assess", "claude")
	if err != nil {
		t.Fatalf("assess claude: %v\n%s", err, stderr)
	}
	assessed := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	git, files := satelleSnapshot(t, dir)

	out := must(t, "agents", "install", "claude")
	env := userEnvironment(t, path)
	if want := append([]string{"$defaults"}, assessed...); !slices.Equal(env, want) {
		t.Fatalf("environment = %q, want $defaults + assess stdout %q\n%s", env, want, out)
	}
	if !slices.Equal(env[1:1+len(committed)], committed) {
		t.Errorf("committed lines are not first and unchanged: %q", env)
	}
	for _, bin := range []string{"gh", "zzgone"} {
		if !slices.Contains(env, routineLine(bin)) {
			t.Errorf("environment lacks the %s line: %q", bin, env)
		}
	}
	if len(env) <= 1+len(committed)+2 {
		t.Errorf("environment holds no line derived from the init template's workflows: %q", env)
	}
	assertOthersKept(t, path, mixedSettings)
	if b, err := os.ReadFile(filepath.Join(dir, ".claude", "settings.json")); err == nil && strings.Contains(string(b), "autoMode") {
		t.Errorf("project settings got autoMode:\n%s", b)
	}

	state := pin(t, path)
	out = must(t, "agents", "refresh")
	if !strings.Contains(out, "claude auto-mode guidance is current: "+path) {
		t.Errorf("second run:\n%s", out)
	}
	if !state.unchanged(t, path) {
		t.Error("a current settings file was rewritten")
	}
	out = must(t, "agents", "install", "claude")
	if !state.unchanged(t, path) {
		t.Errorf("a second install rewrote the settings:\n%s", out)
	}
	assertSatelleUnchanged(t, dir, git, files)

	t.Run("two projects", func(t *testing.T) {
		p2 := deriveProject(t, "Second project line.\n")
		putFile(t, filepath.Join(p2, config.DefaultDataDir, kernel.SkillsDir, "probe", "more.sh"), "yq . f\n")
		commitOrigin(t, p2, "more")
		out := must(t, "agents", "refresh")
		env := userEnvironment(t, path)
		want := append([]string{"$defaults"}, append(slices.Clone(committed), "Second project line.")...)
		if !slices.Equal(env[:len(want)], want) {
			t.Errorf("committed lines of both projects do not come first: %q\n%s", env, out)
		}
		for _, l := range env[len(want):] {
			if !strings.HasPrefix(l, "Running ") {
				t.Errorf("a committed line follows a derived line: %q", env)
			}
		}
		if !slices.Contains(env, routineLine("yq")) {
			t.Errorf("environment lacks the second project's derived line: %q", env)
		}
	})
}

func TestAgentsRefreshFollowsCommittedSkills(t *testing.T) {
	isolate(t)
	committed := []string{"Votes stay with people."}
	dir := deriveProject(t, committed[0]+"\n")
	path := userClaude(t, mixedSettings)
	must(t, "agents", "refresh")
	if env := userEnvironment(t, path); !slices.Contains(env, routineLine("zzgone")) || slices.Contains(env, routineLine("yq")) {
		t.Fatalf("first refresh: %q", env)
	}
	sd := filepath.Join(dir, config.DefaultDataDir)
	putFile(t, filepath.Join(sd, kernel.SkillsDir, "probe", "run.sh"), "#!/bin/sh\ngh pr list\n")
	putFile(t, filepath.Join(sd, kernel.WorkflowsDir, "zz.toml"), "note = '''\n```sh\nyq . f\n```\n'''\n")
	commitOrigin(t, dir, "follow")
	putFile(t, filepath.Join(sd, kernel.SkillsDir, "probe", "local.sh"), "workingonlybin\n")
	git, files := satelleSnapshot(t, dir)

	out := must(t, "agents", "refresh")
	env := userEnvironment(t, path)
	if slices.Contains(env, routineLine("zzgone")) {
		t.Errorf("a line no longer derived stayed: %q", env)
	}
	if !slices.Contains(env, routineLine("yq")) || !slices.Contains(env, routineLine("gh")) {
		t.Errorf("derived lines do not follow the commit: %q", env)
	}
	if slices.Contains(env, routineLine("workingonlybin")) {
		t.Errorf("an uncommitted skill was derived: %q", env)
	}
	if !slices.Equal(env[1:1+len(committed)], committed) {
		t.Errorf("committed lines are not first and unchanged: %q", env)
	}
	for _, w := range []string{"- " + strconv.Quote(routineLine("zzgone")), "+ " + strconv.Quote(routineLine("yq"))} {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
	assertOthersKept(t, path, mixedSettings)
	assertSatelleUnchanged(t, dir, git, files)
}
