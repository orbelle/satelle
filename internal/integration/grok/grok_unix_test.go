//go:build !windows

package grok

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/integration/common"
)

func grokShim(t *testing.T) (bin, dir string) {
	t.Helper()
	dir = t.TempDir()
	bin = filepath.Join(dir, "grok")
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > " + filepath.Join(dir, "argv") +
		"\nenv > " + filepath.Join(dir, "env") + "\nprintf '{\"text\":\"ok\"}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, dir
}

func shimLines(t *testing.T, dir, name string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

func hasGrokSandboxEnv(env []string) bool {
	return slices.ContainsFunc(env, func(kv string) bool {
		return strings.HasPrefix(kv, "GROK_SANDBOX=") || strings.HasPrefix(kv, "__GROK_INSIDE_BWRAP=")
	})
}

func TestRunDropsGrokSandboxEnv(t *testing.T) {
	read := []string{"Read", "Grep", "Glob"}
	write := []string{"Read", "Grep", "Glob", "Edit", "Write"}
	for _, tc := range []struct {
		name   string
		tools  []string
		target bool
	}{
		{"target judge", read, true},
		{"self judge", read, false},
		{"self performer", write, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, dir := grokShim(t)
			req := common.Request{
				Binding: common.Binding{Name: "r", Command: bin, Tools: tc.tools},
				Prompt:  "p",
				Dir:     t.TempDir(),
				Env:     []string{"GROK_SANDBOX=strict", "OTHER=2"},
			}
			var orig []string
			if tc.target {
				environ := []string{"PATH=" + os.Getenv("PATH"), "GROK_SANDBOX=workspace", "__GROK_INSIDE_BWRAP=1", "KEEP=1"}
				orig = slices.Clone(environ)
				req.Target = &common.Target{Worktree: "/tgt", Confined: true, Environ: environ}
			} else {
				t.Setenv("GROK_SANDBOX", "workspace")
				t.Setenv("__GROK_INSIDE_BWRAP", "1")
			}
			res, err := Dispatch{}.Run(context.Background(), req)
			if err != nil || res.Text != "ok" {
				t.Fatalf("run %+v %v", res, err)
			}
			if argv := shimLines(t, dir, "argv"); slices.Contains(argv, "--sandbox") {
				t.Fatalf("argv %q", argv)
			}
			env := shimLines(t, dir, "env")
			if hasGrokSandboxEnv(env) {
				t.Fatalf("grok env leaked a sandbox variable: %q", env)
			}
			if !slices.Contains(env, "OTHER=2") || (tc.target && !slices.Contains(env, "KEEP=1")) {
				t.Fatalf("env %q", env)
			}
			if tc.target && !slices.Equal(req.Target.Environ, orig) {
				t.Fatalf("caller environ changed %q", req.Target.Environ)
			}
			if len(req.DropEnv) != 0 {
				t.Fatalf("caller DropEnv changed %q", req.DropEnv)
			}
		})
	}
}

func TestRunTargetUnconfined(t *testing.T) {
	bin, dir := grokShim(t)
	req := common.Request{
		Binding: common.Binding{Name: "r", Command: bin, Tools: []string{"Read", "Grep", "Glob"}},
		Dir:     t.TempDir(),
		Target:  &common.Target{Worktree: "/tgt", Confined: true},
		Env:     []string{"GROK_SANDBOX=strict"},
	}
	if _, err := (Dispatch{}).Run(context.Background(), req); !errors.Is(err, common.ErrUnconfined) {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "argv")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("grok started: %v", err)
	}
}
