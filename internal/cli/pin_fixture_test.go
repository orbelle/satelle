package cli

import (
	"path/filepath"
	"testing"

	"github.com/bobmcallan/satelle/internal/gittest"
)

func pinFixture(t *testing.T, dir string) string {
	t.Helper()
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "satelle")
	gittest.Git(t, dir, "branch", "-M", "main")
	bare := filepath.Join(t.TempDir(), "origin.git")
	gittest.Git(t, dir, "init", "-q", "--bare", "-b", "main", bare)
	gittest.Git(t, dir, "remote", "add", "origin", bare)
	gittest.Git(t, dir, "push", "-q", "origin", "main:main")
	gittest.Git(t, dir, "fetch", "-q", "origin", "main")
	must(t, "project", "pin-origin")
	return bare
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
