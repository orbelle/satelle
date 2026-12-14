package cli

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/remotedef"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/shq"
	"github.com/bobmcallan/satelle/internal/wire/satellepb"
)

const checkReposName = "repos"

func showOrigin(v string) string { return quoteControl(reporeg.DisplayOrigin(v)) }

func show(v string) string { return quoteControl(v) }

const (
	repoOK         = reporeg.CheckoutOK
	repoUnmapped   = reporeg.CheckoutUnmapped
	repoMissing    = reporeg.CheckoutMissing
	repoMismatch   = reporeg.CheckoutMismatch
	repoUnreadable = reporeg.CheckoutUnreadable
	repoInvalid    = reporeg.CheckoutInvalid
	repoUnsafe     = reporeg.CheckoutUnsafe
)

type checkout struct {
	state  string
	path   string
	actual string
	remote bool
}

func checkoutOf(reg reporeg.Registry, name string, env []string) checkout {
	c := reg.CheckoutOf(name, env)
	return checkout{state: c.State, path: c.Path, actual: c.Actual, remote: c.Remote}
}

func checkoutProblem(reg reporeg.Registry, name string, co checkout) string {
	switch co.state {
	case repoUnmapped:
		return "no local checkout mapped in .satelle/" + kernel.ReposLocalFile
	case repoMissing:
		return "local checkout " + show(co.path) + " does not exist"
	case repoUnreadable:
		if co.remote {
			return show(co.path) + " has an origin that is not a plain repository URL"
		}
		return show(co.path) + " has no origin remote"
	case repoMismatch:
		return show(co.path) + " has origin " + showOrigin(co.actual) + " but .satelle/" + kernel.ReposFile + " registers " + showOrigin(reg.Tracked[name].URL)
	case repoUnsafe:
		return "local checkout " + reporeg.PathLiteral(co.path) + " is not a valid mapping: a checkout path may hold only the characters A-Z a-z 0-9 . _ / + @ -"
	case repoInvalid:
		return "its entry in .satelle/" + kernel.ReposFile + " or " + kernel.ReposLocalFile + " is not valid (satelle validate lists the problem)"
	}
	return ""
}

func declaredNames(reg reporeg.Registry) []string { return reg.Targets()[1:] }

func unregisteredTargets(in *doctorInput) ([]doctorIssue, []string) {
	items, err := readItems(in)
	if err != nil {
		return nil, nil
	}
	targets := in.cfg.Repos.Targets()
	registered := reporeg.Literals(targets)
	res := in.cfg.Resolver()
	var out []doctorIssue
	var notes []string
	var judge *unresolvedJudge
	for _, ri := range items {
		if itemTerminal(ri.it, res) {
			continue
		}
		target := ri.it.Target()
		if slices.Contains(targets, target) {
			continue
		}
		_, werr := res.ItemWorkflow(ri.it)
		if werr != nil {
			if judge == nil {
				judge = &unresolvedJudge{tree: in.r.Tree}
			}
			if terminal, judged, _ := judge.judge(ri.it); judged && terminal {
				continue
			}
		}
		id, lit := ri.it.ID, reporeg.Literal(target)
		fix := lit + " is not a name a repository can be registered under, so it cannot be registered here: drive " + id + " from a control repository that registers it, or leave it unseated"
		if reporeg.ValidName(target) && !reporeg.HasUnsafe(target) {
			fix = "register it with satelle repo add " + target + " --origin <url> --path <dir>, or drive " + id + " from a control repository that registers it"
		}
		problem := id + " targets repo " + lit + ", which .satelle/" + kernel.ReposFile + " does not register (registered: " + registered + ")"
		if werr != nil && len(ri.seats) == 0 {
			notes = append(notes, checkReposName+": "+problem+"; its workflow does not resolve and it holds no seat, so it moves only by a person's close to a terminal state of its last committed workflow (satelle "+ri.it.Kind+" set "+id+" --status <state> --reason <text>, outside any agent session); fix: "+fix)
			continue
		}
		out = append(out, doctorIssue{Kind: kindReposItemTargetUnregistered, Check: checkReposName, Problem: problem, Fix: fix})
	}
	return out, notes
}

func partIssues(in *doctorInput) []doctorIssue {
	var out []doctorIssue
	for _, w := range in.cfg.PartWarnings {
		dir := kernel.PartsDir + "/" + reporeg.Literal(w.Dir)
		fix := "remove .satelle/" + dir + "/"
		if reporeg.ValidName(w.Dir) && !reporeg.HasUnsafe(w.Dir) && w.Dir != reporeg.Self {
			fix = "register it with satelle repo add " + w.Dir + " --origin <url> --path <dir>, or " + fix
		}
		repos := []string{reporeg.Literal(w.Dir)}
		switch w.Cause {
		case kernel.PartCauseInvalidName:
			out = append(out, doctorIssue{Kind: kindReposPartInvalidName, Repos: repos, Check: checkReposName, Problem: w.String(), Fix: fix})
		case kernel.PartCauseSelf:
			out = append(out, doctorIssue{Kind: kindReposPartSelf, Repos: repos, Check: checkReposName, Problem: w.String(), Fix: fix})
		default:
			out = append(out, doctorIssue{Kind: kindReposPartUnregistered, Repos: repos, Check: checkReposName, Problem: w.String(), Fix: fix})
		}
	}
	unresolved := in.cfg.Unresolved()
	for _, x := range slices.Sorted(maps.Keys(unresolved)) {
		for _, e := range unresolved[x] {
			out = append(out, doctorIssue{Kind: kindReposPartUnresolved, Repos: []string{reporeg.Literal(x)}, Check: checkReposName,
				Problem: kernel.PartsDir + "/" + reporeg.Literal(x) + ": " + e.Error() + "; its stories are refused until it resolves",
				Fix:     "satelle validate"})
		}
	}
	return out
}

func branchPrefixIssues(in *doctorInput) []doctorIssue {
	var out []doctorIssue
	for _, p := range in.cfg.Settings.Repo.BranchPrefixes {
		if problem := hook.BranchPrefixProblem(p); problem != "" {
			out = append(out, doctorIssue{Kind: kindReposBranchPrefixUnsafe, Check: checkReposName,
				Problem: "[repo] branch_prefixes: " + show(p) + " is not a safe ref fragment: " + problem,
				Fix:     "edit .satelle/satelle.toml [repo] branch_prefixes: each prefix is letters, digits and . _ + @ - in non-empty segments, with no .., no leading - and a trailing /"})
		}
	}
	return out
}

func staleLocalIssues(in *doctorInput) []doctorIssue {
	own := filepath.Join(in.r.DataDir, kernel.ReposLocalFile)
	shared := reporeg.LocalFilePath(in.r.DataDir)
	if canonical(own) == canonical(shared) {
		return nil
	}
	if _, err := os.Lstat(own); err != nil {
		return nil
	}
	return []doctorIssue{{Kind: kindReposLocalStaleCopy, Check: checkReposName,
		Problem: ".satelle/" + kernel.ReposLocalFile + " in this linked worktree is a stale copy satelle never reads: every worktree reads the machine-local repo map " + show(shared),
		Fix:     "rm " + shq.Quote(own)}}
}

func undeclaredRepoNotes(dataDir string, reg reporeg.Registry) []string {
	if len(reg.Undeclared) == 0 {
		return nil
	}
	at := show(reporeg.LocalFilePath(dataDir))
	refs := reg.UndeclaredRefs()
	var out []string
	for i, name := range slices.Sorted(maps.Keys(reg.Undeclared)) {
		fix := "remove the entry from that file in an editor, without a seat"
		switch {
		case name == reporeg.Self || reporeg.HasUnsafe(name):
		case reporeg.ValidName(name):
			fix = "remove the mapping with satelle repo remove " + name + " --session <session>, or declare it with satelle repo add " + name + " --origin <url> --path <dir> --session <session>"
		default:
			fix = "remove the mapping with satelle repo remove " + reporeg.Literal(name) + " --session <session>"
		}
		out = append(out, checkReposName+": "+refs[i]+" in the repo map "+at+" names a repository this checkout's .satelle/"+kernel.ReposFile+" does not declare, so it is not used here; fix: "+fix)
	}
	return out
}

func checkRepos(ctx context.Context, in *doctorInput) ([]doctorIssue, []string) {
	stale := staleLocalIssues(in)
	if in.cfg == nil {
		return stale, nil
	}
	unreg, unregNotes := unregisteredTargets(in)
	out := append(stale, unreg...)
	out = append(out, partIssues(in)...)
	out = append(out, branchPrefixIssues(in)...)
	if !reporeg.Exists(in.r.DataDir) {
		return out, unregNotes
	}
	reg := in.cfg.Repos
	undeclared := undeclaredRepoNotes(in.r.DataDir, reg)
	out = append(out, machineFileIssues(in, checkReposName, kernel.ReposLocalFile, "a machine's checkout paths")...)
	remap := func(name string) string { return "satelle repo add " + name + " --path <dir>" }
	provision := func(name string) string { return "satelle repo provision " + name + " --session <session>" }
	for _, name := range declaredNames(reg) {
		co := checkoutOf(reg, name, in.r.gitEnv)
		tracked := showOrigin(reg.Tracked[name].URL)
		prefix := show(name) + ": "
		repos := []string{reporeg.Literal(name)}
		repointFix := "point the checkout's origin at " + tracked + ", or map the checkout that has it (" + remap(name) + ")"
		switch co.state {
		case repoUnmapped:
			out = append(out, doctorIssue{Kind: kindReposCheckoutUnmapped, Repos: repos, Check: checkReposName,
				Problem: prefix + checkoutProblem(reg, name, co),
				Fix:     "clone " + tracked + " on this machine, then " + remap(name)})
		case repoOK:
			sub := reporeg.OwnSubstrate(co.path, reg.Tracked[name], in.r.gitEnv)
			switch sub.State {
			case reporeg.SubstrateTracked:
				out = append(out, doctorIssue{Kind: kindReposSubstrateTracked, Repos: repos, Check: checkReposName,
					Problem: prefix + "the default branch origin/" + show(sub.Base) + " of checkout " + show(co.path) + ", as this machine last fetched it, tracks " + config.DefaultDataDir + "/: a repository a factory governs carries no " + config.DefaultDataDir + " of its own, and the control repository " + show(in.r.Tree) + " governs this one",
					Fix:     ownSubstrateFix(name)})
			case reporeg.SubstrateLeftover:
				out = append(out, doctorIssue{Kind: kindReposSubstrateLeftover, Repos: repos, Check: checkReposName,
					Problem: prefix + "checkout " + show(co.path) + " holds " + show(sub.Dir) + ", which its default branch origin/" + show(sub.Base) + " does not track: leftover runtime from before its substrate moved to the control repository " + show(in.r.Tree) + "; it can be removed",
					Fix:     "rm -r " + shq.Quote(sub.Dir) + " (doctor removes nothing)"})
			}
			reported := sub.State == reporeg.SubstrateTracked || sub.State == reporeg.SubstrateLeftover
			for _, e := range reporeg.HeldExcluded(co.path, in.cfg.Settings.Repo.ProvisionExclude) {
				if reported && strings.TrimSuffix(e, "/") == config.DefaultDataDir {
					continue
				}
				out = append(out, doctorIssue{Kind: kindReposExcludedPath, Repos: repos, Check: checkReposName,
					Problem: prefix + "checkout " + show(co.path) + " holds " + show(e) + ", which .satelle/" + config.ConfigName + " [repo] provision_exclude leaves out of a target checkout",
					Fix:     provision(name) + " (on an idle checkout it re-applies the sparse pattern that leaves " + show(e) + " out)"})
			}
		case repoMissing:
			fix := provision(name) + " (it clones " + tracked + " to " + show(co.path) + "), or " + remap(name) + " to map another checkout"
			if !reporeg.CloneTarget(reporeg.Checkout{State: reporeg.CheckoutMissing, Path: co.path}) {
				fix = "remove what lies at " + show(co.path) + ", then " + provision(name) + " (it clones " + tracked + " there), or " + remap(name) + " to map another checkout"
			}
			out = append(out, doctorIssue{Kind: kindReposCheckoutMissing, Repos: repos, Check: checkReposName,
				Problem: prefix + checkoutProblem(reg, name, co),
				Fix:     fix})
		case repoUnreadable:
			out = append(out, doctorIssue{Kind: kindReposOriginUnreadable, Repos: repos, Check: checkReposName, Problem: prefix + checkoutProblem(reg, name, co), Fix: repointFix})
		case repoMismatch:
			out = append(out, doctorIssue{Kind: kindReposOriginMismatch, Repos: repos, Check: checkReposName, Problem: prefix + checkoutProblem(reg, name, co), Fix: repointFix})
		case repoUnsafe:
			out = append(out, doctorIssue{Kind: kindReposCheckoutUnsafePath, Repos: repos, Check: checkReposName,
				Problem: prefix + checkoutProblem(reg, name, co),
				Fix:     "move or clone the checkout to a path of those characters, then " + remap(name)})
		}
	}
	unbound, unboundNotes := unboundRepositories(ctx, in, reg)
	out = append(out, unbound...)
	dup, notes := onboardingIssues(in, reg)
	out = append(out, dup...)
	notes = append(append(append(unregNotes, unboundNotes...), notes...), undeclared...)
	if m := in.cfg.Doctor.Repos.MaxCount; m != nil && *m > 0 && reg.Declared() > *m {
		out = append(out, doctorIssue{Kind: kindReposOverMaxCount, Check: checkReposName,
			Problem: fmt.Sprintf("%d repositories registered, over .satelle/%s [repos] max_count = %d", reg.Declared(), kernel.DoctorFile, *m),
			Fix:     "split the control repository, or raise [repos] max_count in .satelle/" + kernel.DoctorFile})
	}
	return out, notes
}

func ownSubstrateFix(name string) string {
	return "remove " + config.DefaultDataDir + "/ from " + show(name) + "'s default branch through a change to that repository"
}

func unboundRepositories(ctx context.Context, in *doctorInput, reg reporeg.Registry) ([]doctorIssue, []string) {
	if reg.Declared() == 0 {
		return nil, nil
	}
	b, bound, err := loadBinding(in.r)
	if err != nil || !bound {
		return nil, nil
	}
	if in.sessionStart {
		return nil, []string{checkReposName + ": satelle.dev bindings not checked (session start)"}
	}
	if in.noProbe {
		return nil, []string{checkReposName + ": satelle.dev bindings not checked (--no-probe)"}
	}
	var github []string
	var notes []string
	for _, name := range declaredNames(reg) {
		if !reg.EntryOK(name) {
			continue
		}
		raw := reg.Tracked[name].URL
		n, err := reporeg.NormaliseOrigin(raw)
		if err != nil {
			continue
		}
		if host, _, _ := strings.Cut(n, "/"); host != remotedef.DefaultGitHubHost {
			notes = append(notes, checkReposName+": "+show(name)+": origin "+showOrigin(raw)+" is not on github.com; satelle.dev binds GitHub repositories only, so its binding is not checked")
			continue
		}
		github = append(github, name)
	}
	if len(github) == 0 {
		return nil, notes
	}
	p, err := boundProject(ctx, b)
	if err != nil {
		return nil, append([]string{checkReposName + ": could not read the repositories project " + show(b.Slug) + " is bound to on " + show(b.Server) + ": " + show(hosted.Describe("doctor", err).Error())}, notes...)
	}
	set := map[string]bool{}
	var shown []string
	skipped := 0
	for _, rb := range p.GetRepositories() {
		r := rb.GetRepository()
		n, nerr := reporeg.NormaliseOrigin("https://" + remotedef.DefaultGitHubHost + "/" + r)
		if reporeg.HasUnsafe(r) || nerr != nil {
			skipped++
			continue
		}
		if !set[n] {
			set[n] = true
			shown = append(shown, show("https://"+n))
		}
	}
	slices.Sort(shown)
	list := strings.Join(shown, ", ")
	if list == "" {
		list = "none"
	}
	if skipped > 0 {
		plural := "ies"
		if skipped == 1 {
			plural = "y"
		}
		list += fmt.Sprintf("; %d bound entr%s skipped as not a plain owner/name", skipped, plural)
	}
	var out []doctorIssue
	for _, name := range github {
		raw := reg.Tracked[name].URL
		if n, _ := reporeg.NormaliseOrigin(raw); set[n] {
			continue
		}
		out = append(out, doctorIssue{Kind: kindReposUnbound, Repos: []string{reporeg.Literal(name)}, Check: checkReposName,
			Problem: show(name) + ": .satelle/" + kernel.ReposFile + " registers " + showOrigin(raw) + ", which satelle.dev project " + show(b.Slug) + " is not bound to (bound: " + list + "), so satelle.dev refuses its reviews and statuses",
			Fix:     "install the satelle GitHub app on " + showOrigin(raw) + " for project " + show(b.Slug) + ", or remove [repos." + show(name) + "] from .satelle/" + kernel.ReposFile + " through this repo's workflow"})
	}
	return out, notes
}

func boundProject(ctx context.Context, b binding) (*satellepb.Project, error) {
	c, err := dial(b.Server)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	pctx, cancel := context.WithTimeout(ctx, doctorProbeTimeout)
	defer cancel()
	return c.Projects.GetProject(pctx, &satellepb.GetProjectRequest{Project: b.Project})
}

func onboardingIssues(in *doctorInput, reg reporeg.Registry) ([]doctorIssue, []string) {
	others := onboardings(in.r.gitEnv)
	if len(others) == 0 {
		return nil, nil
	}
	here := canonical(config.CanonicalRepoRootEnv(filepath.Dir(in.r.DataDir), in.r.gitEnv))
	mine := map[string]string{here: reporeg.Self}
	for _, name := range declaredNames(reg) {
		if p, mapped, ok := reg.LocalPath(name); reg.EntryOK(name) && mapped && ok {
			mine[canonical(p)] = name
		}
	}
	var out []doctorIssue
	var notes []string
	for _, o := range others {
		root := o.root
		if root == here {
			continue
		}
		if !o.ok {
			notes = append(notes, checkReposName+": "+show(root)+": its "+kernel.ReposLocalFile+" could not be read")
			continue
		}
		theirs := map[string]string{root: reporeg.Self}
		for name, path := range o.local {
			theirs[canonical(path)] = name
		}
		for _, co := range slices.Sorted(maps.Keys(mine)) {
			other, claimed := theirs[co]
			if !claimed {
				continue
			}
			out = append(out, doctorIssue{Kind: kindReposOnboardedTwice, Repos: []string{reporeg.Literal(mine[co])}, Check: checkReposName,
				Problem: fmt.Sprintf("%s is onboarded by two control repositories: %s (as %s) and %s (as %s)",
					show(co), show(here), show(mine[co]), show(root), show(other)),
				Fix: "a checkout is onboarded by one control repository: remove its entry from one .satelle/" + kernel.ReposLocalFile})
		}
	}
	return out, notes
}

func machineFileIssues(in *doctorInput, check, file, what string) []doctorIssue {
	rel, err := filepath.Rel(in.r.Tree, filepath.Join(in.r.DataDir, file))
	if err != nil {
		return nil
	}
	rel = filepath.ToSlash(rel)
	g := gitfacts.Repo{Dir: in.r.Tree, Env: in.r.gitEnv}
	var out []doctorIssue
	if ignored, err := g.IgnoredBy(rel); err == nil && ignored[rel] == "" {
		out = append(out, doctorIssue{Kind: kindLocalFileNotIgnored, Check: check,
			Problem: "no ignore rule covers " + rel + ", so " + what + " would show as a change in git",
			Fix:     "add the line " + file + " to .satelle/.gitignore and commit it through this repo's workflow", Resolve: resolveFixItem})
	}
	if tracked, err := g.Tracks(rel); err == nil && tracked {
		out = append(out, doctorIssue{Kind: kindLocalFileTracked, Check: check,
			Problem: rel + " is this machine's file but git tracks it",
			Fix:     "git rm --cached " + rel + " and commit, through this repo's workflow", Resolve: resolveFixItem})
	}
	return out
}
