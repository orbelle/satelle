//go:build unix

package pi

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const guardDriver = `import ext from "./guard.mts";
let handler;
ext({ on(name, fn) { if (name === "tool_call") handler = fn; } });
const r = await handler({ toolName: process.env.CASE_TOOL, input: { command: "satelle story set sto_1 --status done", path: "a.go" } }, { cwd: process.cwd() });
console.log(JSON.stringify(r === undefined ? { undef: true } : r));
`

const guardFake = `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_CALLS"
cat >> "$FAKE_CALLS"
printf '\n' >> "$FAKE_CALLS"
case "$FAKE_MODE" in
deny) printf '%s' '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"no story set"}}' ;;
garbage) printf 'garbage' ;;
fail) exit 1 ;;
esac
exit 0
`

func TestPiGuardBlocksOnDenyAndFailsClosed(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	if out, err := exec.Command(node, "--experimental-strip-types", "-e", "").CombinedOutput(); err != nil {
		t.Skipf("node rejects --experimental-strip-types (needs 22.6 or later): %v\n%s", err, out)
	}
	dir := t.TempDir()
	fake := filepath.Join(dir, "fake", "satelle")
	pathFake := filepath.Join(dir, "path", "satelle")
	pathCalls := filepath.Join(dir, "path-calls")
	for name, body := range map[string]string{
		fake:                             guardFake,
		pathFake:                         "#!/bin/sh\necho called > " + pathCalls + "\n",
		filepath.Join(dir, "driver.mjs"): guardDriver,
	} {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	rules := []string{"Bash(satelle story set:*)", "Bash(satelle task set:*)"}
	type result struct {
		Undef  bool   `json:"undef"`
		Block  bool   `json:"block"`
		Reason string `json:"reason"`
	}
	runCase := func(t *testing.T, bin, mode, tool string) (result, string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "guard.mts"), Guard(bin, rules), 0o644); err != nil {
			t.Fatal(err)
		}
		calls := filepath.Join(t.TempDir(), "calls")
		if err := os.WriteFile(calls, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(node, "--experimental-strip-types", "driver.mjs")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(pathFake)+string(os.PathListSeparator)+os.Getenv("PATH"),
			"FAKE_MODE="+mode, "FAKE_CALLS="+calls, "CASE_TOOL="+tool)
		stdout, err := cmd.Output()
		if err != nil {
			var stderr []byte
			if ee, ok := err.(*exec.ExitError); ok {
				stderr = ee.Stderr
			}
			t.Fatalf("node driver: %v\n%s\n%s", err, stdout, stderr)
		}
		var r result
		if err := json.Unmarshal([]byte(strings.TrimSpace(string(stdout))), &r); err != nil {
			t.Fatalf("driver output: %v\n%s", err, stdout)
		}
		got, _ := os.ReadFile(calls)
		return r, string(got)
	}

	t.Run("deny blocks with satelle's reason", func(t *testing.T) {
		r, calls := runCase(t, fake, "deny", "bash")
		if !r.Block || r.Reason != "no story set" {
			t.Errorf("%+v", r)
		}
		if !strings.Contains(calls, "hook deny --harness pi --rule Bash(satelle story set:*) --rule Bash(satelle task set:*)") {
			t.Errorf("fake satelle argv: %q", calls)
		}
		var payload struct {
			Event     string            `json:"hook_event_name"`
			Tool      string            `json:"tool_name"`
			ToolInput map[string]string `json:"tool_input"`
		}
		lines := strings.Split(strings.TrimSpace(calls), "\n")
		if err := json.Unmarshal([]byte(lines[len(lines)-1]), &payload); err != nil || payload.Event != "PreToolUse" || payload.Tool != "Bash" || payload.ToolInput["command"] != "satelle story set sto_1 --status done" {
			t.Errorf("payload %+v %v: %q", payload, err, calls)
		}
	})
	t.Run("an empty answer allows", func(t *testing.T) {
		if r, _ := runCase(t, fake, "allow", "bash"); !r.Undef {
			t.Errorf("%+v", r)
		}
	})
	t.Run("a missing satelle blocks", func(t *testing.T) {
		if r, _ := runCase(t, filepath.Join(dir, "missing", "satelle"), "allow", "bash"); !r.Block || !strings.Contains(r.Reason, "could not decide") {
			t.Errorf("%+v", r)
		}
	})
	t.Run("an answer that does not decode blocks", func(t *testing.T) {
		if r, _ := runCase(t, fake, "garbage", "bash"); !r.Block || !strings.Contains(r.Reason, "could not decide") {
			t.Errorf("%+v", r)
		}
	})
	t.Run("a satelle that exits non-zero blocks", func(t *testing.T) {
		if r, _ := runCase(t, fake, "fail", "bash"); !r.Block || !strings.Contains(r.Reason, "could not decide") {
			t.Errorf("%+v", r)
		}
	})
	t.Run("other tools pass untouched", func(t *testing.T) {
		r, calls := runCase(t, fake, "deny", "read")
		if !r.Undef || calls != "" {
			t.Errorf("%+v, calls %q", r, calls)
		}
	})
	if _, err := os.Stat(pathCalls); !os.IsNotExist(err) {
		t.Errorf("the satelle on PATH was invoked: %v", err)
	}
}
