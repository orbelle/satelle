package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/kernel"
)

func attachThenLoseBlob(t *testing.T, dir string) (id, runtime, msg string) {
	t.Helper()
	id = createID(t, "story", "create", "--title", "docs")
	body := []byte("# plan\n")
	if err := os.WriteFile(filepath.Join(dir, "plan.md"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	must(t, "story", "attach", id, "--name", "plan", "--file", "plan.md")
	runtime = strings.TrimSpace(must(t, "runtime", "path"))
	sum := sha256.Sum256(body)
	if err := os.Remove(filepath.Join(runtime, "blobs", hex.EncodeToString(sum[:]))); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, "", "story", "attachment", id, "plan")
	if err == nil {
		t.Fatalf("story attachment with its blob file missing succeeded:\n%s", out)
	}
	return id, runtime, err.Error()
}

func wantAll(t *testing.T, msg string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(msg, w) {
			t.Errorf("error does not name %q:\n%s", w, msg)
		}
	}
}

func TestAttachmentMissingBlobNamesGitKey(t *testing.T) {
	dir := isolate(t)
	must(t, "init")
	id, runtime, msg := attachThenLoseBlob(t, dir)
	wantAll(t, msg, id, `"plan"`, "runtime "+runtime, "repository root "+dir, "git common dir "+filepath.Join(dir, ".git"))
	if strings.Contains(msg, "path fallback") {
		t.Errorf("a git-keyed runtime is described as the path fallback:\n%s", msg)
	}
}

func TestAttachmentMissingBlobNamesPathFallback(t *testing.T) {
	isolate(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := kernel.Init(filepath.Join(dir, config.DefaultDataDir)); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	id, runtime, msg := attachThenLoseBlob(t, dir)
	wantAll(t, msg, id, `"plan"`, "runtime "+runtime, "repository root "+dir, "path fallback")
	if strings.Contains(msg, "git common dir") {
		t.Errorf("a path-keyed runtime is described as keyed by a git common dir:\n%s", msg)
	}
}

func TestRuntimeOriginNode(t *testing.T) {
	got := repo{Runtime: "/rt/node-x", Node: "n1"}.runtimeOrigin()
	if !strings.Contains(got, "runtime /rt/node-x") || !strings.Contains(got, "node n1") || !strings.Contains(got, config.NodeRunEnv) {
		t.Errorf("node runtime origin: %s", got)
	}
	for _, bad := range []string{"git common dir", "path fallback"} {
		if strings.Contains(got, bad) {
			t.Errorf("node runtime origin claims a key derivation (%q): %s", bad, got)
		}
	}
}
