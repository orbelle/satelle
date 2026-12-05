package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceSetupProblems(t *testing.T) {
	root := t.TempDir()
	if errs := WorkspaceSetupProblems(root); errs != nil {
		t.Fatalf("absent file: %v", errs)
	}
	p := filepath.Join(root, WorkspaceSetupFile)
	if err := os.WriteFile(p, []byte("+++\ntype = \"workspace-setup\"\n+++\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	errs := WorkspaceSetupProblems(root)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "workspace-setup.md: front matter: factory: is required") {
		t.Fatalf("missing factory: %v", errs)
	}
	if err := os.WriteFile(p, []byte("+++\ntype = \"other\"\n+++\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	errs = WorkspaceSetupProblems(root)
	if len(errs) != 2 {
		t.Fatalf("want a problem each for type and factory: %v", errs)
	}
	for _, e := range errs {
		if !strings.HasPrefix(e.Error(), "workspace-setup.md: front matter: ") {
			t.Errorf("problem %q does not name the file", e)
		}
	}
	if err := os.WriteFile(p, []byte("+++\ntype = \"workspace-setup\"\n[factory]\nname = \"factory\"\norigin = \"https://github.com/example/factory\"\n+++\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if errs := WorkspaceSetupProblems(root); errs != nil {
		t.Fatalf("valid file: %v", errs)
	}
}
