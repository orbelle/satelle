package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gittest"
)

func originFixture(t *testing.T, dir, url string) {
	t.Helper()
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "satelle")
	gittest.Git(t, dir, "branch", "-M", "main")
	gittest.Git(t, dir, "remote", "add", "origin", url)
	gittest.Git(t, dir, "push", "-q", "origin", "main:main")
	gittest.Git(t, dir, "fetch", "-q", "origin", "main")
}

func pinFixture(t *testing.T, dir string) string {
	t.Helper()
	bare := filepath.Join(t.TempDir(), "origin.git")
	gittest.Git(t, dir, "init", "-q", "--bare", "-b", "main", bare)
	originFixture(t, dir, bare)
	must(t, "project", "pin-origin")
	return bare
}

func declaredFixture(t *testing.T, dir string) string {
	t.Helper()
	url, _, shim := gittest.SSHOrigin(t, "origin")
	if !strings.HasPrefix(os.Getenv("PATH"), shim+string(os.PathListSeparator)) {
		t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	declareOrigin(t, dir, url)
	originFixture(t, dir, url)
	return url
}

func declareOrigin(t *testing.T, dir, url string) {
	t.Helper()
	path := filepath.Join(dir, ".satelle", config.ConfigName)
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	body, line := string(b), "origin = \""+url+"\"\n"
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
}

func landFixture(t *testing.T, dir string) {
	t.Helper()
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "land")
	gittest.Git(t, dir, "push", "-q", "origin", "main:main")
	gittest.Git(t, dir, "fetch", "-q", "origin", "main")
}

func landIfPinned(t *testing.T, dir string) {
	t.Helper()
	if gittest.Command(t, dir, "remote", "get-url", "origin").Run() == nil {
		landFixture(t, dir)
	}
}

func (m machine) share(t *testing.T, from machine) {
	t.Helper()
	m.use(t)
	gittest.Git(t, m.dir, "remote", "set-url", "origin", from.origin)
	gittest.Git(t, m.dir, "fetch", "-q", "origin", "main")
	gittest.Git(t, m.dir, "reset", "-q", "--hard", "origin/main")
	must(t, "project", "pin-origin", "--replace")
}
