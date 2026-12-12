package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	ckout "github.com/bobmcallan/satelle/internal/checkout"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/remote/provider"
	"github.com/bobmcallan/satelle/internal/remotenode"
	"github.com/bobmcallan/satelle/internal/seatlife"
)

type repo struct {
	DataDir   string
	Tree      string
	Runtime   string
	Node      string
	gitEnv    []string
	view      string
	keyRoot   string
	keyCommon string
}

var errNotInitialised = errors.New("no .satelle directory here or above; run `satelle init`")

func findRepo(dir string) (repo, error) { return resolveRepo(dir, os.Environ(), true) }

func findOwnRepo(dir string) (repo, error) { return resolveRepo(dir, os.Environ(), false) }

type nodeRun struct {
	stamp   config.RuntimeStamp
	runtime string
}

func substrateFor(start string, environ []string, nodeAware bool) (string, *nodeRun, error) {
	if hint := envValue(environ, config.NodeRunEnv); nodeAware && hint != "" {
		stamp, runtime, err := config.NodeRuntime(hint)
		if err != nil {
			return "", nil, err
		}
		if under(canonical(startDir(start)), stamp.Tree) {
			if err := checkNodeSubstrate(stamp); err != nil {
				return "", nil, err
			}
			return stamp.Substrate, &nodeRun{stamp: stamp, runtime: runtime}, nil
		}
	}
	if project := checkRunProject(start, environ); project != "" {
		start = project
	}
	dataDir, ok := config.FindDataDir(start)
	if !ok {
		return "", nil, errNotInitialised
	}
	return dataDir, nil, nil
}

func checkRunProject(start string, environ []string) string {
	wt, project := envValue(environ, config.WorktreeEnv), envValue(environ, config.ProjectDirEnv)
	if wt == "" || project == "" || !under(canonical(startDir(start)), canonical(wt)) {
		return ""
	}
	return project
}

func checkNodeSubstrate(stamp config.RuntimeStamp) error {
	if canonical(stamp.Substrate) == filepath.Join(canonical(stamp.Tree), config.DefaultDataDir) {
		return nil
	}
	d, err := kernel.SubstrateDigest(stamp.Substrate)
	if err != nil {
		return fmt.Errorf("%w: the node's substrate %s: %w", config.ErrNodeHint, stamp.Substrate, err)
	}
	if d != stamp.Digest {
		return fmt.Errorf("%w: the node's substrate %s: its substrate digest does not match the one its node run stamped", config.ErrNodeHint, stamp.Substrate)
	}
	return nil
}

func resolveRepo(start string, environ []string, nodeAware bool) (repo, error) {
	gitEnv := config.GitLookupEnv(environ, config.WithheldNames(environ))
	substrate, node, err := substrateFor(start, environ, nodeAware)
	if err != nil {
		return repo{}, err
	}
	if node != nil {
		return governRepo(substrate, node.stamp.Tree, node, gitEnv)
	}
	r, err := governRepo(substrate, ckout.TopLevel(filepath.Dir(substrate), gitEnv), nil, gitEnv)
	if err == nil && checkRunProject(start, environ) != "" {
		r.view = readOnlyAtTarget
	}
	return r, err
}

func governRepo(substrate, tree string, node *nodeRun, gitEnv []string) (repo, error) {
	if node == nil {
		c := ckout.LocateTree(substrate, tree, gitEnv)
		return repo{DataDir: c.DataDir, Tree: c.Tree, Runtime: c.Runtime, gitEnv: c.GitEnv, keyRoot: c.KeyRoot, keyCommon: c.KeyCommon}, nil
	}
	if err := checkNodeSubstrate(node.stamp); err != nil {
		return repo{}, err
	}
	return repo{DataDir: substrate, Tree: canonical(tree), Runtime: node.runtime, Node: node.stamp.Node, gitEnv: gitEnv}, nil
}

func (r repo) runtimeOrigin() string {
	switch {
	case r.Node != "":
		return fmt.Sprintf("runtime %s: stamped by node %s's run (%s); no key was derived", show(r.Runtime), show(r.Node), config.NodeRunEnv)
	case r.keyCommon != "":
		return fmt.Sprintf("runtime %s: key derived from repository root %s by its git common dir %s", show(r.Runtime), show(r.keyRoot), show(r.keyCommon))
	}
	return fmt.Sprintf("runtime %s: key derived from repository root %s by the path fallback (git found no common dir there)", show(r.Runtime), show(r.keyRoot))
}

func startDir(start string) string {
	if strings.TrimSpace(start) != "" {
		return start
	}
	if cwd, err := os.Getwd(); err == nil {
		return cwd
	}
	return "."
}

func under(p, root string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func envValue(environ []string, name string) string {
	v := ""
	for _, kv := range environ {
		if k, val, ok := strings.Cut(kv, "="); ok && k == name {
			v = val
		}
	}
	return strings.TrimSpace(v)
}

func openKernel() (*kernel.Kernel, repo, error) {
	r, err := findRepo("")
	if err != nil {
		return nil, r, refuseAtTarget(err)
	}
	k, err := r.open()
	return k, r, err
}

const dryRunReadOnly = "a dry run (satelle gate run) started this command: it may read the ledger, not write it"

func (r repo) open() (*kernel.Kernel, error) {
	readOnly := ""
	if kernel.UnderDryRun(r.Runtime) {
		readOnly = dryRunReadOnly
	}
	return r.openWith(readOnly)
}

func (r repo) openWith(readOnly string) (*kernel.Kernel, error) {
	if readOnly == "" {
		readOnly = r.view
	}
	home := config.GlobalDir()
	harness, _ := sessionMeta(home, sessionFromEnv())
	k, err := ckout.Open(ckout.Repo{DataDir: r.DataDir, Tree: r.Tree, Runtime: r.Runtime, GitEnv: r.gitEnv},
		ckout.Options{ReadOnly: readOnly, Harness: harness, Node: r.Node != ""})
	if err != nil {
		return nil, err
	}
	sprites := remotenode.ServerSprites{Placer: func(context.Context) (remotenode.NodePlacer, func(), error) {
		p, closeFn, ok, err := hostedPlacer(k, r)
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			return nil, nil, errNotBound
		}
		return p, closeFn, nil
	}}
	if r.Node == "" {
		if b, ok, err := loadBinding(r); err == nil && ok {
			k.WorkspaceKind, k.BindingIdentity = b.WorkspaceKind, b.Identity
		}
		k.PinSources, _ = pinSourcesFor(r)
	}
	k.Sessions = seatlife.Recorder{Home: home}
	k.SessionMeta = func(session string) (string, string) { return sessionMeta(home, session) }
	k.RemoteChecks = remotenode.GateChecker{Tree: r.Tree, DataDir: r.DataDir, Docker: provider.DockerLocal{Egress: firingBinary()}, Sprites: sprites, Out: os.Stderr}
	if r.Node == "" {
		watchWrites(k, r)
		k.Progress = func(id string) { pushItem(r, id) }
	}
	return k, nil
}

func pinSourcesFor(r repo) (kernel.PinSources, error) {
	var ps kernel.PinSources
	if b, ok, err := loadBinding(r); err == nil && ok {
		ps.Bound, ps.BindingSlug, ps.BindingRepos = true, b.Slug, b.Repositories.List()
	}
	gc, err := config.LoadGlobal()
	if err == nil {
		ps.Factories = gc.Projects.Paths
	}
	return ps, err
}

func canonical(p string) string { return ckout.Canonical(p) }

func sessionFromEnv() string { return config.SessionFromEnv() }

func sessionMeta(home, session string) (harness, model string) {
	if rec, ok := seatlife.Load(home, session); ok {
		harness, model = rec.Harness, rec.Model
	}
	if harness == "" {
		harness = hook.Caller()
	}
	return harness, model
}
