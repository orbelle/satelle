package kernel

import (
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

func pinTestOrigin(t testing.TB, top, runtime string) {
	t.Helper()
	bare := filepath.Join(t.TempDir(), "origin.git")
	gittest.Git(t, top, "init", "-q", "--bare", "-b", "main", bare)
	if strings.Contains("\n"+gittest.Git(t, top, "remote")+"\n", "\norigin\n") {
		gittest.Git(t, top, "remote", "set-url", "origin", bare)
	} else {
		gittest.Git(t, top, "remote", "add", "origin", bare)
	}
	gittest.Git(t, top, "push", "-q", "origin", "main:main")
	gittest.Git(t, top, "fetch", "-q", "origin", "main")
	if _, _, err := PinOrigin(PinRequest{Runtime: runtime, Top: top}); err != nil {
		t.Fatal(err)
	}
}

func landMain(t testing.TB, top string) {
	t.Helper()
	gittest.Git(t, top, "push", "-q", "origin", "main:main")
	gittest.Git(t, top, "fetch", "-q", "origin", "main")
}
