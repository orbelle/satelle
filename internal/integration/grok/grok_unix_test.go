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

func runTargetEnv(t *testing.T, foreign bool) {
	setForeign(t, foreign)
	bin, dir := grokShim(t)
	environ := []string{"PATH=" + os.Getenv("PATH"), "GROK_SANDBOX=workspace", "__GROK_INSIDE_BWRAP=1", "KEEP=1"}
	orig := slices.Clone(environ)
	req := common.Request{
		Binding: common.Binding{Name: "r", Command: bin, Tools: []string{"Read", "Grep", "Glob"}},
		Prompt:  "p",
		Dir:     t.TempDir(),
		Target:  &common.Target{Worktree: "/tgt", Confined: true, Environ: environ},
		Env:     []string{"GROK_SANDBOX=strict", "OTHER=2"},
	}
	res, err := Dispatch{}.Run(context.Background(), req)
	if err != nil || res.Text != "ok" {
		t.Fatalf("run %+v %v", res, err)
	}
	argv := shimLines(t, dir, "argv")
	i := slices.Index(argv, "--sandbox")
	if foreign && i >= 0 {
		t.Fatalf("foreign argv %q", argv)
	}
	if !foreign && (i < 0 || argv[i+1] != "read-only") {
		t.Fatalf("argv %q", argv)
	}
	env := shimLines(t, dir, "env")
	for _, kv := range env {
		if strings.HasPrefix(kv, "GROK_SANDBOX=") || strings.HasPrefix(kv, "__GROK_INSIDE_BWRAP=") {
			t.Fatalf("grok env leaked %q", kv)
		}
	}
	if !slices.Contains(env, "KEEP=1") || !slices.Contains(env, "OTHER=2") {
		t.Fatalf("env %q", env)
	}
	if !slices.Equal(req.Target.Environ, orig) {
		t.Fatalf("caller environ changed %q", req.Target.Environ)
	}
}

func TestRunTargetEnvForeign(t *testing.T) { runTargetEnv(t, true) }

func TestRunTargetEnvNotForeign(t *testing.T) { runTargetEnv(t, false) }

func TestRunTargetUnconfined(t *testing.T) {
	for _, foreign := range []bool{true, false} {
		setForeign(t, foreign)
		bin, dir := grokShim(t)
		req := common.Request{
			Binding: common.Binding{Name: "r", Command: bin, Tools: []string{"Read", "Grep", "Glob"}},
			Dir:     t.TempDir(),
			Target:  &common.Target{Worktree: "/tgt", Confined: true},
			Env:     []string{"GROK_SANDBOX=strict"},
		}
		if _, err := (Dispatch{}).Run(context.Background(), req); !errors.Is(err, common.ErrUnconfined) {
			t.Fatalf("foreign=%v err %v", foreign, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "argv")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("foreign=%v grok started: %v", foreign, err)
		}
	}
}
