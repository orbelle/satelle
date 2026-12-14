package cli

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/shq"
)

func reposCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "repo",
		Short: "Register and un-register onboarded target repositories (.satelle/repos.toml) and map their checkouts on this machine (.satelle/repos.local.toml)",
	}
	cmd.AddCommand(repoAddCmd(), repoRemoveCmd(), repoListCmd(), repoProvisionCmd())
	return cmd
}

var provisionJudgeHook func(path string)

func repoProvisionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "provision <name>",
		Short: "Clone a registered repository to its mapped checkout with the [repo] provision_exclude sparse pattern, or fetch and reset an idle checkout to its base",
		Long: "Provision is satelle's one sanctioned write in a registered target checkout. When nothing exists yet at the checkout path mapped in " +
			".satelle/repos.local.toml, it clones the registered origin there at the " +
			"registry's base (main when none), applying a non-cone sparse pattern that excludes each path listed in " +
			"satelle.toml [repo] provision_exclude (none listed: a full checkout). When the checkout exists and is idle, it " +
			"fetches the base from the registered origin, checks the base out at the fetched head, resets to it and re-applies " +
			"the sparse pattern.\n\n" +
			"A clone needs a seat at this worktree on an item that targets the repository, either in a state whose performer may " +
			"change the tree or at the start state of the item's workflow, while the registered, mapped checkout does not exist yet " +
			"(such an item is seated without --base); the start-state seat opens no path of the checkout to edits. When it clones, " +
			"each such baseless seat on this machine is re-bound with the cloned commit as its base (origin/<base>). A refresh of an " +
			"existing checkout needs a tree-edit seat: a seat in a state whose performer may change the tree. Either is " +
			"refused while any of the session's seats has another registry problem, as every edit is: the edit gate judges the " +
			"checkout path before any clone or fetch runs. The checkout must belong to one registered name, lie outside the " +
			"control repository and every other work tree, and enclose neither the control repository nor another registered " +
			"checkout's mapped path. It honours [gate] locked_paths for every file it would write and every file it would remove, " +
			"before git touches the working tree. It refreshes only an idle checkout whose .git is its own directory: it refuses a " +
			"checkout with uncommitted or unpushed work, a .git that is a file, a symlink or points its common directory elsewhere, " +
			"checkout-local git configuration holding any key outside a fixed inert set, a non-empty .git/info/attributes, and an " +
			"origin remote that is not a plain repository URL. It fetches only the registered origin, never the checkout's stored " +
			"remote. It passes no parent GIT_* variable to git, pins GIT_DIR, GIT_COMMON_DIR and GIT_WORK_TREE to the checkout's " +
			"own .git for every write in an existing checkout, overrides hooks, fsmonitor, askpass, ssh command, credential helper " +
			"and submodule recursion, and authenticates only through the ssh agent. It never runs the registry's fetch command.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return repoProvision(cmd, args[0])
		},
	}
}

func repoProvision(cmd *cobra.Command, name string) error {
	if name == reporeg.Self {
		return errors.New("repo provision: self is the control repository; it is never provisioned")
	}
	r, k, g, session, closeFn, err := editGate(false)
	if err != nil {
		return err
	}
	defer closeFn()
	if !k.Repos.EntryOK(name) {
		return errors.New("repo provision: " + reporeg.Literal(name) + " is not a valid entry of .satelle/" + kernel.ReposFile + "; satelle validate lists its problems")
	}
	p, err := provisionPlacement(r, k, name)
	if err != nil {
		return err
	}
	co := k.Repos.CheckoutOf(name, config.TargetGitEnv(os.Environ()))
	judge, err := targetEditCheck(r, k, g, session, name, p, co)
	if err != nil {
		return err
	}
	res, err := reporeg.Provision(k.Repos, reporeg.ProvisionRequest{
		Name: name, Path: p, Remote: "origin", Checkout: co, Exclude: k.Settings.Repo.ProvisionExclude,
		Env:   config.ProvisionGitEnv(os.Environ()),
		Open:  func() (gitfacts.Repo, error) { return k.TargetRepo(name) },
		Judge: judge,
	})
	if err != nil {
		return err
	}
	head := res.Head
	if len(head) > 12 {
		head = head[:12]
	}
	out := cmd.OutOrStdout()
	if res.Action == reporeg.ActionCloned {
		fmt.Fprintf(out, "cloned %s to %s at %s (%s)\n", name, show(res.Path), res.Base, head)
		ref := "origin/" + res.Base
		seats, refused, err := k.RecordProvisionedBase(name, ref, actor())
		for _, s := range seats {
			base := s.Base
			if len(base) > 12 {
				base = base[:12]
			}
			fmt.Fprintf(out, "seat of session %s on %s based at %s (%s)\n", s.Session, s.Item, ref, base)
		}
		for _, r := range refused {
			fmt.Fprintf(out, "seat of session %s on %s keeps no base: %v; its owner re-seats it, or release it with satelle story release %s --session %s\n",
				r.Session, r.Item, r, r.Item, r.Session)
		}
		if err != nil {
			return fmt.Errorf("repo provision: cloned %s to %s, but the base of its seats was not recorded: %w; re-seat each item with satelle <kind> seat <id> --base %s",
				name, show(res.Path), err, ref)
		}
	} else {
		fmt.Fprintf(out, "refreshed %s at %s to %s (%s)\n", name, show(res.Path), res.Base, head)
	}
	fmt.Fprintf(out, "sparse pattern: %s\n", strings.Join(res.Patterns, " "))
	return nil
}

func provisionCanonical(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return hook.CanonicalPath(p)
}

func provisionPlacement(r repo, k *kernel.Kernel, name string) (string, error) {
	raw, mapped, ok := k.Repos.LocalPath(name)
	switch {
	case !mapped:
		return "", fmt.Errorf("repo provision: %s has no checkout mapped in .satelle/%s; satelle repo add %s --path <dir>", name, kernel.ReposLocalFile, name)
	case !ok:
		return "", fmt.Errorf("repo provision: fix .satelle/%s first; satelle validate lists its problems", kernel.ReposLocalFile)
	}
	mappedAt := k.Repos.MappedPaths(provisionCanonical)
	p := mappedAt[name]
	if p == "" {
		p = provisionCanonical(raw)
	}
	if !reporeg.ShellSafePath(p) {
		return "", fmt.Errorf("repo provision: %s is mapped to %s, which is not a valid checkout path: it may hold only the characters A-Z a-z 0-9 . _ / + @ -", name, reporeg.PathLiteral(p))
	}
	if names := k.Repos.NamesAt(p, provisionCanonical); len(names) != 1 || names[0] != name {
		var others []string
		for _, n := range names {
			if n != name {
				others = append(others, n)
			}
		}
		return "", fmt.Errorf("repo provision: %s and %s are both mapped to %s in .satelle/%s; one checkout belongs to one registered repository, so fix the mapping (satelle repo add %s --path <dir>) and re-run",
			name, strings.Join(others, ", "), p, kernel.ReposLocalFile, name)
	}
	c := hook.CanonicalPath(r.Tree)
	if hook.Within(c, p) {
		return "", fmt.Errorf("repo provision: %s is mapped to %s, inside the control repository %s; map it outside every repository", name, p, c)
	}
	if hook.Within(p, c) {
		return "", fmt.Errorf("repo provision: %s is mapped to %s, which encloses the control repository %s; map it to a path outside it and re-run", name, p, c)
	}
	for _, o := range slices.Sorted(maps.Keys(mappedAt)) {
		if o != name && hook.Within(p, mappedAt[o]) {
			return "", fmt.Errorf("repo provision: %s is mapped to %s, which encloses the checkout of %s at %s; map it to a path outside it and re-run", name, p, o, mappedAt[o])
		}
	}
	inside := func(tree string) error {
		return fmt.Errorf("repo provision: %s is mapped to %s, inside the work tree %s; map it outside every repository", name, p, tree)
	}
	if _, err := os.Lstat(p); err != nil {
		if tree := hook.TreeOf(p); tree != "" {
			return "", inside(tree)
		}
		return p, nil
	}
	if tree := hook.TreeOf(filepath.Dir(p)); tree != "" {
		return "", inside(tree)
	}
	if _, err := os.Lstat(filepath.Join(p, ".git")); err != nil {
		return p, nil
	}
	top, err := provisionReader(p).TopLevel()
	if err != nil || top == "" {
		return "", fmt.Errorf("repo provision: %s is mapped to %s, whose git work tree satelle cannot read", name, p)
	}
	if t := hook.CanonicalPath(top); t != p {
		return "", inside(t)
	}
	same, err := provisionSameRepo(c, p)
	if err != nil {
		return "", fmt.Errorf("repo provision: %s is mapped to %s, whose git directory satelle cannot read: %w", name, p, err)
	}
	if same {
		return "", fmt.Errorf("repo provision: %s is mapped to %s, a worktree of the control repository %s; map it outside every repository", name, p, c)
	}
	return p, nil
}

func provisionReader(dir string) gitfacts.Repo {
	return gitfacts.Repo{Dir: dir, Env: config.TargetGitEnv(os.Environ()), Untrusted: true}
}

func provisionSameRepo(a, b string) (bool, error) {
	ca, err := provisionReader(a).CommonDir()
	if err != nil {
		return false, err
	}
	cb, err := provisionReader(b).CommonDir()
	if err != nil {
		return false, err
	}
	if ca == "" || cb == "" {
		return false, errors.New("git rev-parse --git-common-dir: empty output")
	}
	return filepath.Clean(ca) == filepath.Clean(cb), nil
}

const ignoreFile = ".gitignore"

func repoAddCmd() *cobra.Command {
	var e reporeg.Entry
	var path string
	cmd := &cobra.Command{
		Use:   "add <name> --origin <url> --path <dir> [--base <branch>] [--fetch <cmd>] [--tier standard|protected]",
		Short: "Register a target repository in .satelle/repos.toml and map its checkout here in .satelle/repos.local.toml",
		Long: "Add records the repository's name, canonical origin and optional base, fetch command and tier in the tracked " +
			".satelle/repos.toml, and its local checkout path in this machine's git-ignored repo map (.satelle/repos.local.toml), adding " +
			"repos.local.toml to .satelle/.gitignore when that file lacks it. A name repos.toml already declares maps only this " +
			"machine's checkout: --origin, when given, must name the same repository, and no other flag may differ from the tracked " +
			"value. self is the control repository itself and is never declared. A tier is standard or protected; none is standard.\n\n" +
			"It needs a seat at this worktree on a state whose performer may change the tree, honours [gate] locked_paths for each " +
			"file it writes, refuses a file that is a symlink or resolves outside the worktree, and writes nothing when a check fails. " +
			"An operator without a seat edits .satelle/repos.local.toml in an editor.\n\n" +
			"In a linked worktree of a repository with a main working tree, the map is the main working tree's " +
			".satelle/repos.local.toml, shared by every worktree. add writes it there, needs a seat at this worktree whose performer " +
			"may change the tree, honours [gate] locked_paths for this worktree's .satelle/repos.local.toml, and refuses when either " +
			"file is a symlink or not a regular file. In every checkout, add keeps the map's entries for names this checkout's " +
			"repos.toml does not declare.\n\n" +
			"An origin is one of http(s)://HOST[:PORT]/OWNER/REPO with no user, ssh://[USER@]HOST[:PORT]/OWNER/REPO or " +
			"[USER@]HOST:OWNER/REPO, built from ASCII letters, digits and . _ ~ -; anything else, a credential, query, fragment or " +
			"percent-encoding included, is refused: register the plain repository URL. IPv6 literals, upper-case schemes, git://, " +
			"file://, local paths and single-segment repository paths are refused too; register such a repository through a plain " +
			"alias (an ssh config Host or a DNS name). An existing checkout whose origin names another repository, or is not a plain " +
			"repository URL, is refused. Add runs no git write and never runs the fetch command; its only git reads are the existing " +
			"checkout's origin URL and one read-only git ls-tree of its origin/<base> for .satelle, and when that branch tracks .satelle/ " +
			"it says so: a repository a factory governs carries no .satelle of its own. Commit repos.toml and .gitignore through this repo's workflow.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return repoAdd(cmd, args[0], e, path)
		},
	}
	cmd.Flags().StringVar(&e.URL, "origin", "", "the repository's canonical origin URL (ssh, scp-style or http(s), no credentials)")
	cmd.Flags().StringVar(&path, "path", "", "this machine's checkout of the repository")
	cmd.Flags().StringVar(&e.Base, "base", "", "default base branch (default "+defaultRepoBase()+")")
	cmd.Flags().StringVar(&e.Fetch, "fetch", "", "the repository's own fetch command, stored and shown, never run by satelle")
	cmd.Flags().StringVar(&e.Tier, "tier", "", "standard or protected (default standard)")
	return cmd
}

func defaultRepoBase() string { return strings.TrimPrefix(kernel.DefaultBaseBranch, "origin/") }

func refuseIrregular(verb, tree, p string) error {
	info, err := os.Lstat(p)
	if err != nil || info.Mode().IsRegular() {
		return nil
	}
	rel, _ := filepath.Rel(tree, p)
	return fmt.Errorf("%s: %s is not a regular file", verb, filepath.ToSlash(rel))
}

func refuseSharedWrite(verb string, r repo, g hook.Gate, own, shared string) error {
	judged, err := resolveInTree(verb, r.Tree, own)
	if err != nil {
		return err
	}
	if judged != filepath.Join(r.Tree, config.DefaultDataDir, kernel.ReposLocalFile) {
		return errors.New(verb + ": the shared repo map is judged at .satelle/" + kernel.ReposLocalFile + " in this worktree, and that path does not resolve to itself")
	}
	if g.Grant == nil {
		return fmt.Errorf("%s: writing the shared repo map %s needs a seat at local:%s on an item whose current state's performer may change the tree", verb, show(shared), show(r.Tree))
	}
	if gr := g.Grant(r.Tree); !gr.Tree || gr.AttachOnly {
		return fmt.Errorf("%s: writing the shared repo map %s needs a seat at local:%s on an item whose current state's performer may change the tree", verb, show(shared), show(r.Tree))
	}
	if info, err := os.Lstat(shared); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("%s: %s is not a regular file", verb, show(shared))
	}
	return nil
}

func ignoresLocal(p string) bool {
	b, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(line) == kernel.ReposLocalFile {
			return true
		}
	}
	return false
}

func repoAdd(cmd *cobra.Command, name string, e reporeg.Entry, path string) error {
	r, check, g, closeFn, err := treeEditGate("repo add", true)
	if err != nil {
		return err
	}
	defer closeFn()
	data, err := resolveInTree("repo add", r.Tree, r.DataDir)
	if err != nil {
		return err
	}
	trackedPath := filepath.Join(data, kernel.ReposFile)
	own := filepath.Join(data, kernel.ReposLocalFile)
	shared := reporeg.LocalFilePath(data)
	sharedOK := canonical(shared) == canonical(own)
	ignorePath := filepath.Join(data, ignoreFile)
	needIgnore := !ignoresLocal(ignorePath)
	writes := []string{trackedPath, own}
	if needIgnore {
		writes = append(writes, ignorePath)
	}
	for _, p := range writes {
		if _, err := resolveInTree("repo add", r.Tree, p); err != nil {
			return err
		}
		if err := refuseIrregular("repo add", r.Tree, p); err != nil {
			if p == own && !sharedOK {
				return fmt.Errorf("%w; it is a stale copy satelle never reads: rm %s", err, shq.Quote(own))
			}
			return err
		}
		if err := check(p); err != nil {
			return err
		}
	}
	if !sharedOK {
		if err := refuseSharedWrite("repo add", r, g, own, shared); err != nil {
			return err
		}
	}
	if err := reporeg.CheckName(name); err != nil {
		return err
	}
	if strings.TrimSpace(path) == "" {
		return errors.New("repo add: --path is required: this machine's checkout of the repository")
	}
	reg, err := reporeg.Load(data)
	if err != nil {
		return err
	}
	tracked, declared := reg.Tracked[name]
	given := cmd.Flags().Changed
	if declared {
		if !reg.EntryOK(name) {
			return errors.New("repo add: fix .satelle/" + kernel.ReposFile + " first; satelle validate lists its problems")
		}
		if given("origin") {
			if err := reporeg.CheckOrigin(name, e.URL); err != nil {
				return err
			}
			a, _ := reporeg.NormaliseOrigin(e.URL)
			b, _ := reporeg.NormaliseOrigin(tracked.URL)
			if a != b {
				return fmt.Errorf("repo add: %s is registered with origin %s, not %s; change .satelle/%s through this repo's workflow",
					name, showOrigin(tracked.URL), showOrigin(e.URL), kernel.ReposFile)
			}
		}
		if err := reporeg.CheckTier(name, e.Tier); err != nil {
			return err
		}
		for _, f := range []struct {
			flag      string
			got, want string
		}{{"base", e.Base, tracked.Base}, {"fetch", e.Fetch, tracked.Fetch}, {"tier", e.EffectiveTier(), tracked.EffectiveTier()}} {
			if given(f.flag) && f.got != f.want {
				return fmt.Errorf("repo add: %s is registered with another %s; change .satelle/%s through this repo's workflow", name, f.flag, kernel.ReposFile)
			}
		}
	} else {
		if !given("origin") {
			return errors.New("repo add: --origin is required to register a new repository")
		}
		if errs := reporeg.CheckEntry(name, e); len(errs) > 0 {
			return errors.Join(errs...)
		}
		tracked = e
	}
	dir, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	if reporeg.HasUnsafe(dir) {
		return errors.New("repo add: --path holds a control or format character")
	}
	_, statErr := os.Stat(dir)
	originMatched := false
	if statErr == nil {
		if actual, err := (gitfacts.Repo{Dir: dir, Env: r.gitEnv}).RemoteURL("origin"); err == nil {
			a, aerr := reporeg.NormaliseOrigin(actual)
			b, _ := reporeg.NormaliseOrigin(tracked.URL)
			if aerr != nil {
				return fmt.Errorf("repo add: %s has an origin that is not a plain repository URL; set it to %s or map another checkout", show(dir), showOrigin(tracked.URL))
			}
			if a != b {
				return fmt.Errorf("repo add: %s has origin %s but the registration is %s", show(dir), showOrigin(actual), showOrigin(tracked.URL))
			}
			originMatched = true
		}
	}
	out := cmd.OutOrStdout()
	if !declared {
		reg.Tracked[name] = tracked
		body, err := reporeg.RenderTracked(reg.Tracked)
		if err != nil {
			return err
		}
		if err := reporeg.Write(trackedPath, body); err != nil {
			return err
		}
		fmt.Fprintf(out, "registered %s (%s, tier %s) in .satelle/%s\n", name, showOrigin(tracked.URL), tracked.EffectiveTier(), kernel.ReposFile)
	}
	merged := maps.Clone(reg.Undeclared)
	if merged == nil {
		merged = map[string]reporeg.Local{}
	}
	maps.Copy(merged, reg.Local)
	merged[name] = reporeg.Local{Path: dir}
	body, err := reporeg.RenderLocal(merged)
	if err != nil {
		return err
	}
	if err := reporeg.Write(shared, body); err != nil {
		return err
	}
	if sharedOK {
		fmt.Fprintf(out, "mapped %s to %s in .satelle/%s (this machine's file)\n", name, show(dir), kernel.ReposLocalFile)
	} else {
		fmt.Fprintf(out, "mapped %s to %s in %s (this machine's file, shared by every worktree of this repository)\n", name, show(dir), show(shared))
		if _, err := os.Lstat(own); err == nil {
			fmt.Fprintf(out, "note: %s is a stale copy satelle never reads; rm %s\n", show(own), shq.Quote(own))
		}
	}
	if needIgnore {
		if err := appendIgnore(ignorePath); err != nil {
			return err
		}
		fmt.Fprintf(out, "added %s to .satelle/%s\n", kernel.ReposLocalFile, ignoreFile)
	}
	if originMatched {
		if sub := reporeg.OwnSubstrate(dir, tracked, r.gitEnv); sub.State == reporeg.SubstrateTracked {
			fmt.Fprintf(out, "note: %s's default branch origin/%s, as this machine last fetched it, tracks %s/; a repository a factory governs carries no %s of its own: %s\n",
				show(name), show(sub.Base), config.DefaultDataDir, config.DefaultDataDir, ownSubstrateFix(name))
		}
	}
	if statErr != nil {
		fmt.Fprintf(out, "note: %s does not exist yet; satelle doctor reports it missing until the repository is cloned there\n", show(dir))
	}
	if !declared || needIgnore {
		fmt.Fprintf(out, "commit .satelle/%s and .satelle/%s through this repo's workflow\n", kernel.ReposFile, ignoreFile)
	}
	return nil
}

func repoRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Un-register a target repository: remove it from .satelle/repos.toml and its checkout mapping from this machine's repo map",
		Long: "Remove is the inverse of repo add. It removes the [repos.<name>] entry from the tracked .satelle/repos.toml and the " +
			"name's mapping from this machine's git-ignored repo map, .satelle/repos.local.toml (in a linked worktree, the main " +
			"working tree's map, shared by every worktree). A name only in the map, which this checkout's repos.toml does not " +
			"declare, has just that mapping removed. It refuses self, a name in neither file, and a name any open item (one not " +
			"in a terminal state) targets, naming those items. An item whose workflow does not resolve in the working tree (its part " +
			"directory removed, or present but refused as unresolved) is judged, in order, by the terminal mark its last move " +
			"(item.transitioned) recorded; else by its workflow at the seat's base commit; else by the last committed version of " +
			"that workflow in this repository's history from HEAD, found with a read-only history query (git rev-list HEAD over " +
			"the workflow directory's path); each committed workflow is read with read-only object reads (git ls-tree and git " +
			"cat-file), and the terminal states come from that workflow's states. An item none of those sources can judge is " +
			"refused by name, naming each source it tried, never called open, and a configuration that fails to load is refused " +
			"with its load error.\n\n" +
			"It needs the same seat as add: a seat at this worktree on a state whose performer may change the tree. It honours " +
			"[gate] locked_paths for each file it writes, refuses a file that is a symlink, not a regular file or resolves outside " +
			"the worktree, and writes nothing when a check fails.\n\n" +
			"It never deletes the checkout on disk. It leaves the part directory .satelle/repos/<name>/, which is tracked " +
			"substrate the story removes itself; satelle doctor reports it until then. Beyond that history query and those object " +
			"reads remove runs no git command and writes only .satelle/repos.toml and the repo map; commit .satelle/repos.toml through this repo's workflow.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return repoRemove(cmd, args[0])
		},
	}
}

func repoRemove(cmd *cobra.Command, name string) error {
	const verb = "repo remove"
	if name == reporeg.Self {
		return errors.New(verb + ": self is the control repository itself; it is never registered, so there is nothing to remove")
	}
	r, check, g, closeFn, err := treeEditGate(verb, true)
	if err != nil {
		return err
	}
	defer closeFn()
	data, err := resolveInTree(verb, r.Tree, r.DataDir)
	if err != nil {
		return err
	}
	reg, err := reporeg.Load(data)
	if err != nil {
		return fmt.Errorf("%s: fix .satelle/%s or the repo map first; satelle validate lists its problems: %w", verb, kernel.ReposFile, err)
	}
	trackedPath := filepath.Join(data, kernel.ReposFile)
	own := filepath.Join(data, kernel.ReposLocalFile)
	shared := reporeg.LocalFilePath(data)
	sharedOK := canonical(shared) == canonical(own)
	_, declared := reg.Tracked[name]
	local, mapped := reg.Local[name]
	if !mapped {
		local, mapped = reg.Undeclared[name]
	}
	if !declared && !mapped {
		return fmt.Errorf("%s: %s is neither registered in .satelle/%s nor mapped in %s; satelle repo list lists the registered repositories",
			verb, reporeg.Literal(name), kernel.ReposFile, show(shared))
	}
	items, err := readItemsAt(r.Runtime, kernel.Resolver{Repos: reg})
	if err != nil {
		return fmt.Errorf("%s: cannot read the items that might target %s: %w", verb, reporeg.Literal(name), err)
	}
	if err := judgeTargeting(verb, r, name, items); err != nil {
		return err
	}
	var writes []string
	if declared {
		writes = append(writes, trackedPath)
	}
	if mapped {
		writes = append(writes, own)
	}
	for _, p := range writes {
		if _, err := resolveInTree(verb, r.Tree, p); err != nil {
			return err
		}
		if err := refuseIrregular(verb, r.Tree, p); err != nil {
			if p == own && !sharedOK {
				return fmt.Errorf("%w; it is a stale copy satelle never reads: rm %s", err, shq.Quote(own))
			}
			return err
		}
		if err := check(p); err != nil {
			return err
		}
	}
	if mapped && !sharedOK {
		if err := refuseSharedWrite(verb, r, g, own, shared); err != nil {
			return err
		}
	}
	out := cmd.OutOrStdout()
	if declared {
		delete(reg.Tracked, name)
		body, err := reporeg.RenderTracked(reg.Tracked)
		if err != nil {
			return err
		}
		if err := reporeg.Write(trackedPath, body); err != nil {
			return err
		}
		fmt.Fprintf(out, "removed %s from .satelle/%s\n", reporeg.Literal(name), kernel.ReposFile)
	}
	if mapped {
		merged := maps.Clone(reg.Undeclared)
		if merged == nil {
			merged = map[string]reporeg.Local{}
		}
		maps.Copy(merged, reg.Local)
		delete(merged, name)
		body, err := reporeg.RenderLocal(merged)
		if err != nil {
			return err
		}
		if err := reporeg.Write(shared, body); err != nil {
			return err
		}
		if sharedOK {
			fmt.Fprintf(out, "removed the mapping of %s (%s) from .satelle/%s (this machine's file)\n", reporeg.Literal(name), show(local.Path), kernel.ReposLocalFile)
		} else {
			fmt.Fprintf(out, "removed the mapping of %s (%s) from %s (this machine's file, shared by every worktree of this repository)\n", reporeg.Literal(name), show(local.Path), show(shared))
			if _, err := os.Lstat(own); err == nil {
				fmt.Fprintf(out, "note: %s is a stale copy satelle never reads; rm %s\n", show(own), shq.Quote(own))
			}
		}
		fmt.Fprintf(out, "left the checkout %s on disk; satelle never deletes it\n", show(local.Path))
	}
	if declared {
		if _, err := os.Lstat(filepath.Join(data, kernel.PartsDir, name)); err == nil {
			fmt.Fprintf(out, "note: the part directory .satelle/%s/%s/ is left; remove it in this story (satelle doctor reports it until then)\n", kernel.PartsDir, reporeg.Literal(name))
		}
		fmt.Fprintf(out, "commit .satelle/%s through this repo's workflow\n", kernel.ReposFile)
	}
	return nil
}

func judgeTargeting(verb string, r repo, name string, items []readItem) error {
	var targeting []item.Item
	for _, ri := range items {
		if ri.it.Target() == name {
			targeting = append(targeting, ri.it)
		}
	}
	if len(targeting) == 0 {
		return nil
	}
	c, err := kernel.LoadConfig(r.DataDir)
	if err != nil {
		return fmt.Errorf("%s: cannot judge the items that target %s: the satelle configuration does not load; fix it first (satelle validate lists its problems): %w", verb, reporeg.Literal(name), err)
	}
	res := c.Resolver()
	base, baseWhy := seatBase(items, sessionFromEnv(), r.Tree)
	j := &unresolvedJudge{tree: r.Tree, useBase: true, base: base, baseWhy: baseWhy}
	var open, unjudged []string
	why := map[string]string{}
	for _, it := range targeting {
		w, err := res.ItemWorkflow(it)
		if err == nil {
			if !w.IsTerminal(it.Status) {
				open = append(open, it.ID)
			}
			continue
		}
		terminal, judged, tried := j.judge(it)
		if !judged {
			why[it.ID] = fmt.Sprintf("its workflow %s does not resolve in the working tree (%v); %s", reporeg.Literal(it.Workflow), err, tried)
			unjudged = append(unjudged, it.ID)
			continue
		}
		if !terminal {
			open = append(open, it.ID)
		}
	}
	var errs []error
	if len(open) > 0 {
		slices.Sort(open)
		errs = append(errs, fmt.Errorf("%s: %s is the target of open items %s; close them (move each to a terminal state) and re-run",
			verb, reporeg.Literal(name), strings.Join(open, ", ")))
	}
	slices.Sort(unjudged)
	for _, id := range unjudged {
		errs = append(errs, fmt.Errorf("%s: cannot judge %s, which targets %s: %s; satelle repo remove refuses an item it cannot judge rather than call it open",
			verb, id, reporeg.Literal(name), why[id]))
	}
	return errors.Join(errs...)
}

func seatBase(items []readItem, session, tree string) (string, string) {
	if session == "" {
		return "", "no session names a seat whose base commit could be read"
	}
	here := kernel.LocalLocation(tree)
	bases := map[string]bool{}
	for _, ri := range items {
		for _, s := range ri.seats {
			if s.Session == session && s.Location == here && s.Base != "" {
				bases[s.Base] = true
			}
		}
	}
	switch len(bases) {
	case 0:
		return "", "this session's seat at this worktree records no base commit"
	case 1:
		for b := range bases {
			return b, ""
		}
	}
	return "", "this session's seats at this worktree record different base commits (" + strings.Join(slices.Sorted(maps.Keys(bases)), ", ") + ")"
}

func appendIgnore(p string) error {
	b, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(b) > 0 && !strings.HasSuffix(string(b), "\n") {
		b = append(b, '\n')
	}
	return reporeg.Write(p, append(b, kernel.ReposLocalFile+"\n"...))
}

type repoTracked struct {
	URL   string   `json:"origin"`
	Base  string   `json:"base"`
	Tier  string   `json:"tier"`
	Fetch string   `json:"fetch"`
	Tags  []string `json:"tags"`
}

type repoLocal struct {
	Path string `json:"path"`
	URL  string `json:"origin,omitempty"`
}

type repoRow struct {
	Name    string      `json:"name"`
	Tracked repoTracked `json:"tracked"`
	Local   repoLocal   `json:"local"`
	State   string      `json:"state"`
}

func repoRows(r repo, reg reporeg.Registry) []repoRow {
	selfOrigin := "-"
	if o, err := (gitfacts.Repo{Dir: r.Tree, Env: r.gitEnv}).RemoteURL("origin"); err == nil {
		selfOrigin = showOrigin(o)
	}
	rows := []repoRow{{Name: reporeg.Self, Tracked: repoTracked{URL: selfOrigin, Base: "-", Tier: reporeg.TierStandard, Fetch: "-", Tags: []string{}},
		Local: repoLocal{Path: show(r.Tree)}, State: repoOK}}
	for _, name := range declaredNames(reg) {
		co := checkoutOf(reg, name, r.gitEnv)
		if co.state == repoInvalid {
			rows = append(rows, repoRow{Name: show(name), Tracked: repoTracked{URL: "-", Base: "-", Tier: "-", Fetch: "-", Tags: []string{}}, Local: repoLocal{Path: "-"}, State: repoInvalid})
			continue
		}
		e := reg.Tracked[name]
		row := repoRow{Name: show(name), State: co.state,
			Tracked: repoTracked{URL: showOrigin(e.URL), Base: show(e.Base), Tier: e.EffectiveTier(), Fetch: show(e.Fetch), Tags: []string{}},
			Local:   repoLocal{Path: "-"}}
		if row.Tracked.Base == "" {
			row.Tracked.Base = defaultRepoBase()
		}
		if row.Tracked.Fetch == "" {
			row.Tracked.Fetch = "-"
		}
		if tags := reg.TagsOf(name); len(tags) > 0 {
			row.Tracked.Tags = tags
		}
		if co.path != "" {
			row.Local.Path = show(co.path)
		}
		if co.state == repoMismatch {
			row.Local.URL = showOrigin(co.actual)
		}
		rows = append(rows, row)
	}
	return rows
}

func repoListCmd() *cobra.Command {
	var asJSON *bool
	cmd := &cobra.Command{
		Use:   "list [--json]",
		Short: "List self and each registered repository with its tracked definition, this machine's checkout and its state",
		Long: "List prints self (the control repository) first, then each repository .satelle/repos.toml declares: its origin, base, " +
			"tier, fetch command and tags, this machine's checkout from .satelle/repos.local.toml, and its state: ok, unmapped, missing, " +
			"mismatch (the checkout's origin names another repository), unreadable (no origin remote) or invalid (satelle validate " +
			"lists the problems). An absent tier is standard. Every origin is shown without credentials, query or fragment. It needs " +
			"no seat, writes nothing, and its only git command is a read of each checkout's origin URL.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := findRepo("")
			if err != nil {
				return err
			}
			reg, err := reporeg.Load(r.DataDir)
			if err != nil {
				return err
			}
			rows := repoRows(r, reg)
			if *asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"repos": rows})
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tORIGIN\tBASE\tTIER\tTAGS\tFETCH\tPATH\tSTATE")
			invalid := false
			for _, row := range rows {
				state := row.State
				if row.Local.URL != "" {
					state += " (checkout origin " + row.Local.URL + ")"
				}
				invalid = invalid || row.State == repoInvalid
				tags := "-"
				if len(row.Tracked.Tags) > 0 {
					tags = strings.Join(row.Tracked.Tags, ",")
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", row.Name, row.Tracked.URL, row.Tracked.Base, row.Tracked.Tier, tags, row.Tracked.Fetch, row.Local.Path, state)
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			if invalid {
				fmt.Fprintln(cmd.OutOrStdout(), "satelle validate lists the problems")
			}
			return nil
		},
	}
	asJSON = jsonFlag(cmd)
	return cmd
}
