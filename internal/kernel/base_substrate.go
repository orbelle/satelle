package kernel

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

var proveOriginMain = hook.OriginMainFailure

var claimSnapshot = claimRun

var commitID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

const governedDir = ".satelle"

const worktreeNoGit = "no git repository"

func (k *Kernel) repoPresence() (worktreeWhy string, err error) {
	if _, ok := k.Git.(gitfacts.Repo); ok {
		return "", nil
	}
	top := filepath.Dir(filepath.Clean(k.Root))
	inTop, terr := gitfacts.InWorkTree(top)
	inDir, derr := gitfacts.InWorkTree(k.Dir)
	if k.Git != nil && inTop && terr == nil {
		return "", nil
	}
	if inTop || inDir || terr != nil || derr != nil {
		return "", &GoverningBaseError{Reason: GovernNoGit, Message: fmt.Sprintf("%s is a git checkout but git could not read it (check PATH and GIT_* in satelle's environment); the gates of a move here come from the verified origin/main snapshot, so the move is refused", top)}
	}
	return worktreeNoGit, nil
}

type policySnapshot struct {
	tip, origin, source, worktreeWhy string
	files                            []GovernedFile
}

func (k *Kernel) governingTop() string {
	top := filepath.Dir(filepath.Clean(k.Root))
	if abs, err := filepath.Abs(top); err == nil {
		return abs
	}
	return top
}

func (k *Kernel) governingSnapshot(it item.Item) (policySnapshot, error) {
	top := k.governingTop()
	g := gitfacts.Repo{Dir: top, Env: ruleGitEnv(os.Environ())}
	pin, ok, err := k.originPin(g, top)
	if err != nil {
		return policySnapshot{}, err
	}
	if !ok {
		if k.PinSources.Bound {
			return policySnapshot{}, &GoverningBaseError{Item: it.ID, Reason: GovernUnpinned, Message: k.unboundMessage(g)}
		}
		runs, err := k.Cache.Events("", item.KindGateRun)
		if err != nil {
			return policySnapshot{}, err
		}
		if len(runs) == 0 {
			return policySnapshot{worktreeWhy: "no origin source (factory registry, satelle.dev binding or a person's pin) and no gate run yet on this repository's ledger"}, nil
		}
		return policySnapshot{}, &GoverningBaseError{Item: it.ID, Reason: GovernUnpinned, Message: "no source names this repository's governing origin: register the checkout in a factory's .satelle/repos.toml (mapped in its repos.local.toml), bind it to a satelle.dev project, or a person runs satelle project pin-origin; then present again"}
	}
	tip, fail := proveOriginMain(g, top, pin.URL)
	if fail != "" || !commitID.MatchString(tip) {
		if fail == "" {
			fail = "the pinned origin answered no commit"
		}
		return policySnapshot{}, &GoverningBaseError{Item: it.ID, Ref: DefaultBaseBranch, Reason: GovernUnproved, Message: fmt.Sprintf("the default branch cannot be proved in %s: %s", top, fail)}
	}
	tt, err := OpenCommitTree(top, tip, governedDir)
	if err != nil {
		return policySnapshot{}, &BaseSubstrateError{Commit: tip, Problems: []error{err}}
	}
	_, files, tok, err := tt.Under(governedDir)
	if err != nil {
		return policySnapshot{}, &BaseSubstrateError{Commit: tip, Problems: []error{err}}
	}
	if !tok {
		return policySnapshot{worktreeWhy: "origin/main " + shortOID(tip) + " has no .satelle"}, nil
	}
	return policySnapshot{tip: tip, origin: pin.Origin, source: pin.Source, files: files}, nil
}

func (k *Kernel) unboundMessage(g gitfacts.Repo) string {
	shown := "unset"
	if live, err := g.RemoteURL("origin"); err == nil {
		shown = displayOrigin(live)
	}
	list := strings.Join(k.PinSources.BindingRepos, ", ")
	if list == "" {
		list = "none"
	}
	return fmt.Sprintf("this repository is bound to satelle.dev project %s, which binds no repository matching its origin %s (binds: %s); bind the repository to the project, let satelle refresh the binding (satelle ledger sync), or a person pins the origin with satelle project pin-origin", k.PinSources.BindingSlug, shown, list)
}

type GovernedSubstrate struct {
	From     string
	Worktree bool
	Files    []GovernedFile
}

func (k *Kernel) GoverningSubstrate(id string) (GovernedSubstrate, error) {
	it, _, err := k.load(id)
	if err != nil {
		return GovernedSubstrate{}, err
	}
	if k.NodeRun {
		return GovernedSubstrate{Worktree: true, From: "worktree: node run"}, nil
	}
	why, err := k.repoPresence()
	if err != nil {
		return GovernedSubstrate{}, err
	}
	if why != "" {
		return GovernedSubstrate{Worktree: true, From: "worktree: " + why}, nil
	}
	snap, err := k.governingSnapshot(it)
	if err != nil {
		return GovernedSubstrate{}, err
	}
	if snap.tip == "" {
		return GovernedSubstrate{Worktree: true, From: "worktree: " + snap.worktreeWhy}, nil
	}
	return GovernedSubstrate{From: snap.from(), Files: snap.files}, nil
}

func (snap policySnapshot) from() string {
	return fmt.Sprintf("origin/main %s of %s; pin from %s", snap.tip, snap.origin, snap.source)
}

type policyView struct {
	kv   *Kernel
	from string
}

func noDrop() {}

func (k *Kernel) gateView(it item.Item) (policyView, func(), error) {
	if k.NodeRun {
		return policyView{kv: k}, noDrop, nil
	}
	why, err := k.repoPresence()
	if err != nil {
		return policyView{}, noDrop, err
	}
	if why != "" {
		return policyView{kv: k, from: "worktree: " + why}, noDrop, nil
	}
	snap, err := k.governingSnapshot(it)
	if err != nil {
		return policyView{}, noDrop, err
	}
	if snap.tip == "" {
		return policyView{kv: k, from: "worktree: " + snap.worktreeWhy}, noDrop, nil
	}
	dir, note, drop, err := k.materialiseSnapshot(snap)
	if err != nil {
		return policyView{}, noDrop, err
	}
	cfg, err := LoadConfigAt(dir, k.Root, snap.tip, snap.files)
	var problems []error
	if err != nil {
		problems = append(problems, err)
	} else {
		problems = cfg.Problems()
	}
	if len(problems) > 0 {
		drop()
		return policyView{}, noDrop, &BaseSubstrateError{Commit: snap.tip, Problems: problems}
	}
	kv := *k
	kv.Settings, kv.Workflows, kv.Rules = cfg.Settings, cfg.Workflows, cfg.Settings.Workflows
	kv.Skills, kv.Packs, kv.Agents, kv.PartAgents, kv.Overrides = cfg.Skills, cfg.Packs, cfg.Agents, cfg.PartAgents, cfg.Overrides
	kv.RequestClasses, kv.Harness, kv.Repos = cfg.RequestClasses, cfg.Harness, cfg.Repos
	kv.PartRules, kv.Unresolved, kv.Parts, kv.PartSkills = cfg.PartRules(), cfg.Unresolved(), cfg.Parts, cfg.PartSkills()
	kv.RuleFiles, kv.PartRuleFiles, kv.PartSources, kv.PartInject = cfg.RuleFiles, cfg.PartRuleFiles(), cfg.PartSources(), cfg.PartInject()
	kv.substrate = dir
	return policyView{kv: &kv, from: snap.from() + note}, drop, nil
}

func (k *Kernel) materialiseSnapshot(snap policySnapshot) (dir, note string, drop func(), err error) {
	parent, err := k.recordsParent()
	if err != nil {
		return "", "", noDrop, err
	}
	sweepRuns(parent)
	run, err := claimSnapshot(parent, "snapshot-"+shortOID(snap.tip))
	if err != nil {
		return "", "", noDrop, err
	}
	drop = func() { _ = removeRun(run) }
	root := filepath.Join(run, governedDir)
	fail := func(err error) (string, string, func(), error) {
		drop()
		return "", "", noDrop, &BaseSubstrateError{Commit: snap.tip, Problems: []error{err}}
	}
	dirs := map[string]bool{root: true}
	write := func(rel string, body []byte, mode os.FileMode, overlay bool) error {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if !strings.HasPrefix(p, root+string(filepath.Separator)) {
			return fmt.Errorf("%s: a path outside .satelle", rel)
		}
		for d := filepath.Dir(p); !dirs[d]; d = filepath.Dir(d) {
			dirs[d] = true
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if overlay {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return err
		}
		_, werr := f.Write(body)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr == nil {
			werr = os.Chmod(p, mode)
		}
		return werr
	}
	if err := os.Mkdir(root, 0o755); err != nil {
		return fail(err)
	}
	for _, f := range snap.files {
		mode := os.FileMode(0o444)
		if f.Mode == "100755" {
			mode = 0o555
		}
		if err := write(f.Path, f.Body, mode, false); err != nil {
			return fail(err)
		}
	}
	if b, err := reporeg.ReadRegular(reporeg.LocalFilePath(k.Root)); err == nil {
		if err := write(reporeg.LocalFile, b, 0o444, true); err != nil {
			return fail(err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fail(fmt.Errorf("%s: %w", reporeg.LocalFile, err))
	}
	local := reporeg.LocalDir(k.Root)
	agents := filepath.Join(local, AgentsLocalFile)
	if b, err := reporeg.ReadRegular(agents); err == nil {
		if outsideTree(agents, k.governingTop()) {
			if err := write(AgentsLocalFile, b, 0o444, true); err != nil {
				return fail(err)
			}
		} else {
			note = "; " + AgentsLocalFile + " not applied: it is in the work tree under judgement"
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fail(fmt.Errorf("%s: %w", AgentsLocalFile, err))
	}
	ordered := make([]string, 0, len(dirs))
	for d := range dirs {
		ordered = append(ordered, d)
	}
	sort.Slice(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })
	for _, d := range ordered {
		if err := os.Chmod(d, 0o555); err != nil {
			return fail(err)
		}
	}
	return root, note, drop, nil
}
