// Package checkout opens the kernel of a satelle checkout on this machine:
// the part of the CLI's open path that is not CLI-specific, shared by the CLI
// and by satelled's answer call so both record the same origin, identity and
// user.
package checkout

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

// Repo is a located checkout: its .satelle data dir, its work tree and its
// runtime dir.
type Repo struct {
	DataDir string
	Tree    string
	Runtime string
	GitEnv  []string
	// KeyRoot is the repository root the runtime key was derived from, and
	// KeyCommon its git common dir ("" when the path fallback derived it).
	KeyRoot   string
	KeyCommon string
}

// Locate resolves the checkout whose data dir is dataDir: its git top level
// (else the data dir's parent) and its runtime dir, pinning the data dir to
// its git common dir in the repository registry.
func Locate(dataDir string, gitEnv []string) Repo {
	return LocateTree(dataDir, TopLevel(filepath.Dir(dataDir), gitEnv), gitEnv)
}

// TopLevel is tree's git top level, else tree itself.
func TopLevel(tree string, gitEnv []string) string {
	if top, err := (gitfacts.Repo{Dir: Canonical(tree), Env: gitEnv}).TopLevel(); err == nil && top != "" {
		return top
	}
	return tree
}

// LocateTree is Locate with the work tree already known.
func LocateTree(dataDir, tree string, gitEnv []string) Repo {
	keyRoot := filepath.Dir(dataDir)
	runtime, common := config.RuntimeIdentityEnv(keyRoot, gitEnv)
	reporeg.Pin(dataDir, common)
	return Repo{DataDir: dataDir, Tree: Canonical(tree), Runtime: runtime, GitEnv: gitEnv, KeyRoot: keyRoot, KeyCommon: common}
}

// Options are the parts of an open the caller decides.
type Options struct {
	// ReadOnly, when set, is why the ledger may be read but not written.
	ReadOnly string
	// Harness is the origin's harness (hook.Caller for a person's command).
	Harness string
	// Node marks a node run, whose runtime dir belongs to the node: the
	// repo path marker and machine mark are not written.
	Node bool
}

// Open opens r's kernel with this machine's id and host, the signed-in
// person's identity and principal, the origin every append records, and the
// seat user.
func Open(r Repo, o Options) (*kernel.Kernel, error) {
	if err := os.MkdirAll(r.Runtime, 0o755); err != nil {
		return nil, err
	}
	if !o.Node {
		_ = config.WriteRepoPathMarker(r.Runtime, filepath.Dir(r.DataDir), r.GitEnv)
		_ = config.MarkMachineRuntime(r.Runtime)
	}
	k, err := kernel.Open(kernel.Options{Root: r.DataDir, Runtime: r.Runtime, Dir: r.Tree, ReadOnly: o.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("%w\nrun `satelle validate` for every problem", err)
	}
	k.Machine, _ = config.MachineID(config.GlobalDir())
	k.Host, _ = os.Hostname()
	gc, gerr := config.LoadGlobal()
	if gerr == nil {
		k.CapacityCooldown, _ = gc.Judge.Cooldown()
		k.Identity, k.Principal = hosted.SignedInAccount(gc)
	}
	if err := k.SetOrigin(k.Machine, ledger.EnvRole(config.WorkerFromEnv()), o.Harness); err != nil {
		k.Close()
		return nil, err
	}
	k.User = func() string { return SeatUser(k.Host) }
	return k, nil
}

// SignedInAccount is hosted.SignedInAccount under this machine's global
// config, or "" when that config cannot be read.
func SignedInAccount() (identity, principal string) {
	gc, err := config.LoadGlobal()
	if err != nil {
		return "", ""
	}
	return hosted.SignedInAccount(gc)
}

// SignedInIdentity is the signed-in person's identity, or "".
func SignedInIdentity() string {
	identity, _ := SignedInAccount()
	return identity
}

// SeatUser is who holds a seat taken here: the signed-in identity, else
// user@host for the OS user, else "".
func SeatUser(host string) string {
	if id := SignedInIdentity(); id != "" {
		return id
	}
	u := config.OSUser()
	if u == "" {
		return ""
	}
	return u + "@" + host
}

// Canonical is p made absolute with its symlinks resolved, cleaned.
func Canonical(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return filepath.Clean(p)
}
