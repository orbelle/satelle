package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func hookDenyPayload(tool string, input map[string]string) string {
	b, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": tool, "tool_input": input})
	return string(b)
}

func TestHookDenyAnswersTheDenyEnvelope(t *testing.T) {
	isolate(t)
	deny := func(payload string, rules ...string) string {
		t.Helper()
		args := []string{"hook", "deny", "--harness", "pi"}
		for _, r := range rules {
			args = append(args, "--rule", r)
		}
		out, err := run(t, payload, args...)
		if err != nil {
			t.Fatalf("hook deny: %v\n%s", err, out)
		}
		return out
	}
	const rule = "Bash(satelle story set:*)"

	out := deny(hookDenyPayload("Bash", map[string]string{"command": "satelle story set sto_1 --status done"}), rule)
	var env struct {
		HookSpecificOutput struct {
			PermissionDecision       string `json:"permissionDecision"`
			PermissionDecisionReason string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("deny envelope does not decode: %v\n%s", err, out)
	}
	if env.HookSpecificOutput.PermissionDecision != "deny" || !strings.Contains(env.HookSpecificOutput.PermissionDecisionReason, rule) {
		t.Errorf("envelope %+v", env)
	}

	if out := deny(hookDenyPayload("Bash", map[string]string{"command": "go test ./..."}), rule); strings.TrimSpace(out) != "" {
		t.Errorf("go test answered %q, want nothing", out)
	}
	if out := deny(hookDenyPayload("Edit", map[string]string{"file_path": "a.go"}), rule); strings.TrimSpace(out) != "" {
		t.Errorf("an edit answered %q, want nothing", out)
	}
	if out := deny(hookDenyPayload("Bash", map[string]string{"command": "go test ./..."}), "Bash(git push:*)"); !strings.Contains(out, `"deny"`) {
		t.Errorf("an unparseable rule answered %q, want a deny", out)
	}
}

func TestHookDenyIsHidden(t *testing.T) {
	isolate(t)
	out := must(t, "hook", "--help")
	if strings.Contains(out, "deny") {
		t.Errorf("satelle hook --help lists deny:\n%s", out)
	}
}
