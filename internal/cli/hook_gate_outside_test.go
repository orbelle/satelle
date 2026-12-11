package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/hook"
)

func piPayload(session, cwd, tool, path, command string) string {
	input := map[string]string{"file_path": path}
	if tool == "Bash" {
		input = map[string]string{"command": command}
	}
	b, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "session_id": session, "cwd": cwd, "tool_name": tool, "tool_input": input})
	return string(b)
}

func grokPayload(session, cwd, tool, path, command string) string {
	input := map[string]string{"filePath": path}
	if tool == "Bash" {
		input = map[string]string{"command": command}
	}
	b, _ := json.Marshal(map[string]any{"hookEventName": "PreToolUse", "sessionId": session, "cwd": cwd, "toolName": tool, "toolInput": input})
	return string(b)
}

func harnessGate(t *testing.T, harness, dir, session, path, command string) (deny bool, reason string) {
	t.Helper()
	var payload string
	switch harness {
	case hook.Claude:
		tool := "Write"
		if command != "" {
			tool = "Bash"
		}
		payload = claudePayload(session, dir, tool, path, command)
	case hook.Pi:
		tool := "Write"
		if command != "" {
			tool = "Bash"
		}
		payload = piPayload(session, dir, tool, path, command)
	case hook.Grok:
		tool := "write_file"
		if command != "" {
			tool = "Bash"
		}
		payload = grokPayload(session, dir, tool, path, command)
	case hook.Cursor:
		fixture := "pretooluse-write"
		if command != "" {
			fixture = "pretooluse-shell"
		}
		payload = cursorPayload(t, fixture, session, dir, path, command)
	case hook.Agy:
		fixture := "pretooluse-write_file"
		if command != "" {
			fixture = "pretooluse-run_command"
		}
		payload = agyPayload(t, fixture, session, dir, path, command)
		inAgents(t, dir)
		defer t.Chdir(dir)
	default:
		t.Fatalf("no payload for harness %s", harness)
	}
	out, err := run(t, payload, "hook", "gate", "--harness", harness)
	if err != nil {
		t.Fatalf("%s gate: %v\n%s", harness, err, out)
	}
	raw := strings.TrimSpace(out)
	if raw == "" {
		return false, ""
	}
	var doc any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("%s gate answer %q: %v", harness, raw, err)
	}
	var texts []string
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for _, e := range x {
				walk(e)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		case string:
			texts = append(texts, x)
		}
	}
	walk(doc)
	return strings.Contains(raw, "deny"), strings.Join(texts, "\n")
}

func seatedOutsideFixture(t *testing.T) (dir, id, outside string) {
	t.Helper()
	dir = isolate(t)
	must(t, "init")
	writeGatedWorkflow(t, dir)
	id = createID(t, "story", "create", "--title", "gated", "--workflow", "gated")
	must(t, "story", "set", id, "--status", "st-two")
	base := canonical(t.TempDir())
	tempRootsOverride = []string{filepath.Join(base, "temp")}
	t.Cleanup(func() { tempRootsOverride = nil })
	outside = filepath.Join(base, "outside", "f")
	if err := os.MkdirAll(filepath.Dir(outside), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, id, outside
}

func TestSeatedEditOutsideTreesRefusedForEveryHarness(t *testing.T) {
	dir, id, outside := seatedOutsideFixture(t)
	for _, h := range hook.Harnesses {
		if deny, why := harnessGate(t, h, dir, "s-out", outside, ""); deny {
			t.Errorf("%s: an unseated edit outside the trees was denied: %s", h, why)
		}
	}
	must(t, "story", "seat", id, "--session", "s-out")
	for _, h := range hook.Harnesses {
		deny, why := harnessGate(t, h, dir, "s-out", outside, "")
		if !deny || !strings.Contains(why, outside) || !strings.Contains(why, "seated-session rule") {
			t.Errorf("%s: seated edit of %s: deny %v, reason %q", h, outside, deny, why)
		}
		deny, why = harnessGate(t, h, dir, "s-out", "", "echo x > "+outside)
		if !deny || !strings.Contains(why, "seated-session rule") {
			t.Errorf("%s: seated shell write to %s: deny %v, reason %q", h, outside, deny, why)
		}
		if deny, why := harnessGate(t, h, dir, "s-out", filepath.Join(dir, "main.go"), ""); deny {
			t.Errorf("%s: a seated edit in the tree was denied: %s", h, why)
		}
	}
	if deny, why := hookGate(t, dir, "s-out", "Bash", "", "echo x 2>/dev/null"); deny {
		t.Errorf("a redirect to /dev/null was denied: %s", why)
	}

	if err := os.WriteFile(filepath.Join(dir, ".satelle", "satelle.toml"), []byte("[gate\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	deny, why := harnessGate(t, hook.Claude, dir, "s-out", outside, "")
	if !deny || !strings.Contains(why, "seated-session rule") || strings.Contains(why, "configuration is invalid") {
		t.Errorf("invalid configuration: seated edit outside the trees: deny %v, reason %q", deny, why)
	}
}

func TestInstalledFilesRefusedWhateverTheSeat(t *testing.T) {
	dir, id, _ := seatedOutsideFixture(t)
	settings := filepath.Join(dir, ".satelle", "satelle.toml")
	b, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(strings.Replace(string(b), `edit_exempt_paths = ["notes/**"]`, `edit_exempt_paths = ["notes/**", ".claude/**"]`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	must(t, "validate")
	herdrHome := filepath.Join(canonical(t.TempDir()), "herdr-app")
	if err := os.MkdirAll(herdrHome, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HERDR_APP_HOME", herdrHome)
	must(t, "herdr", "install")
	satHome := os.Getenv("SATELLE_HOME")
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	targets := []string{
		filepath.Join(satHome, "config.toml"),
		filepath.Join(herdrHome, "mods", "satelle", "main.js"),
		filepath.Join(herdrHome, "layouts", "satelle.json"),
		filepath.Join(dir, ".claude", "settings.json"),
	}
	cfg := filepath.Join(satHome, "config.toml")
	relFromX, err := filepath.Rel(filepath.Join(dir, "x"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	relFromDir, err := filepath.Rel(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	commands := []string{
		"rsync -t " + filepath.Join(dir, "x") + " " + cfg,
		"install " + filepath.Join(dir, "x") + " " + filepath.Join(dir, ".claude", "settings.json") + " -m 644",
		"cp --t=" + satHome + " " + filepath.Join(dir, "config.toml"),
		"rsync --backup-d=" + satHome + " " + filepath.Join(dir, "x") + " " + filepath.Join(dir, "y"),
		"cp --backup --suffix=/../" + relFromDir + " " + filepath.Join(dir, "x") + " " + filepath.Join(dir, "y"),
		"cp --parents " + relFromX + " x",
		"rm -rf " + filepath.Join(dir, ".claude"),
		"mv " + filepath.Join(dir, ".claude") + " " + filepath.Join(dir, "x"),
		"mv --backup " + filepath.Join(dir, ".claude", "settings.json") + " " + filepath.Join(dir, ".claude", "settings.json.bak"),
		"cp --backup -l " + filepath.Join(satHome, "config.toml") + " " + filepath.Join(dir, "x"),
		"exec 3<> " + filepath.Join(satHome, "config.toml"),
		"mv " + filepath.Join(satHome, "config.toml") + " " + filepath.Join(dir, "x"),
		"ln " + filepath.Join(satHome, "config.toml") + " " + filepath.Join(dir, "x"),
		"cp -l " + filepath.Join(satHome, "config.toml") + " " + filepath.Join(dir, "x"),
		"ln -s " + filepath.Join(satHome, "config.toml") + " " + filepath.Join(dir, "l") + " && printf x > " + filepath.Join(dir, "l"),
	}
	check := func(label string) {
		t.Helper()
		for _, p := range targets {
			deny, why := harnessGate(t, hook.Claude, dir, "s-in", p, "")
			if !deny || !strings.Contains(why, "which satelle installs") {
				t.Errorf("%s: edit of %s: deny %v, reason %q", label, p, deny, why)
			}
		}
		for _, c := range commands {
			if deny, why := harnessGate(t, hook.Claude, dir, "s-in", "", c); !deny || !strings.Contains(why, "which satelle installs") || !strings.Contains(why, "satelle story") {
				t.Errorf("%s: %q: deny %v, reason %q", label, c, deny, why)
			}
		}
		if deny, why := harnessGate(t, hook.Claude, filepath.Join(dir, ".claude"), "s-in", "", "python3 -c pass"); !deny || !strings.Contains(why, "which satelle installs") {
			t.Errorf("%s: inline program run from .claude: deny %v, reason %q", label, deny, why)
		}
	}
	check("unseated")
	must(t, "story", "seat", id, "--session", "s-in")
	check("seated")
	if deny, why := harnessGate(t, hook.Claude, dir, "s-in", filepath.Join(dir, ".claude", "other.json"), ""); deny {
		t.Errorf("an exempt file beside the hook file was denied: %s", why)
	}
	if err := os.WriteFile(settings, []byte("[gate\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	deny, why := harnessGate(t, hook.Claude, dir, "s-in", filepath.Join(satHome, "config.toml"), "")
	if !deny || !strings.Contains(why, "which satelle installs") {
		t.Errorf("invalid configuration: installed-file edit: deny %v, reason %q", deny, why)
	}
}
