package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
)

func searchPayload(session, cwd, tool, path string) string {
	in := map[string]string{"pattern": "x"}
	if path != "" {
		in["path"] = path
	}
	b, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse", "session_id": session, "cwd": cwd, "tool_name": tool, "tool_input": in,
	})
	return string(b)
}

func TestHookGateRefusesSearchOverTheKey(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	home := os.Getenv("HOME")
	if _, err := config.AnswerKey(config.GlobalDir()); err != nil {
		t.Fatal(err)
	}
	satelleHome := filepath.Join(home, ".satelle")
	volume := filepath.VolumeName(home) + string(filepath.Separator)
	for _, c := range []struct{ tool, cwd, path string }{
		{"Grep", dir, filepath.Join(satelleHome, "answer-key")},
		{"Grep", dir, satelleHome},
		{"Grep", dir, home},
		{"Grep", dir, volume},
		{"Grep", home, ""},
		{"Glob", dir, home},
	} {
		if got := claudeDenyReason(t, searchPayload("s-1", c.cwd, c.tool, c.path)); !strings.Contains(got, "answer-key") {
			t.Errorf("%s %q from %s: reason %q, want the answer key refusal", c.tool, c.path, c.cwd, got)
		}
	}
	for _, line := range []string{"cat ~/.satelle/[a]*", "rg x ~"} {
		if got := claudeDenyReason(t, claudePayload("s-1", dir, "Bash", "", line)); !strings.Contains(got, "answer-key") {
			t.Errorf("Bash %q: reason %q, want the answer key refusal", line, got)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ tool, cwd, path string }{
		{"Grep", dir, filepath.Join(dir, "internal")},
		{"Grep", dir, ""},
		{"Glob", dir, dir},
	} {
		if got := claudeDenyReason(t, searchPayload("s-1", c.cwd, c.tool, c.path)); got != "" {
			t.Errorf("%s %q from %s refused: %s", c.tool, c.path, c.cwd, got)
		}
	}
}
