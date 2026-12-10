//go:build !windows

package gate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/workflow"
)

func TestCursorErrorResultIsAnError(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "cursor-agent")
	stream := `{"type":"result","subtype":"error","is_error":true,"result":"quota exceeded"}`
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ncat >/dev/null\necho '"+stream+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gates := map[string]workflow.Gate{"g": {Skill: "judge", Agent: "c"}}
	r, _ := setup([]workflow.Group{{Mode: workflow.Sequential, Gates: []string{"g"}}}, gates)
	r.Agents["c"] = agent.Binding{Name: "c", Command: bin, Model: "m", Tools: []string{"Read", "Grep", "Glob"}}
	r.Dispatcher = agent.Runner{}
	rs, pass := r.Execute(context.Background())
	if pass || len(rs) != 1 || rs[0].Result != Error {
		t.Fatalf("pass %v, results %+v", pass, rs)
	}
	first, second, _ := strings.Cut(rs[0].Notes, "\n")
	if !strings.HasPrefix(first, "c (model m, command ") || !strings.Contains(first, "no fallback stands in: dispatch failed:") ||
		!strings.Contains(first, "quota exceeded") || !strings.Contains(first, "fix:") || !strings.HasPrefix(second, "dispatch failed:") {
		t.Fatalf("notes %q", rs[0].Notes)
	}
}
