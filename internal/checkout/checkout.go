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

type Repo struct {
	DataDir   string
	Tree      string
	Runtime   string
	GitEnv    []string
	KeyRoot   string
	KeyCommon string
}

func Locate(dataDir string, gitEnv []string) Repo {
	return LocateTree(dataDir, TopLevel(filepath.Dir(dataDir), gitEnv), gitEnv)
}

func TopLevel(tree string, gitEnv []string) string {
	if top, err := (gitfacts.Repo{Dir: Canonical(tree), Env: gitEnv}).TopLevel(); err == nil && top != "" {
		return top
	}
	return tree
}

func LocateTree(dataDir, tree string, gitEnv []string) Repo {
	keyRoot := filepath.Dir(dataDir)
	runtime, common := config.RuntimeIdentityEnv(keyRoot, gitEnv)
	reporeg.Pin(dataDir, common)
	return Repo{DataDir: dataDir, Tree: Canonical(tree), Runtime: runtime, GitEnv: gitEnv, KeyRoot: keyRoot, KeyCommon: common}
}

type Options struct {
	ReadOnly string
	Harness  string
	Node     bool
}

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
	k.NodeRun = o.Node
	return k, nil
}

func SignedInAccount() (identity, principal string) {
	gc, err := config.LoadGlobal()
	if err != nil {
		return "", ""
	}
	return hosted.SignedInAccount(gc)
}

func SignedInIdentity() string {
	identity, _ := SignedInAccount()
	return identity
}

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

func Canonical(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return filepath.Clean(p)
}
