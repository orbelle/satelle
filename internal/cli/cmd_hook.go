package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/cache"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/hostapp/herdr"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/procgroup"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/seatlife"
	"github.com/bobmcallan/satelle/internal/syncstate"
	"github.com/bobmcallan/satelle/internal/workflow"
)

func hookCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hook",
		Short: "Harness hook handlers (called by the hook files `satelle agents install` writes)",
		Long: `Each handler reads the harness's hook payload on stdin and answers in the
harness's own envelope. gate is the edit gate (PreToolUse); context prints the
session's context at session start; prompt reminds the session of its seats on
each prompt; stopcheck answers the Stop event, blocking a turn's end once
when a seated item owes the session's own next move. The context, the
prompt and a blocked stop's reason carry the repo's .satelle/session.md,
the session guidance satelle init writes and the repo edits. The session-start
context opens with the description of each [hook] inject principle whose
frontmatter has framing: true. When printing the
[hook] inject files in full would take the session-start context over the
calling harness's limit in .satelle/harness.toml, context lists each file by
description and path instead (see satelle help configuration). Grok reads the session
context as its SessionStart systemMessage and discards a prompt hook's output,
so the prompt hook prints nothing for grok. agy reads the session context and
the prompt reminder as injectSteps; its prompt hook (PreInvocation) reminds
once per user turn and answers {} on the invocations within a turn, and its
stop answers decision "continue" to block. Under cursor, a call Cursor
sends to another harness's entries stays silent once .cursor/hooks.json holds
satelle's own (see satelle help edit-gate).`,
		Hidden:      false,
		Annotations: map[string]string{ownSubstrateAnnotation: "true"},
	}
	var harness string
	cmd.PersistentFlags().StringVar(&harness, "harness", hook.Claude, "the calling harness ("+strings.Join(hook.Harnesses, ", ")+")")
	for _, h := range []struct {
		verb, short string
		run         func(cmd *cobra.Command, harness string, in hook.Input) error
	}{
		{hook.VerbGate, "Judge an edit or shell command (PreToolUse)", runHookGate},
		{hook.VerbContext, "Print the session's context (SessionStart)", runHookContext},
		{hook.VerbPrompt, "Remind the session of its seats (UserPromptSubmit)", runHookPrompt},
		{hook.VerbStopcheck, "Answer the Stop event", runHookStopcheck},
	} {
		cmd.AddCommand(&cobra.Command{
			Use:   h.verb,
			Short: h.short,
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				raw, err := io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return err
				}
				return h.run(cmd, harness, hook.ParseInput(raw))
			},
		})
	}
	var rules []string
	deny := &cobra.Command{
		Use:    hook.VerbDeny,
		Short:  "Judge a dispatched performer's shell command against its deny rules",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			raw, err := io.ReadAll(cmd.InOrStdin())
			if err != nil {
				return err
			}
			in := hook.ParseInput(raw)
			if !in.IsShell() {
				return nil
			}
			if reason, denied := hook.DeniedShell(in.Command, rules); denied {
				_, err := cmd.OutOrStdout().Write(hook.Deny(harness, reason))
				return err
			}
			return nil
		},
	}
	deny.Flags().StringArrayVar(&rules, "rule", nil, "a deny rule, Bash(satelle <noun> <verb>:*); repeat for each")
	cmd.AddCommand(deny)
	return cmd
}

func hookSession(in hook.Input) string {
	if s := sessionFromEnv(); s != "" {
		return s
	}
	return in.Session
}

func hookDir(in hook.Input) string {
	if v := strings.TrimSpace(os.Getenv(config.ProjectDirEnv)); v != "" {
		return v
	}
	if v := hook.ProjectDir(); v != "" {
		return v
	}
	if in.Cwd != "" {
		return in.Cwd
	}
	for _, r := range in.Roots {
		if r = strings.TrimSpace(r); r != "" {
			return r
		}
	}
	wd, _ := os.Getwd()
	return wd
}

func hookDefers(harness string, in hook.Input) bool {
	return hook.Defers(harness, in, func() (string, bool) {
		r, err := findOwnRepo(hookDir(in))
		return r.Tree, err == nil
	})
}

var tempRootsOverride []string

func runHookGate(cmd *cobra.Command, harness string, in hook.Input) error {
	if !in.IsEdit() && !in.IsShell() {
		return nil
	}
	if hookDefers(harness, in) {
		return nil
	}
	r, err := findOwnRepo(hookDir(in))
	if err != nil {
		return nil
	}
	session := hookSession(in)
	if session != "" {
		_ = seatlife.ObserveMeta(config.GlobalDir(), session, hookMeta(harness, in))
	}
	g := hook.Gate{Root: r.Tree, TempRoots: tempRootsOverride, TeamBound: func() bool { return teamBound(r) }, Installed: installedComponent()}
	k, err := r.open()
	if err != nil {
		rel, _ := filepath.Rel(r.Tree, r.DataDir)
		g.Exempt = []string{filepath.ToSlash(rel) + "/**"}
		g.Seated = func() (string, bool) { return seatedUnconfigured(r, session) }
		g.Grant = func(tree string) hook.Grant { return grantUnconfigured(r, session, tree) }
		g.Push = func(branch string) hook.Verdict { return pushVerdictUnconfigured(r, session, branch) }
		v := judgeHook(g, in)
		switch {
		case v.Allow, v.Keep:
		case v.AttachOnly:
			v.Reason += " This repo's configuration is also invalid; repair it from a session that holds no seat at this tree, or in the operator's own editor (`satelle validate --session <session>` lists every problem).\n" + err.Error()
		default:
			v.Reason = "satelle: this repo's configuration is invalid, so only its own files may be edited until `satelle validate` passes.\n" + err.Error()
		}
		return writeVerdict(cmd, harness, v)
	}
	defer k.Close()
	g.Exempt = k.Settings.Gate.EditExemptPaths
	g.Locked = k.Settings.Gate.LockedPaths
	g.Grant = func(tree string) hook.Grant { return grantAt(k, session, tree) }
	g.Seated = func() (string, bool) {
		if session == "" {
			return "", false
		}
		return describeSeats(k.Cache.Seats(session, ""))
	}
	g.Targets = sync.OnceValue(func() []hook.Target { return seatedTargets(k, r, session) })
	g.NoSeats = func() bool {
		if session == "" {
			return false
		}
		seats, err := k.Cache.Seats(session, "")
		return err == nil && len(seats) == 0
	}
	g.Checkouts = sync.OnceValue(func() []string { return registeredCheckouts(k, r) })
	g.WorktreeItem = func(q hook.WorktreeAdd) string { return worktreeItemReason(k, r, q) }
	g.SeatedAt = func(tree string) []hook.SeatedItem { return seatedItemsAt(k, r, session, tree) }
	g.BranchPrefixes = k.Settings.Repo.BranchPrefixes
	g.DataCommands = k.Settings.Hook.DataCommands
	g.Push = func(branch string) hook.Verdict {
		return pushVerdict(session, branch, k.Settings.Repo.BranchPrefixes, k.Cache.Item,
			func() ([]item.Seat, error) { return k.Cache.Seats(session, "") },
			func(it item.Item) (string, error) { return editScope(k.Resolver(), it) })
	}
	v := judgeHook(g, in)
	if !v.Allow && session == "" {
		v.Reason += " (no session id: the harness sent none and SATELLE_SESSION is unset)"
	}
	return writeVerdict(cmd, harness, v)
}

func seatedUnconfigured(r repo, session string) (string, bool) {
	if session == "" {
		return "", false
	}
	_, ch, err := openRecord(r)
	if err != nil {
		return describeSeats(nil, err)
	}
	defer ch.Close()
	return describeSeats(ch.Seats(session, ""))
}

func describeSeats(seats []item.Seat, err error) (string, bool) {
	if err != nil {
		return "this session's seats cannot be read: " + err.Error(), true
	}
	if len(seats) == 0 {
		return "", false
	}
	parts := make([]string, 0, len(seats))
	for _, s := range seats {
		parts = append(parts, s.Item+" at "+s.Location)
	}
	return strings.Join(parts, "; "), true
}

func pathVariants(p string) []string {
	if strings.TrimSpace(p) == "" {
		return nil
	}
	out := []string{filepath.Clean(p)}
	if abs, err := filepath.Abs(p); err == nil && !slices.Contains(out, abs) {
		out = append(out, abs)
	}
	if real, err := filepath.EvalSymlinks(p); err == nil && !slices.Contains(out, real) {
		out = append(out, real)
	}
	return out
}

type herdrOwned struct {
	home  string
	paths []string
}

func installedComponent() func(abs, tree string) (hook.InstalledFile, bool) {
	load := sync.OnceValues(func() ([]string, []herdrOwned) {
		satHome := config.GlobalDir()
		homes := herdr.RecordedHomes(satHome)
		g, _ := config.LoadGlobal()
		if h, _ := herdr.Home(g.Herdr.Home); h != "" {
			homes = append(homes, h)
		}
		var owned []herdrOwned
		for _, h := range homes {
			for _, v := range pathVariants(h) {
				dirs, files := herdr.Owned(v)
				owned = append(owned, herdrOwned{home: v, paths: append(dirs, files...)})
			}
		}
		return pathVariants(satHome), owned
	})
	return func(abs, tree string) (hook.InstalledFile, bool) {
		if h, ok := hook.HookFileOf(tree, abs); ok {
			return hook.InstalledFile{What: "the " + h + " hook file (or a directory holding it)", Command: "satelle agents install " + h + " --session <session>"}, true
		}
		satRoots, owned := load()
		for _, r := range satRoots {
			if hook.Within(r, abs) {
				return hook.InstalledFile{What: "in satelle's machine directory " + r, Command: "satelle settings set, or the satelle command that writes it"}, true
			}
		}
		for _, o := range owned {
			for _, p := range o.paths {
				if hook.Within(p, abs) || (hook.Within(o.home, abs) && hook.Within(abs, p)) {
					return hook.InstalledFile{What: "satelle's herdr mod and layout (or a directory holding them)", Command: "satelle herdr install --session <session>"}, true
				}
			}
		}
		return hook.InstalledFile{}, false
	}
}

func registeredCheckouts(k *kernel.Kernel, r repo) []string {
	var out []string
	for _, name := range k.Repos.Targets() {
		if co := checkoutOf(k.Repos, name, r.gitEnv); co.state == repoOK {
			out = append(out, canonical(co.path))
		}
	}
	return out
}

func worktreeItemReason(k *kernel.Kernel, r repo, q hook.WorktreeAdd) string {
	id, self, tree := q.ID, q.Self, q.Tree
	it, ok, err := k.CachedItem(id)
	switch {
	case err != nil:
		return "the items cannot be read: " + err.Error()
	case !ok:
		return "no item " + id + " in this repository"
	}
	target := it.Target()
	switch {
	case self && target != reporeg.Self:
		return "item " + id + " targets repo " + target + "; create its worktree in that repository's registered checkout"
	case !self && target == reporeg.Self:
		return "item " + id + " targets this repository, whose checkout is not " + tree
	case !self:
		if co := checkoutOf(k.Repos, target, r.gitEnv); co.state != repoOK || canonical(co.path) != tree {
			return "item " + id + " targets " + target + ", whose checkout is not " + tree
		}
	}
	w, ok := k.Workflows[it.Workflow]
	if !ok || w == nil {
		return "item " + id + "'s workflow " + it.Workflow + " cannot be read"
	}
	seats, err := k.Cache.Seats("", id)
	if err != nil {
		return "the seats on " + id + " cannot be read: " + err.Error()
	}
	if start := w.StartState(); it.Status == start {
		if q.Existing {
			return fmt.Sprintf("item %s is at its workflow's start state %q; create its worktree with git worktree add -b %s <path> origin/main", id, start, q.Branch)
		}
		if len(seats) > 0 {
			return "session " + seats[0].Session + " is seated on " + id
		}
		return ""
	}
	if w.IsTerminal(it.Status) {
		return fmt.Sprintf("item %s is in terminal state %q", id, it.Status)
	}
	home := config.GlobalDir()
	here, _ := config.ReadMachineID(home)
	for _, s := range seats {
		if st, ev := seatlife.StandingOf(home, here, s); st != seatlife.Gone {
			return fmt.Sprintf("session %s holds a live seat on %s (%s: %s)", s.Session, id, st, ev)
		}
	}
	for _, s := range seats {
		p, ok := strings.CutPrefix(s.Location, kernel.LocationLocal)
		if !ok {
			continue
		}
		switch present, err := recordedWorkTree(p); {
		case err != nil:
			return fmt.Sprintf("the seat of session %s on %s records local:%s, which satelle cannot confirm is gone (%v); remove %s, or seat at it if it is the item's worktree", s.Session, id, p, err, p)
		case present:
			return fmt.Sprintf("the seat of session %s on %s records local:%s, which still exists as a git work tree; seat at it with satelle story seat %s --location local:%s", s.Session, id, p, id, p)
		}
	}
	if q.ItemBranch != "" {
		return "item branch " + q.ItemBranch + " already exists in " + tree + "; recreate the worktree on it with git worktree add <path> " + q.ItemBranch
	}
	return ""
}

func judgeHook(g hook.Gate, in hook.Input) hook.Verdict {
	cwd := in.Cwd
	if cwd == "" {
		cwd = g.Root
	}
	cwd = hook.CanonicalPath(cwd)
	if in.IsShell() {
		return g.Bash(in.Command, cwd)
	}
	return g.Edit(hook.JoinLiteral(cwd, in.Path))
}

func writeVerdict(cmd *cobra.Command, harness string, v hook.Verdict) error {
	if v.Allow {
		return nil
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), string(hook.Deny(harness, v.Reason)))
	return err
}

func grantAt(k *kernel.Kernel, session, tree string) hook.Grant {
	var g hook.Grant
	if session == "" {
		return g
	}
	seats, err := k.Cache.Seats(session, "")
	if err != nil {
		return g
	}
	want := kernel.LocalLocation(tree)
	for _, s := range seats {
		it, ok, err := k.CachedItem(s.Item)
		if err != nil || !ok {
			continue
		}
		if s.Location != want {
			at, err := worktreeSeated(k.Cache, it, session)
			if err != nil {
				return hook.Grant{AttachOnly: true, Item: it.ID, State: it.Status, Unread: err.Error()}
			}
			if !at {
				continue
			}
		}
		scope, err := editScope(k.Resolver(), it)
		if err != nil {
			return hook.Grant{AttachOnly: true, Item: it.ID, State: it.Status, Unread: err.Error()}
		}
		switch scope {
		case workflow.EditsTree:
			if it.Target() == reporeg.Self {
				g.Tree = true
			}
		case workflow.EditsAttachments:
			if !g.AttachOnly {
				g.AttachOnly, g.Item, g.State = true, it.ID, it.Status
			}
		}
	}
	return g
}

func seatedItemsAt(k *kernel.Kernel, r repo, session, tree string) []hook.SeatedItem {
	if session == "" {
		return nil
	}
	seats, err := k.Cache.Seats(session, "")
	if err != nil {
		return nil
	}
	var out []hook.SeatedItem
	for _, s := range seats {
		it, ok, err := k.CachedItem(s.Item)
		if err != nil {
			return nil
		}
		if !ok {
			continue
		}
		if it.Target() == reporeg.Self {
			if s.Location == kernel.LocalLocation(tree) && hook.SameRepo(r.Tree, tree) {
				out = append(out, hook.SeatedItem{ID: it.ID, Self: true})
			}
			continue
		}
		events, err := k.Cache.Events(it.ID, "")
		if err != nil {
			return nil
		}
		checkout, at := kernel.WorktreeSeat(it, events, session)
		if !at {
			continue
		}
		dir, err := k.SeatWorktree(it, checkout)
		if err != nil {
			return nil
		}
		if canonical(dir) == tree {
			out = append(out, hook.SeatedItem{ID: it.ID})
		}
	}
	return out
}

func worktreeSeated(c *cache.Cache, it item.Item, session string) (bool, error) {
	if it.Target() == reporeg.Self {
		return false, nil
	}
	events, err := c.Events(it.ID, "")
	if err != nil {
		return false, err
	}
	_, ok := kernel.WorktreeSeat(it, events, session)
	return ok, nil
}

func seatedTargets(k *kernel.Kernel, r repo, session string) []hook.Target {
	if session == "" {
		return nil
	}
	unread := func(err error) hook.Target {
		return hook.Target{Problem: "this session's seats cannot be read: " + err.Error()}
	}
	seats, err := k.Cache.Seats(session, "")
	if err != nil {
		return []hook.Target{unread(err)}
	}
	type resolved struct{ tree, problem string }
	names := map[string]resolved{}
	resolve := func(name string) resolved {
		if v, ok := names[name]; ok {
			return v
		}
		var v resolved
		if !slices.Contains(k.Repos.Targets(), name) {
			v.problem = "it is not registered in .satelle/" + kernel.ReposFile
		} else if co := checkoutOf(k.Repos, name, r.gitEnv); co.state == repoOK {
			v.tree = canonical(co.path)
		} else {
			v.problem = checkoutProblem(k.Repos, name, co)
		}
		names[name] = v
		return v
	}
	byTree := map[string]*hook.Target{}
	var problems []hook.Target
	seen := map[string]bool{}
	want := kernel.LocalLocation(r.Tree)
	for _, s := range seats {
		it, ok, err := k.CachedItem(s.Item)
		if err != nil {
			if s.Location == want {
				problems = append(problems, unread(err))
			}
			continue
		}
		if !ok {
			continue
		}
		name := it.Target()
		if name == reporeg.Self {
			continue
		}
		events, err := k.Cache.Events(it.ID, "")
		if err != nil {
			problems = append(problems, hook.Target{Names: []string{name}, Item: it.ID, Problem: "this session's seat on " + it.ID + " cannot be read: " + err.Error()})
			continue
		}
		checkout, at := kernel.WorktreeSeat(it, events, session)
		if s.Location != want && !at {
			continue
		}
		if _, err := kernel.LiveCheckout(it, events); err != nil {
			problems = append(problems, hook.Target{Names: []string{name}, Item: it.ID, Problem: err.Error()})
			continue
		}
		var tree string
		if s.Location == want {
			v := resolve(name)
			if v.problem != "" {
				if !seen[name] {
					seen[name] = true
					problems = append(problems, hook.Target{Names: []string{name}, Item: it.ID, Problem: v.problem})
				}
				continue
			}
			tree = v.tree
		} else {
			dir, err := k.SeatWorktree(it, checkout)
			if err != nil {
				problems = append(problems, hook.Target{Names: []string{name}, Item: it.ID, Problem: err.Error()})
				continue
			}
			tree = dir
		}
		gr, grants, err := seatGrantFor(k, it)
		if err != nil {
			problems = append(problems, hook.Target{Names: []string{name}, Item: it.ID, Problem: err.Error()})
			continue
		}
		if !grants {
			continue
		}
		t := byTree[tree]
		if t == nil {
			t = &hook.Target{Tree: tree, Item: it.ID}
			byTree[tree] = t
		}
		if !slices.Contains(t.Names, name) {
			t.Names = append(t.Names, name)
		}
		switch {
		case gr.AttachOnly && !t.Grant.AttachOnly:
			t.Grant, t.Item = gr, it.ID
		case gr.Tree && !t.Grant.AttachOnly:
			t.Grant.Tree = true
		}
	}
	var out []hook.Target
	for _, tree := range slices.Sorted(maps.Keys(byTree)) {
		t := byTree[tree]
		slices.Sort(t.Names)
		out = append(out, *t)
	}
	return append(out, problems...)
}

func seatGrantFor(k *kernel.Kernel, it item.Item) (hook.Grant, bool, error) {
	scope, err := editScope(k.Resolver(), it)
	if err != nil {
		return hook.Grant{}, false, err
	}
	switch scope {
	case workflow.EditsTree:
		return hook.Grant{Tree: true}, true, nil
	case workflow.EditsAttachments:
		return hook.Grant{AttachOnly: true, Item: it.ID, State: it.Status}, true, nil
	}
	return hook.Grant{}, false, nil
}

func targetGrant(k *kernel.Kernel, r repo, session, name string) (hook.Grant, string, error) {
	seats, err := k.Cache.Seats(session, "")
	if err != nil {
		return hook.Grant{}, "", fmt.Errorf("this session's seats cannot be read: %w", err)
	}
	var g hook.Grant
	id := ""
	want := kernel.LocalLocation(r.Tree)
	for _, s := range seats {
		if s.Location != want {
			continue
		}
		it, ok, err := k.CachedItem(s.Item)
		if err != nil {
			return hook.Grant{}, "", fmt.Errorf("this session's seats cannot be read: %w", err)
		}
		if !ok || it.Target() != name {
			continue
		}
		gr, grants, err := seatGrantFor(k, it)
		if err != nil {
			return hook.Grant{}, "", fmt.Errorf("the edit scope of %s cannot be read: %w", it.ID, err)
		}
		switch {
		case !grants:
		case gr.AttachOnly:
			return gr, it.ID, nil
		case !g.Tree:
			g, id = gr, it.ID
		}
	}
	return g, id, nil
}

func provisionTargets(k *kernel.Kernel, r repo, session, name, tree string, co reporeg.Checkout, gr hook.Grant, id string) ([]hook.Target, error) {
	scrubbed := r
	scrubbed.gitEnv = config.TargetGitEnv(os.Environ())
	missing := ""
	if reporeg.CloneTarget(co) {
		missing = checkoutProblem(k.Repos, name, checkoutOf(k.Repos, name, scrubbed.gitEnv))
	}
	var out []hook.Target
	for _, t := range seatedTargets(k, scrubbed, session) {
		if slices.Contains(t.Names, name) && t.Grant.AttachOnly {
			return nil, fmt.Errorf("this session's seat on %s at local:%s is in state \"%s\", whose performer produces an attachment, not a change to the tree; no path of %s is written while that seat holds",
				t.Item, t.Tree, t.Grant.State, name)
		}
		if slices.Contains(t.Names, name) && (t.Problem == "" || t.Problem == missing) {
			continue
		}
		out = append(out, t)
	}
	return append(out, hook.Target{Names: []string{name}, Tree: tree, Item: id, Grant: gr}), nil
}

func grantUnconfigured(r repo, session, tree string) hook.Grant {
	g := seatGrantUnconfigured(r, session, tree)
	g.Tree = false
	return g
}

func seatGrantUnconfigured(r repo, session, tree string) hook.Grant {
	var g hook.Grant
	if session == "" {
		return g
	}
	_, ch, err := openRecord(r)
	if err != nil {
		return hook.Grant{AttachOnly: true, Unread: "this session's seats cannot be read: " + err.Error()}
	}
	defer ch.Close()
	seats, err := ch.Seats(session, "")
	if err != nil {
		return hook.Grant{AttachOnly: true, Unread: "this session's seats cannot be read: " + err.Error()}
	}
	want := kernel.LocalLocation(tree)
	dir := filepath.Join(r.DataDir, kernel.WorkflowsDir)
	for _, s := range seats {
		if g.AttachOnly {
			continue
		}
		it, ok, err := ch.Item(s.Item)
		if err != nil {
			if s.Location == want {
				g = hook.Grant{AttachOnly: true, Unread: "this session's seats cannot be read: " + err.Error()}
			}
			continue
		}
		if !ok {
			continue
		}
		if s.Location != want {
			at, err := worktreeSeated(ch, it, session)
			if err != nil {
				g = hook.Grant{AttachOnly: true, Item: it.ID, State: it.Status, Unread: err.Error()}
				continue
			}
			if !at {
				continue
			}
		}
		scope, err := workflow.StateEditScope(dir, it.Workflow, it.Status)
		switch {
		case err != nil:
			g = hook.Grant{AttachOnly: true, Item: it.ID, State: it.Status, Unread: err.Error()}
		case scope == workflow.EditsAttachments:
			g = hook.Grant{AttachOnly: true, Item: it.ID, State: it.Status}
		case scope == workflow.EditsTree:
			g.Tree = g.Tree || it.Target() == reporeg.Self
		}
	}
	return g
}

func pushVerdict(session, branch string, prefixes []string, lookup func(string) (item.Item, bool, error), seats func() ([]item.Seat, error), scope func(item.Item) (string, error)) hook.Verdict {
	blocked := "satelle: git push to " + branch + " blocked"
	it, ok, err := lookup(branch)
	if err != nil {
		return hook.Verdict{Reason: blocked + ": the items cannot be read to tell whether it is an item's branch: " + err.Error()}
	}
	if !ok || it.ID != branch {
		id, pok := hook.PrefixedItem(branch, prefixes)
		if !pok {
			return hook.Verdict{Allow: true}
		}
		it, ok, err = lookup(id)
		if err != nil {
			return hook.Verdict{Reason: blocked + ": the items cannot be read to tell whether it is an item's branch: " + err.Error()}
		}
		if !ok || it.ID != id {
			return hook.Verdict{Allow: true}
		}
	}
	refuse := fmt.Sprintf("%s. %s is the branch of item %s (%q), and this session holds no seat on %s in a state whose performer may change the tree. "+
		"A session pushes only to the branch of an item it is seated on to edit: push your own item's branch, or seat on %s in such a state "+
		"(satelle story seat %s --session <session>). See satelle help edit-gate --session <session>.", blocked, branch, it.ID, it.Title, it.ID, it.ID, it.ID)
	if session == "" {
		return hook.Verdict{Reason: refuse}
	}
	held, err := seats()
	if err != nil {
		return hook.Verdict{Reason: blocked + ": this session's seats cannot be read: " + err.Error()}
	}
	for _, s := range held {
		if s.Item != it.ID {
			continue
		}
		sc, err := scope(it)
		if err != nil {
			return hook.Verdict{Reason: fmt.Sprintf("%s: the edit scope of item %s in state %q cannot be read: %v", blocked, it.ID, it.Status, err)}
		}
		if sc == workflow.EditsTree {
			return hook.Verdict{Allow: true}
		}
	}
	return hook.Verdict{Reason: refuse}
}

func pushVerdictUnconfigured(r repo, session, branch string) hook.Verdict {
	_, ch, err := openRecord(r)
	if err != nil {
		return hook.Verdict{Reason: "satelle: git push to " + branch + " blocked: the items and seats cannot be read: " + err.Error()}
	}
	defer ch.Close()
	dir := filepath.Join(r.DataDir, kernel.WorkflowsDir)
	st, _ := kernel.LoadSettings(r.DataDir)
	return pushVerdict(session, branch, st.Repo.BranchPrefixes, ch.Item,
		func() ([]item.Seat, error) { return ch.Seats(session, "") },
		func(it item.Item) (string, error) { return workflow.StateEditScope(dir, it.Workflow, it.Status) })
}

func runHookContext(cmd *cobra.Command, harness string, in hook.Input) error {
	if hookDefers(harness, in) {
		return nil
	}
	recordSession(harness, in, seatlife.Start)
	text, notice, ok := sessionContext(in, harness, true)
	if !ok {
		return nil
	}
	return printAnswer(cmd, hook.Context(harness, hook.EventSessionStart, text, notice))
}

func printAnswer(cmd *cobra.Command, a []byte) error {
	if a == nil {
		return nil
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), string(a))
	return err
}

func runHookPrompt(cmd *cobra.Command, harness string, in hook.Input) error {
	if hookDefers(harness, in) {
		return nil
	}
	recordSession(harness, in, seatlife.Resolve)
	if in.MidTurn {
		return printAnswer(cmd, hook.Context(harness, hook.EventPrompt, "", ""))
	}
	text, _, ok := sessionContext(in, harness, false)
	if !ok {
		return nil
	}
	return printAnswer(cmd, hook.Context(harness, hook.EventPrompt, text, ""))
}

func runHookStopcheck(cmd *cobra.Command, harness string, in hook.Input) error {
	if hookDefers(harness, in) {
		return nil
	}
	if reason, block := stopCheck(in); block {
		return printAnswer(cmd, hook.StopBlock(harness, reason))
	}
	return printAnswer(cmd, hook.StopAnswer(harness))
}

func hookMeta(harness string, in hook.Input) seatlife.Meta {
	return seatlife.Meta{Harness: in.Harness(harness), Model: in.Model}
}

func recordSession(harness string, in hook.Input, record func(home, session string, ancestors []procgroup.Proc, meta seatlife.Meta) error) {
	session := hookSession(in)
	if session == "" {
		return
	}
	if _, err := findOwnRepo(hookDir(in)); err != nil {
		return
	}
	anc := procgroup.Ancestors(os.Getpid())
	meta := hookMeta(harness, in)
	if len(anc) == 0 && meta == (seatlife.Meta{}) {
		return
	}
	_ = record(config.GlobalDir(), session, anc, meta)
}

func sessionContext(in hook.Input, harness string, inject bool) (text, notice string, ok bool) {
	v, err := resolveTarget(hookDir(in), false)
	if err != nil {
		return "", "", false
	}
	if v.mapped() {
		return mappedSessionContext(v, in, harness, inject)
	}
	r := v.control
	if m := kernel.LegacyMarkers(r.DataDir); len(m) > 0 {
		line := needsUpgradeLine(r.Tree, m) + "\n"
		if inject {
			notice = line
		}
		return line, notice, true
	}
	src := &sessionSource{Session: hookSession(in), Dir: hookDir(in)}
	if k, err := r.open(); err != nil {
		src.Invalid = err
	} else {
		defer k.Close()
		src.Settings, src.Harness = k.Settings, k.Harness
		src.Seats = func(session string) []seatView {
			seats, _ := seatsOf(k, session)
			return seats
		}
		if inject {
			src.Inject, src.InjectBodies, src.InjectNote = seatedInject(k, r, src.Session)
		}
	}
	text, notice, _ = sessionStartText(v, src, harness, inject)
	return text, notice, true
}

func mappedSessionContext(v targetView, in hook.Input, harness string, inject bool) (text, notice string, ok bool) {
	r := v.control
	if len(kernel.LegacyMarkers(r.DataDir)) > 0 {
		return "", "", false
	}
	src := &sessionSource{Session: hookSession(in), Dir: r.Tree, NoDoctor: true}
	k, err := v.open()
	if err != nil {
		return targetLine(v) + sessionLine(src.Session), "", true
	}
	defer k.Close()
	src.Settings, src.Harness = k.Settings, k.Harness
	src.Seats = func(session string) []seatView {
		seats, _ := seatsOf(k, session)
		return seats
	}
	if inject {
		src.Inject, src.InjectBodies, src.InjectNote = seatedInject(k, r, src.Session)
	}
	text, notice, _ = sessionStartText(v, src, harness, inject)
	return text, notice, true
}

func sessionLine(session string) string {
	if session == "" {
		return "satelle session: unknown (the harness sent no session id and SATELLE_SESSION is unset).\n"
	}
	return fmt.Sprintf("satelle session: %s\n", session)
}

func renderSession(r repo, k *sessionSource, harness string, inject bool) (text, notice string, idx *indexedContext) {
	session := k.Session
	var b strings.Builder
	if err := k.Invalid; err != nil {
		fmt.Fprintf(&b, "satelle: this repo's configuration is invalid; run `satelle validate`.\n%v\n", err)
		b.WriteString(sessionLine(session))
		if inject && !k.NoDoctor {
			block, n := sessionDoctor(k.Dir, harness)
			b.WriteString(block)
			notice = n
		}
		return b.String(), notice, nil
	}
	if inject {
		b.WriteString(framingLines(r, k))
	}
	b.WriteString(sessionLine(session))
	b.WriteString(contextEnvLines(k.Settings.Hook.ContextEnv, os.LookupEnv, config.WithheldNames(os.Environ())))
	if session != "" {
		seats := k.Seats(session)
		printSeats(&b, seats)
		if k.InjectNote != "" {
			b.WriteString(k.InjectNote + "\n")
		}
	}
	if g := sessionGuidance(r); g != "" {
		b.WriteString(g)
		b.WriteString("\n")
	}
	b.WriteString(forkContext(r))
	if inject {
		if !k.NoDoctor {
			block, n := sessionDoctor(k.Dir, harness)
			b.WriteString(block)
			notice = n
		}
		preface := b.String()
		files := k.injectFiles()
		for _, f := range files {
			body, err := k.injectBody(r, f)
			if err != nil {
				fmt.Fprintf(&b, "\nsatelle: [hook] inject file %s: %v\n", f, err)
				continue
			}
			fmt.Fprintf(&b, "\n%s\n", body)
		}
		if overLimit(harness, b.String(), notice, k.Harness[harness].ContextLimitBytes, len(files)) {
			entries := injectIndex(r, k, files)
			return indexForm(preface, entries, r.Tree, harness), notice, &indexedContext{InlineBytes: emittedBytes(harness, b.String(), notice), Limit: k.Harness[harness].ContextLimitBytes, Entries: entries}
		}
	}
	return b.String(), notice, nil
}

func contextFile(r repo, path string) (string, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(r.Tree, path)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(body), "\n"), nil
}

func sessionGuidance(r repo) string {
	body, err := contextFile(r, filepath.Join(r.DataDir, kernel.SessionFile))
	if err == nil {
		return body
	}
	if errors.Is(err, fs.ErrNotExist) && slices.Contains(kernel.InitPolicy(r.DataDir).Removed, kernel.SessionFile) {
		return ""
	}
	name := filepath.ToSlash(filepath.Join(filepath.Base(r.DataDir), kernel.SessionFile))
	line := fmt.Sprintf("satelle: %s is missing, so this session has no command guidance; adding it is a substrate story for the user to decide to raise (satelle init says how).", name)
	if !errors.Is(err, fs.ErrNotExist) {
		line += fmt.Sprintf(" (%v)", err)
	}
	return line
}

func forkContext(r repo) string {
	st, ok, err := syncstate.Load(config.GlobalDir(), uiRepoRoot(r))
	if err != nil || !replicates(st, ok) {
		return ""
	}
	var b strings.Builder
	for _, f := range st.SyncForks {
		b.WriteString("satelle: " + forkLine(f) + "\n")
	}
	return b.String()
}

var sessionDoctorContext = func() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), doctorHookBudget)
}

func sessionDoctor(dir, harness string) (block, notice string) {
	ctx, cancel := sessionDoctorContext()
	defer cancel()
	in, _ := doctorInputFor(findOwnRepo(dir))
	in.harness = harness
	in.sessionStart = true
	rep := runDoctor(ctx, in)
	if in.inRepo {
		if st, _, err := syncstate.Load(config.GlobalDir(), uiRepoRoot(in.r)); err == nil {
			rep = leftForSession(rep, st.Unattended, time.Now())
		}
	}
	return doctorBlock(rep, doctorHookBudget), doctorNotice(rep)
}
