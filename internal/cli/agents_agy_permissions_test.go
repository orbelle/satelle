package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

const (
	agyPermissionsFile = "agy-permissions.json"
	agyRoot            = `{"allow":["command(go test *)","read_file(*)"],"deny":["read_url(*)"]}`
	agyWeb             = `{"allow":["command(npm test && npm run lint > out)","read_file(*)"],"deny":[]}`
	agyGhost           = `{"allow":["command(ghost)"]}`
	agyRegistry        = "[repos.web]\norigin = \"https://github.com/o/web\"\n"
	agySeed            = `{"agentMode":"x","enableTerminalSandbox":true,"toolPermission":"ask","model":"m","trustedWorkspaces":["/w"],"big":12345678901234567890,"permissions":{"allow":["command(custom)"],"deny":["download_url(*)"],"ask":["mcp(*)"]}}`
)

var (
	agyRootRel = config.DefaultDataDir + "/" + agyPermissionsFile
	agyWebRel  = config.DefaultDataDir + "/" + kernel.PartsDir + "/web/" + agyPermissionsFile
	agyRegRel  = config.DefaultDataDir + "/" + reporeg.TrackedFile
)

func agyPermissions(t *testing.T, b []byte) (allow, deny []string) {
	t.Helper()
	var doc struct {
		Permissions struct {
			Allow []string `json:"allow"`
			Deny  []string `json:"deny"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatalf("decode: %v\n%s", err, b)
	}
	return doc.Permissions.Allow, doc.Permissions.Deny
}

func userAgy(t *testing.T, seed string) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	putFile(t, path, seed)
	return path
}

func commitFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	var rels []string
	for rel, body := range files {
		putFile(t, filepath.Join(dir, filepath.FromSlash(rel)), body)
		rels = append(rels, rel)
	}
	gittest.Git(t, dir, append([]string{"add", "--"}, rels...)...)
	gittest.Git(t, dir, append([]string{"commit", "-q", "-m", "agy", "--"}, rels...)...)
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
}

func commitAgy(t *testing.T, dir string) {
	t.Helper()
	commitFiles(t, dir, map[string]string{agyRootRel: agyRoot, agyRegRel: agyRegistry, agyWebRel: agyWeb})
}

func noTemps(t *testing.T, dir string) {
	t.Helper()
	if tmps, _ := filepath.Glob(filepath.Join(dir, ".settings.json.*")); len(tmps) != 0 {
		t.Errorf("temp files left: %v", tmps)
	}
}

var agyMerged = struct{ allow, deny []string }{
	allow: []string{"command(custom)", "command(go test *)", "read_file(*)", "command(npm test && npm run lint > out)"},
	deny:  []string{"download_url(*)", "read_url(*)"},
}

func assertAgyMerged(t *testing.T, path, out string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	allow, deny := agyPermissions(t, b)
	if !slices.Equal(allow, agyMerged.allow) || !slices.Equal(deny, agyMerged.deny) {
		t.Errorf("allow = %q deny = %q, want %q %q\n%s", allow, deny, agyMerged.allow, agyMerged.deny, out)
	}
	was, got := decodeNumbers(t, []byte(agySeed)), decodeNumbers(t, b)
	if len(got) != len(was) {
		t.Errorf("top-level keys = %v, want %v", got, was)
	}
	for k, v := range was {
		if k != "permissions" && !reflect.DeepEqual(got[k], v) {
			t.Errorf("%s = %#v, want %#v", k, got[k], v)
		}
	}
	if perms, _ := got["permissions"].(map[string]any); !reflect.DeepEqual(perms["ask"], []any{"mcp(*)"}) {
		t.Errorf("permissions.ask = %#v", got["permissions"])
	}
	if _, ok := got["hooks"]; ok {
		t.Errorf("settings gained hooks:\n%s", b)
	}
	noTemps(t, filepath.Dir(path))
}

func TestAgentsAutoModeAgyPrintsWithoutWriting(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	putFile(t, filepath.Join(dir, filepath.FromSlash(agyRootRel)), agyRoot)
	putFile(t, filepath.Join(dir, filepath.FromSlash(agyRegRel)), agyRegistry)
	putFile(t, filepath.Join(dir, filepath.FromSlash(agyWebRel)), agyWeb)
	putFile(t, filepath.Join(dir, config.DefaultDataDir, kernel.PartsDir, "ghost", agyPermissionsFile), agyGhost)
	settings := userAgy(t, agySeed)
	state := pin(t, settings)
	_, agentsErr := os.Stat(filepath.Join(dir, ".agents"))

	stdout, stderr, err := runSplit(t, "", "agents", "auto-mode", "agy")
	if err != nil {
		t.Fatalf("agents auto-mode agy: %v\n%s%s", err, stdout, stderr)
	}
	var top map[string]map[string][]string
	if err := json.Unmarshal([]byte(stdout), &top); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if len(top) != 1 || len(top["permissions"]) != 2 {
		t.Fatalf("stdout keys = %v, want only permissions.allow and permissions.deny", top)
	}
	wantAllow := []string{"command(go test *)", "read_file(*)", "command(npm test && npm run lint > out)"}
	if got := top["permissions"]["allow"]; !slices.Equal(got, wantAllow) {
		t.Errorf("allow = %q, want %q", got, wantAllow)
	}
	if got := top["permissions"]["deny"]; !slices.Equal(got, []string{"read_url(*)"}) {
		t.Errorf("deny = %q", got)
	}
	if strings.Contains(stdout, "ghost") || strings.Contains(stdout, "hooks") || strings.Contains(stdout, `\u0026`) {
		t.Errorf("stdout:\n%s", stdout)
	}
	if !strings.Contains(stderr, "belongs in ~/.gemini/antigravity-cli/settings.json") {
		t.Errorf("stderr = %q", stderr)
	}
	if !state.unchanged(t, settings) {
		t.Error("auto-mode agy wrote the user settings")
	}
	if _, err := os.Stat(filepath.Join(dir, ".agents")); (err == nil) != (agentsErr == nil) {
		t.Error("auto-mode agy changed .agents")
	}
	if _, err := os.Stat(filepath.Join(dir, ".antigravity")); err == nil {
		t.Error("auto-mode agy created .antigravity")
	}

	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(agyRootRel))); err != nil {
		t.Fatal(err)
	}
	stdout, _, err = runSplit(t, "", "agents", "auto-mode", "agy")
	if err == nil || ExitCodeOf(err) != ExitError {
		t.Fatalf("missing file: err = %v", err)
	}
	if msg := err.Error(); !strings.Contains(msg, ".satelle/agy-permissions.json is missing") || strings.Contains(msg, "init --print") {
		t.Errorf("missing file: %q", msg)
	}
	if stdout != "" {
		t.Errorf("missing file stdout = %q", stdout)
	}
}

func TestAgentsRefreshMergesAgyPermissions(t *testing.T) {
	isolate(t)
	p1 := harnessProject(t, true)
	harnessProject(t, true)
	commitAgy(t, p1)
	putFile(t, filepath.Join(p1, config.DefaultDataDir, kernel.PartsDir, "ghost", agyPermissionsFile), agyGhost)
	putFile(t, filepath.Join(p1, filepath.FromSlash(agyRootRel)), `{"allow":["command(go test *)","read_file(*)","command(working only)"],"deny":["read_url(*)"]}`)
	path := userAgy(t, agySeed)

	out := must(t, "agents", "refresh")
	assertAgyMerged(t, path, out)
	for _, w := range []string{
		"refreshed agy auto-mode guidance: " + path,
		`+ "allow command(go test *)"`,
		`+ "allow command(npm test && npm run lint > out)"`,
		`+ "deny read_url(*)"`,
		"differs from its copy on refs/remotes/origin/main",
	} {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
	if strings.Contains(out, "working only") || strings.Contains(out, "ghost") {
		t.Errorf("uncommitted or unregistered rules applied:\n%s", out)
	}

	state := pin(t, path)
	out = must(t, "agents", "refresh")
	if !strings.Contains(out, "agy auto-mode guidance is current: "+path) {
		t.Errorf("second refresh:\n%s", out)
	}
	if !state.unchanged(t, path) {
		t.Error("a current settings file was rewritten")
	}
}

func TestAgentsInstallAgyAppliesCommittedPermissions(t *testing.T) {
	isolate(t)
	p1 := harnessProject(t, true)
	commitAgy(t, p1)
	path := userAgy(t, agySeed)
	t.Chdir(p1)
	out := must(t, "agents", "install", "agy")
	assertAgyMerged(t, path, out)
	if !strings.Contains(out, "refreshed agy auto-mode guidance: "+path) {
		t.Errorf("output:\n%s", out)
	}
}

func TestAgentsRefreshAgyNoCommittedRules(t *testing.T) {
	isolate(t)
	p1 := harnessProject(t, true)
	commitFiles(t, p1, map[string]string{agyRegRel: agyRegistry, agyWebRel: agyWeb})
	putFile(t, filepath.Join(p1, filepath.FromSlash(agyRootRel)), agyRoot)
	path := userAgy(t, agySeed)
	state := pin(t, path)
	out := must(t, "agents", "refresh")
	if !state.unchanged(t, path) {
		t.Errorf("settings written with no committed root file:\n%s", out)
	}
	noTemps(t, filepath.Dir(path))
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	out = must(t, "agents", "refresh")
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("settings created with no committed rules: %v\n%s", err, out)
	}
	noTemps(t, filepath.Dir(path))
}

func TestAgentsRefreshAgyPermissionsRefuses(t *testing.T) {
	why := map[string]string{
		"gemini dir symlink into a git tree": "is a symlink or not a directory",
		"parent dir symlink":                 "is a symlink or not a directory",
		"settings symlink":                   "is a symlink or not a regular file",
		"home in git tree":                   "lies inside a git working tree",
		"invalid JSON":                       "do not decode as a JSON object",
		"settings hooks":                     "top-level hooks key",
		"committed root hooks":               "top-level hooks key",
		"committed part hooks":               "top-level hooks key",
	}
	for _, tc := range []string{"gemini dir symlink into a git tree", "parent dir symlink", "settings symlink", "home in git tree", "invalid JSON", "settings hooks", "committed root hooks", "committed part hooks"} {
		t.Run(tc, func(t *testing.T) {
			if runtime.GOOS == "windows" && strings.Contains(tc, "symlink") {
				t.Skip("symlinks need privileges on windows")
			}
			isolate(t)
			p1 := harnessProject(t, true)
			path := userAgy(t, agySeed)
			target := path
			switch tc {
			case "committed root hooks":
				commitFiles(t, p1, map[string]string{agyRootRel: `{"allow":["command(x)"],"hooks":{}}`})
			case "committed part hooks":
				commitFiles(t, p1, map[string]string{agyRootRel: agyRoot, agyRegRel: agyRegistry, agyWebRel: `{"hooks":{"PreToolUse":[]}}`})
			default:
				commitAgy(t, p1)
			}
			switch tc {
			case "gemini dir symlink into a git tree":
				outside, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				gittest.Git(t, outside, "init", "-q")
				sub := filepath.Join(outside, "sub")
				target = filepath.Join(sub, "antigravity-cli", "settings.json")
				putFile(t, target, agySeed)
				gemini := filepath.Join(os.Getenv("HOME"), ".gemini")
				if err := os.RemoveAll(gemini); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(sub, gemini); err != nil {
					t.Fatal(err)
				}
			case "parent dir symlink":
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
				putFile(t, target, agySeed)
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			case "home in git tree":
				gittest.Git(t, os.Getenv("HOME"), "init", "-q")
			case "invalid JSON":
				putFile(t, path, "{not json")
			case "settings hooks":
				putFile(t, path, `{"hooks":{}}`)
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
			noTemps(t, filepath.Dir(target))
		})
	}
}

func TestAgentsHelpDocumentsAgyPermissions(t *testing.T) {
	isolate(t)
	out := must(t, "agents", "--help")
	for _, w := range []string{"claude", "agy", ".satelle/agy-permissions.json", "permissions.allow", "permissions.deny", "~/.gemini/antigravity-cli/settings.json", ".satelle/repos.toml", ".satelle/repos/<part>/agy-permissions.json"} {
		if !strings.Contains(out, w) {
			t.Errorf("agents --help lacks %q", w)
		}
	}
}
