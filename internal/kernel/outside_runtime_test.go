package kernel

import (
	"os"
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

var testFactories sync.Map

func sshOrigin(t testing.TB, name string) (url, bare string) {
	t.Helper()
	url, bare, shim := gittest.SSHOrigin(t, name)
	if !strings.HasPrefix(os.Getenv("PATH"), shim+string(os.PathListSeparator)) {
		t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	return url, bare
}

func pinTestOrigin(t testing.TB, top, runtime string) {
	t.Helper()
	url, _ := sshOrigin(t, "origin")
	if strings.Contains("\n"+gittest.Git(t, top, "remote")+"\n", "\norigin\n") {
		gittest.Git(t, top, "remote", "set-url", "origin", url)
	} else {
		gittest.Git(t, top, "remote", "add", "origin", url)
	}
	gittest.Git(t, top, "push", "-q", "origin", "main:main")
	gittest.Git(t, top, "fetch", "-q", "origin", "main")
	factory := gittest.Factory(t, t.TempDir(), map[string]gittest.Registered{"origin": {Origin: url, Path: top}})
	testFactories.Store(runtime, []string{factory})
	t.Cleanup(func() { testFactories.Delete(runtime) })
}

func registeredPin(k *Kernel, runtime string) {
	if v, ok := testFactories.Load(runtime); ok {
		k.PinSources.Factories = v.([]string)
	}
}

func landMain(t testing.TB, top string) {
	t.Helper()
	gittest.Git(t, top, "push", "-q", "origin", "main:main")
	gittest.Git(t, top, "fetch", "-q", "origin", "main")
}
