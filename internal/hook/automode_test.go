package hook

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/integration/common"
)

func TestAutoModeLines(t *testing.T) {
	in := []byte("\n  First line.  \r\n\r\n\t\nSecond line with <tag> && value.\n   \nThird line.\r\n")
	want := []string{
		"First line.",
		"Second line with <tag> && value.",
		"Third line.",
	}
	if got := AutoModeLines(in); !slices.Equal(got, want) {
		t.Fatalf("AutoModeLines = %#v, want %#v", got, want)
	}
	if got := AutoModeLines([]byte(" \n\t\r\n ")); len(got) != 0 {
		t.Fatalf("AutoModeLines on blank input = %#v, want empty", got)
	}
}

func TestFormatAutoModeClaude(t *testing.T) {
	display, err := AutoModeDisplay(Claude)
	if err != nil {
		t.Fatalf("AutoModeDisplay(%q): %v", Claude, err)
	}
	if display != "~/.claude/settings.json" {
		t.Fatalf("AutoModeDisplay(%q) = %q, want ~/.claude/settings.json", Claude, display)
	}

	raw := []byte("\nFirst rule.\r\n\n  Run satelle --session <session> && check > out  \r\n")
	rules, err := ParseAutoMode(Claude, raw)
	if err != nil {
		t.Fatalf("ParseAutoMode(%q): %v", Claude, err)
	}
	out, err := FormatAutoMode(Claude, rules)
	if err != nil {
		t.Fatalf("FormatAutoMode(%q): %v", Claude, err)
	}
	s := string(out)
	if !strings.HasSuffix(s, "\n") {
		t.Errorf("formatted JSON lacks trailing newline: %q", s)
	}
	for _, escaped := range []string{`\u003c`, `\u003e`, `\u0026`} {
		if strings.Contains(s, escaped) {
			t.Errorf("formatted JSON HTML-escaped prose (%s):\n%s", escaped, s)
		}
	}
	if !strings.Contains(s, "<session> && check > out") {
		t.Errorf("formatted JSON did not preserve raw <, >, &:\n%s", s)
	}

	var top map[string]any
	if err := json.Unmarshal(out, &top); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, s)
	}
	if len(top) != 1 {
		t.Fatalf("top-level keys = %v, want only autoMode", top)
	}
	if _, hasPerms := top["permissions"]; hasPerms {
		t.Errorf("formatted JSON must not contain permissions: %v", top)
	}
	am, ok := top["autoMode"].(map[string]any)
	if !ok {
		t.Fatalf("autoMode is not an object: %#v", top["autoMode"])
	}
	if len(am) != 1 {
		t.Fatalf("autoMode keys = %v, want only environment", am)
	}
	for _, forbidden := range []string{"allow", "soft_deny", "hard_deny", "classifyAllShell"} {
		if _, found := am[forbidden]; found {
			t.Errorf("autoMode must not set %q: %v", forbidden, am)
		}
	}
	var decoded struct {
		AutoMode struct {
			Environment []string `json:"environment"`
		} `json:"autoMode"`
	}
	if err := json.Unmarshal(out, &decoded); err != nil {
		t.Fatalf("unmarshal typed: %v", err)
	}
	wantEnv := []string{"$defaults", "First rule.", "Run satelle --session <session> && check > out"}
	if !slices.Equal(decoded.AutoMode.Environment, wantEnv) {
		t.Errorf("environment = %#v, want %#v", decoded.AutoMode.Environment, wantEnv)
	}

	emptyRules, err := ParseAutoMode(Claude, []byte(" \r\n\t\n"))
	if err != nil {
		t.Fatalf("ParseAutoMode empty: %v", err)
	}
	emptyOut, err := FormatAutoMode(Claude, emptyRules)
	if err != nil {
		t.Fatalf("FormatAutoMode empty: %v", err)
	}
	var emptyDecoded struct {
		AutoMode struct {
			Environment []string `json:"environment"`
		} `json:"autoMode"`
	}
	if err := json.Unmarshal(emptyOut, &emptyDecoded); err != nil {
		t.Fatalf("unmarshal empty: %v", err)
	}
	if want := []string{"$defaults"}; !slices.Equal(emptyDecoded.AutoMode.Environment, want) {
		t.Errorf("empty guidance environment = %#v, want %#v", emptyDecoded.AutoMode.Environment, want)
	}
}

func TestAutoModeOtherHarnessesUnavailable(t *testing.T) {
	for _, h := range []string{Pi, Grok, Cursor} {
		display, err := AutoModeDisplay(h)
		if !errors.Is(err, ErrAutoModeUnavailable) || display != "" {
			t.Errorf("AutoModeDisplay(%q) = (%q, %v), want ErrAutoModeUnavailable", h, display, err)
		}
		if err != nil && !strings.Contains(err.Error(), h) {
			t.Errorf("AutoModeDisplay(%q) error %q does not name harness", h, err.Error())
		}
		src, err := AutoModeSourceOf(h)
		if !errors.Is(err, ErrAutoModeUnavailable) || src != (AutoModeSource{}) {
			t.Errorf("AutoModeSourceOf(%q) = (%+v, %v), want ErrAutoModeUnavailable", h, src, err)
		}
		out, err := FormatAutoMode(h, AutoModeRules{Lines: []string{"guidance"}})
		if !errors.Is(err, ErrAutoModeUnavailable) || len(out) != 0 {
			t.Errorf("FormatAutoMode(%q) = (%q, %v), want ErrAutoModeUnavailable", h, out, err)
		}
		if err != nil && !strings.Contains(err.Error(), h) {
			t.Errorf("FormatAutoMode(%q) error %q does not name harness", h, err.Error())
		}
	}

	for _, call := range []struct {
		name string
		err  error
	}{
		{"AutoModeDisplay", func() error { _, err := AutoModeDisplay("unknown-tool"); return err }()},
		{"AutoModeSourceOf", func() error { _, err := AutoModeSourceOf("unknown-tool"); return err }()},
		{"FormatAutoMode", func() error { _, err := FormatAutoMode("unknown-tool", AutoModeRules{}); return err }()},
	} {
		if call.err == nil {
			t.Errorf("%s(unknown-tool): got nil error", call.name)
			continue
		}
		if errors.Is(call.err, ErrAutoModeUnavailable) {
			t.Errorf("%s(unknown-tool): got ErrAutoModeUnavailable, want unknown harness error", call.name)
		}
		if !strings.Contains(call.err.Error(), `unknown harness "unknown-tool"`) {
			t.Errorf("%s(unknown-tool): error = %q, want unknown harness message", call.name, call.err.Error())
		}
	}
}

func TestInstallAutoModeWrites(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".claude")
	path := filepath.Join(dir, "settings.json")
	res, err := InstallAutoMode(Claude, AutoModeRules{Lines: []string{"a"}})
	if err != nil || !res.NoSettingsDir || res.Changed {
		t.Fatalf("absent ~/.claude: %+v %v", res, err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("~/.claude was created: %v", err)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	res, err = InstallAutoMode(Claude, AutoModeRules{Lines: []string{"a", "b"}})
	if err != nil || !res.Changed || res.Path != path || !slices.Equal(res.Added, []string{"a", "b"}) || len(res.Removed) != 0 {
		t.Fatalf("absent settings: %+v %v", res, err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v, want 0644", st.Mode().Perm())
	}
	if tmps, _ := filepath.Glob(filepath.Join(dir, ".settings.json.*")); len(tmps) != 0 {
		t.Errorf("temp files left: %v", tmps)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	res, err = InstallAutoMode(Claude, AutoModeRules{Lines: []string{"b", "c"}})
	if err != nil || !res.Changed || !slices.Equal(res.Added, []string{"c"}) || !slices.Equal(res.Removed, []string{"a"}) {
		t.Fatalf("update: %+v %v", res, err)
	}
	if st, _ := os.Stat(path); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600 kept", st.Mode().Perm())
	}
	if res, err := InstallAutoMode(Claude, AutoModeRules{Lines: []string{"b", "c"}}); err != nil || res.Changed {
		t.Errorf("current: %+v %v", res, err)
	}
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallAutoMode(Claude, AutoModeRules{Lines: []string{"x"}}); err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("invalid JSON: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "not json" {
		t.Errorf("invalid settings rewritten: %q", b)
	}
	if _, err := InstallAutoMode(Cursor, AutoModeRules{Lines: []string{"x"}}); !errors.Is(err, ErrAutoModeUnavailable) {
		t.Errorf("cursor: %v", err)
	}
	want := slices.DeleteFunc(slices.Clone(Harnesses), func(h string) bool { return h != Claude && h != Agy })
	if got := AutoModeHarnesses(Harnesses); !slices.Equal(got, want) || len(want) != 2 {
		t.Errorf("AutoModeHarnesses = %v, want %v", got, want)
	}
	if display, err := AutoModeDisplay(Agy); err != nil || display != "~/.gemini/antigravity-cli/settings.json" {
		t.Errorf("AutoModeDisplay(%q) = (%q, %v), want ~/.gemini/antigravity-cli/settings.json", Agy, display, err)
	}
	if src, err := AutoModeSourceOf(Claude); err != nil || src.File != "auto-mode.md" || src.Parts || !src.Derive {
		t.Errorf("AutoModeSourceOf(%q) = (%+v, %v)", Claude, src, err)
	}
	if src, err := AutoModeSourceOf(Agy); err != nil || src.File != "agy-permissions.json" || !src.Parts || src.Derive {
		t.Errorf("AutoModeSourceOf(%q) = (%+v, %v)", Agy, src, err)
	}
}

func TestInstallAutoModeRefusesSymlinkedAncestor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on windows")
	}
	setup := func(t *testing.T) (home, outsideDir, outsideSettings string) {
		t.Helper()
		var err error
		if home, err = filepath.EvalSymlinks(t.TempDir()); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		outside, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(outside, "repo", ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		outsideDir = filepath.Join(outside, "repo", "sub")
		if err := os.MkdirAll(filepath.Join(outsideDir, "antigravity-cli"), 0o755); err != nil {
			t.Fatal(err)
		}
		outsideSettings = filepath.Join(outsideDir, "antigravity-cli", "settings.json")
		if err := os.WriteFile(outsideSettings, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		return home, outsideDir, outsideSettings
	}
	rules := AutoModeRules{Allow: []string{"command(go test *)"}}
	untouched := func(t *testing.T, path string, before os.FileInfo) {
		t.Helper()
		after, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(path); string(b) != "{}" || !after.ModTime().Equal(before.ModTime()) {
			t.Errorf("%s was written: %q", path, b)
		}
		if tmps, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".settings.json.*")); len(tmps) != 0 {
			t.Errorf("temp files left: %v", tmps)
		}
	}

	t.Run("gemini symlink", func(t *testing.T) {
		home, outsideDir, outsideSettings := setup(t)
		before, _ := os.Stat(outsideSettings)
		link := filepath.Join(home, ".gemini")
		if err := os.Symlink(outsideDir, link); err != nil {
			t.Fatal(err)
		}
		_, err := InstallAutoMode(Agy, rules)
		if err == nil || !strings.Contains(err.Error(), link+" is a symlink or not a directory") {
			t.Fatalf("err = %v, want %s named as a symlink", err, link)
		}
		untouched(t, outsideSettings, before)
	})
	t.Run("gemini regular file", func(t *testing.T) {
		home, _, _ := setup(t)
		link := filepath.Join(home, ".gemini")
		if err := os.WriteFile(link, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := InstallAutoMode(Agy, rules); err == nil || !strings.Contains(err.Error(), "is a symlink or not a directory") {
			t.Fatalf("err = %v", err)
		}
		if entries, _ := os.ReadDir(home); len(entries) != 1 {
			t.Errorf("home holds %v", entries)
		}
	})
	t.Run("gemini absent", func(t *testing.T) {
		home, _, _ := setup(t)
		res, err := InstallAutoMode(Agy, rules)
		if err != nil || !res.NoSettingsDir || res.Changed {
			t.Fatalf("%+v %v", res, err)
		}
		if entries, _ := os.ReadDir(home); len(entries) != 0 {
			t.Errorf("home holds %v", entries)
		}
	})
	t.Run("antigravity-cli absent", func(t *testing.T) {
		home, _, _ := setup(t)
		if err := os.Mkdir(filepath.Join(home, ".gemini"), 0o755); err != nil {
			t.Fatal(err)
		}
		res, err := InstallAutoMode(Agy, rules)
		if err != nil || !res.NoSettingsDir || res.Changed {
			t.Fatalf("%+v %v", res, err)
		}
		if entries, _ := os.ReadDir(filepath.Join(home, ".gemini")); len(entries) != 0 {
			t.Errorf("~/.gemini holds %v", entries)
		}
	})
	t.Run("real directories", func(t *testing.T) {
		home, _, _ := setup(t)
		dir := filepath.Join(home, ".gemini", "antigravity-cli")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		res, err := InstallAutoMode(Agy, rules)
		if err != nil || !res.Changed || res.Path != filepath.Join(dir, "settings.json") {
			t.Fatalf("%+v %v", res, err)
		}
		if b, _ := os.ReadFile(res.Path); !strings.Contains(string(b), "command(go test *)") {
			t.Errorf("settings = %s", b)
		}
	})
}

func TestAssessAutoModeRouting(t *testing.T) {
	for _, h := range []string{Pi, Grok, Cursor} {
		err := AssessAvailable(h)
		if !errors.Is(err, common.ErrAssessUnavailable) || !strings.Contains(err.Error(), h+" is unavailable for assess") {
			t.Errorf("AssessAvailable(%q) = %v, want unavailable for assess", h, err)
		}
		if _, err := AssessAutoMode(h, AssessInput{}); !errors.Is(err, common.ErrAssessUnavailable) {
			t.Errorf("AssessAutoMode(%q) = %v, want unavailable for assess", h, err)
		}
	}
	if err := AssessAvailable(Agy); err != nil {
		t.Errorf("AssessAvailable(agy) = %v", err)
	}
	a, err := AssessAutoMode(Agy, AssessInput{Commands: []Sourced{{Value: "go", Source: "x.sh:1"}}})
	if err != nil || !strings.Contains(string(a.Body), `"command(go)"`) {
		t.Errorf("AssessAutoMode(agy) = %v\n%s", err, a.Body)
	}
	if err := AssessAvailable(Claude); err != nil {
		t.Errorf("AssessAvailable(claude) = %v", err)
	}
	a, err = AssessAutoMode(Claude, AssessInput{Commands: []Sourced{{Value: "go", Source: "x.sh:1"}}})
	if err != nil || !strings.Contains(string(a.Body), "Running go is a routine step") {
		t.Errorf("AssessAutoMode(claude) = %v\n%s", err, a.Body)
	}
	if err := AssessAvailable("unknown-tool"); err == nil || !strings.Contains(err.Error(), `unknown harness "unknown-tool"`) {
		t.Errorf("AssessAvailable(unknown-tool) = %v", err)
	}
}
