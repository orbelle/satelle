package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

var outsideRoots sync.Map

func outsideRuntime(t testing.TB, root string) string {
	t.Helper()
	if d, ok := outsideRoots.Load(root); ok {
		return d.(string)
	}
	d := t.TempDir()
	outsideRoots.Store(root, d)
	return d
}

func sshOrigin(t testing.TB, name string) (url, bare string) {
	t.Helper()
	url, bare, shim := gittest.SSHOrigin(t, name)
	if !strings.HasPrefix(os.Getenv("PATH"), shim+string(os.PathListSeparator)) {
		t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	return url, bare
}

func pinTestOrigin(t testing.TB, top string) {
	t.Helper()
	url, _ := sshOrigin(t, "origin")
	if strings.Contains("\n"+gittest.Git(t, top, "remote")+"\n", "\norigin\n") {
		gittest.Git(t, top, "remote", "set-url", "origin", url)
	} else {
		gittest.Git(t, top, "remote", "add", "origin", url)
	}
	declareOnMain(t, top, url)
	gittest.Git(t, top, "push", "-q", "origin", "main:main")
	gittest.Git(t, top, "fetch", "-q", "origin", "main")
}

func declareOnMain(t testing.TB, top, url string) {
	t.Helper()
	dir := top
	if gittest.Git(t, top, "branch", "--show-current") != "main" {
		dir = filepath.Join(t.TempDir(), "main")
		gittest.Git(t, top, "worktree", "add", "-q", dir, "main")
		defer gittest.Git(t, top, "worktree", "remove", "--force", dir)
	}
	path := filepath.Join(dir, ".satelle", "satelle.toml")
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	line := "origin = \"" + url + "\"\n"
	body := string(b)
	if i := strings.Index(body, "[repo]\n"); i >= 0 {
		body = body[:i+len("[repo]\n")] + line + body[i+len("[repo]\n"):]
	} else {
		if body != "" && !strings.HasSuffix(body, "\n") {
			body += "\n"
		}
		body += "[repo]\n" + line
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, dir, "add", ".satelle/satelle.toml")
	gittest.Git(t, dir, "commit", "-q", "-m", "declare origin")
}

func landMain(t testing.TB, top string) {
	t.Helper()
	gittest.Git(t, top, "push", "-q", "origin", "main:main")
	gittest.Git(t, top, "fetch", "-q", "origin", "main")
}
