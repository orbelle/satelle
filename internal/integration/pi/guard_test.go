package pi

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/integration/common"
)

var performerDenies = []string{"Bash(satelle story set:*)", "Bash(satelle task set:*)", "Bash(satelle execution set:*)"}

func shellRequest(deny ...string) common.Request {
	return common.Request{
		Binding: common.Binding{Command: "pi", Tools: []string{"Read", "Grep", "Glob", "Edit", "Write", "Bash"}},
		Deny:    deny,
	}
}

func TestArgvGuardsAShellPerformer(t *testing.T) {
	argv, err := Dispatch{}.Argv(shellRequest(performerDenies...))
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(argv, "--extension")
	if i < 0 || i+1 >= len(argv) || argv[i+1] != guardPlaceholder {
		t.Fatalf("argv carries no --extension %s: %v", guardPlaceholder, argv)
	}
}

func TestArgvRefusesAScopedDenyTheGuardCannotDecide(t *testing.T) {
	_, err := Dispatch{}.Argv(shellRequest(append(performerDenies, "Bash(git push:*)")...))
	if err == nil || !strings.Contains(err.Error(), "Bash(git push:*)") {
		t.Fatalf("err %v, want Bash(git push:*) refused", err)
	}
	for _, d := range performerDenies {
		if strings.Contains(err.Error(), d) {
			t.Errorf("refusal names the guarded deny %s: %v", d, err)
		}
	}
}

func TestArgvLeavesAGrantWithNoShellUnguarded(t *testing.T) {
	req := common.Request{Binding: common.Binding{Command: "pi", Tools: []string{"Read", "Grep", "Glob"}}}
	bare, err := Dispatch{}.Argv(req)
	if err != nil {
		t.Fatal(err)
	}
	req.Deny = performerDenies
	denied, err := Dispatch{}.Argv(req)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(denied, "--extension") || !slices.Equal(bare, denied) {
		t.Fatalf("read-only argv changed with the performer denies:\n%v\n%v", bare, denied)
	}
}

func TestGuardedArgvWritesTheGuardOutsideTheWorkTreeAndRemovesIt(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	bin := filepath.Join(t.TempDir(), "satelle")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	prev := executable
	executable = func() (string, error) { return bin, nil }
	t.Cleanup(func() { executable = prev })
	req := shellRequest(performerDenies...)
	req.Dir = t.TempDir()
	argv, cleanup, err := guardedArgv(req)
	if err != nil {
		t.Fatal(err)
	}
	path := argv[slices.Index(argv, "--extension")+1]
	if !strings.HasPrefix(path, tmp) || strings.HasPrefix(path, req.Dir) || filepath.Base(path) != guardFile {
		t.Fatalf("guard at %s, want it under %s", path, tmp)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"`+bin+`"`) || !strings.Contains(string(body), `"--rule","Bash(satelle task set:*)"`) {
		t.Fatalf("guard body:\n%s", body)
	}
	cleanup()
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("guard dir left behind: %v", err)
	}
}

func TestGuardBinaryFindsSatelle(t *testing.T) {
	dir := t.TempDir()
	prev := executable
	t.Cleanup(func() { executable = prev })
	executable = func() (string, error) { return filepath.Join(dir, "satelle"), nil }
	if got, err := guardBinary(); err != nil || got != filepath.Join(dir, "satelle") {
		t.Fatalf("satelle itself: %q %v", got, err)
	}
	executable = func() (string, error) { return filepath.Join(dir, "satelled"), nil }
	if _, err := guardBinary(); err == nil || !strings.Contains(err.Error(), "no satelle sits beside it") {
		t.Fatalf("satelled with no satelle beside it: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "satelle"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := guardBinary(); err != nil || got != filepath.Join(dir, "satelle") {
		t.Fatalf("satelled with satelle beside it: %q %v", got, err)
	}
}
