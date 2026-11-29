package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/agent"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/substrate"
)

func agentsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agents",
		Short: "Install, remove or refresh harness hook files, or print auto-mode guidance (" + strings.Join(hook.Harnesses, ", ") + ")",
		Long: `agents install writes a harness's hook file so its sessions call satelle's
hook handlers: claude (.claude/settings.json), grok (.grok/hooks/satelle.json),
pi (.pi/extensions/satelle.ts), cursor (.cursor/hooks.json) and agy
(.agents/hooks.json, under its "satelle" key; other keys are kept). satelle's
entries are the hook commands whose first word is satelle and whose second is
hook: they are replaced by the current set. A command whose first word is
satelle naming a command this binary lacks (the pre-v1 satelle reindex) is
removed. Every other entry is kept, a satelle command this binary has
included; a command that wraps satelle (sh -c, env, timeout, NAME=value, an
if-block) is not satelle's entry and is left as it is. A file whose hooks
would not change is not written. On a file git tracks, install writes the
working tree only; commit the change in that repo.
agents remove strips satelle's entries again.
agents refresh applies the install rule to every registered project
(~/.satelle/config.toml [projects]), to each harness in use there: one its
.satelle/agents.toml runs (claude, cursor-agent, grok, pi or agy) or whose
configuration directory (.claude, .cursor, .grok, .pi, .agents) the repo has. It leaves
a file git tracks, a pi extension that is not satelle's, and every file of a
repo whose .satelle/satelle.toml sets [hook] refresh = false, and names each.
satelle update runs it after replacing the binaries.
agents install claude and agents refresh, and so satelle update, also write
satelle's autoMode.environment in ~/.claude/settings.json from each registered
project's .satelle/auto-mode.md as committed on refs/remotes/origin/main, and
keep every other setting.
agents auto-mode <harness> prints a harness's auto-mode configuration block
built from .satelle/auto-mode.md to stdout and names where it belongs on
stderr, without writing any file.`,
	}
	for _, verb := range []string{"install", "remove"} {
		cmd.AddCommand(&cobra.Command{
			Use:       verb + " <harness>...",
			Short:     verb + " harness hook files in this repo",
			Args:      cobra.MinimumNArgs(1),
			ValidArgs: hook.Harnesses,
			RunE: func(cmd *cobra.Command, args []string) error {
				r, err := findRepo("")
				if err != nil {
					return err
				}
				out := cmd.OutOrStdout()
				if verb == "remove" {
					for _, h := range args {
						path, err := hook.Remove(r.Tree, h)
						if err != nil {
							return err
						}
						fmt.Fprintf(out, "removed %s hooks: %s\n", h, path)
					}
					return nil
				}
				if err := installHooks(out, r.Tree, args, staleHook(substrateTree(NewRootCmd()))); err != nil {
					return err
				}
				if failed := refreshAutoMode(out, args); failed > 0 {
					return &exitError{code: ExitError, msg: fmt.Sprintf("agents install: auto-mode guidance not refreshed (%d failure(s))", failed)}
				}
				return nil
			},
		})
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "refresh",
		Short: "Refresh the hook files of every registered project's harnesses in use",
		Long: `refresh gives each harness in use in every registered project satelle's
current hook files. It also refreshes the herdr panel where 'satelle herdr
install' put it, and adds it nowhere else.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if failed := refreshMachine(cmd.OutOrStdout()); failed > 0 {
				return &exitError{code: ExitError, msg: fmt.Sprintf("agents refresh: %d harness file(s) or project(s) not refreshed", failed)}
			}
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:       "auto-mode <harness>",
		Short:     "Print a harness's auto-mode guidance block from " + config.DefaultDataDir + "/" + kernel.AutoModeFile,
		Args:      cobra.ExactArgs(1),
		ValidArgs: hook.Harnesses,
		RunE: func(cmd *cobra.Command, args []string) error {
			harness := args[0]
			display, err := hook.AutoModeDisplay(harness)
			if err != nil {
				return err
			}
			r, err := findRepo("")
			if err != nil {
				return err
			}
			guidance, err := readRegularFile(filepath.Join(r.DataDir, kernel.AutoModeFile))
			if err != nil {
				return err
			}
			out, err := hook.FormatAutoMode(harness, guidance)
			if err != nil {
				return err
			}
			if _, err := cmd.OutOrStdout().Write(out); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.ErrOrStderr(), "belongs in %s\n", display)
			return err
		},
	})
	return cmd
}

func readRegularFile(path string) ([]byte, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			rel := filepath.ToSlash(filepath.Join(config.DefaultDataDir, kernel.AutoModeFile))
			return nil, fmt.Errorf("%s is missing; print the starter file with `satelle init --print %s --session <session>`", rel, rel)
		}
		return nil, err
	}
	if !linfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(linfo, finfo) || !finfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return io.ReadAll(f)
}

func installHooks(out io.Writer, tree string, harnesses []string, stale func(string) bool) error {
	for _, h := range harnesses {
		path, changed, err := hook.Install(tree, h, stale)
		if err != nil {
			return err
		}
		if !changed {
			fmt.Fprintf(out, "%s hooks are current: %s\n", h, path)
			continue
		}
		fmt.Fprintf(out, "installed %s hooks: %s\n", h, path)
		rel, _ := hook.File(h)
		if tracked, err := (gitfacts.Repo{Dir: tree}).Tracks(rel); err == nil && tracked {
			fmt.Fprintf(out, "%s: git tracks this file; the change is uncommitted: commit it in this repo\n", path)
		}
		if w, ok := hiddenWiring(tree, h); ok {
			fmt.Fprintf(out, "%s: git ignores this file (%s), so a commit leaves it out and a clone has no %s hooks; to commit it, run in %s:\n  git add -f %s\n", path, w.Rule, h, tree, w.File)
		}
	}
	return nil
}

func hiddenWiring(tree, harness string) (hook.Wiring, bool) {
	for _, w := range hook.WiringOf(tree) {
		if w.Harness == harness && w.State == hook.WiringIgnored {
			return w, true
		}
	}
	return hook.Wiring{}, false
}

func harnessesInUse(tree string, cat agent.Catalog) []string {
	run := map[string]bool{}
	for _, b := range cat {
		if h, ok := hook.ForCLI(agent.Preset(b)); ok {
			run[h] = true
		}
	}
	var out []string
	for _, h := range hook.Harnesses {
		if st, err := os.Stat(filepath.Join(tree, hook.ConfigDir(h))); run[h] || (err == nil && st.IsDir()) {
			out = append(out, h)
		}
	}
	return out
}

func repoCatalog(r repo) agent.Catalog {
	cat, _, err := kernel.LoadAgents(r.DataDir)
	if err != nil {
		return agent.Catalog{}
	}
	return cat
}

func staleCall(tree substrate.Tree, cmd string) (why string, stale bool) {
	words, ok := hook.SatelleCall(cmd)
	if !ok {
		return "", false
	}
	_, why, stale = tree.Lacks(words)
	return why, stale
}

func staleHook(tree substrate.Tree) func(string) bool {
	return func(cmd string) bool { _, stale := staleCall(tree, cmd); return stale }
}

type harnessFile struct{ Harness, Path string }

type refreshFailure struct{ Path, Err string }

type projectRefresh struct {
	OptedOut bool
	Changed  []harnessFile
	Tracked  []harnessFile
	NotOwned []harnessFile
	Failures []refreshFailure
}

func refreshProject(r repo, stale func(string) bool) projectRefresh {
	var pr projectRefresh
	st, err := kernel.LoadSettings(r.DataDir)
	if err != nil {
		pr.Failures = append(pr.Failures, refreshFailure{filepath.Join(r.DataDir, kernel.SettingsFile), "cannot read .satelle/" + kernel.SettingsFile + ": " + err.Error()})
		return pr
	}
	if !st.Hook.Refreshes() {
		pr.OptedOut = true
		return pr
	}
	for _, h := range harnessesInUse(r.Tree, repoCatalog(r)) {
		path, changed, err := hook.Pending(r.Tree, h, stale)
		switch {
		case errors.Is(err, hook.ErrNotOwned):
			pr.NotOwned = append(pr.NotOwned, harnessFile{h, path})
			continue
		case err != nil:
			pr.Failures = append(pr.Failures, refreshFailure{path, err.Error()})
			continue
		case !changed:
			continue
		}
		rel, _ := hook.File(h)
		tracked, err := gitfacts.Repo{Dir: r.Tree}.Tracks(rel)
		if err != nil {
			pr.Failures = append(pr.Failures, refreshFailure{path, fmt.Sprintf("not refreshed: cannot tell whether git tracks it (%v)", err)})
			continue
		}
		if tracked {
			pr.Tracked = append(pr.Tracked, harnessFile{h, path})
			continue
		}
		if _, changed, err := hook.Refresh(r.Tree, h, stale); err != nil {
			pr.Failures = append(pr.Failures, refreshFailure{path, err.Error()})
		} else if changed {
			pr.Changed = append(pr.Changed, harnessFile{h, path})
		}
	}
	return pr
}

func registeredRepos() ([]repo, error) {
	gc, err := config.LoadGlobal()
	if err != nil {
		return nil, err
	}
	var out []repo
	for _, path := range gc.Projects.Paths {
		if st, err := os.Stat(path); err != nil || !st.IsDir() {
			continue
		}
		r, err := findRepo(path)
		if errors.Is(err, config.ErrNodeHint) {
			return nil, err
		}
		if err == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

func refreshAllHooks(out io.Writer) (failed int) {
	repos, err := registeredRepos()
	if err != nil {
		fmt.Fprintf(out, "harness files: cannot read the registered projects: %v\n", err)
		return 1
	}
	stale := staleHook(substrateTree(NewRootCmd()))
	n := 0
	for _, r := range repos {
		if len(kernel.LegacyMarkers(r.DataDir)) > 0 {
			fmt.Fprintf(out, "left %s: pre-1.0 .satelle; run '%s' there\n", r.Tree, kernel.UpgradeCommand)
			continue
		}
		pr := refreshProject(r, stale)
		if pr.OptedOut {
			fmt.Fprintf(out, "left %s: [hook] refresh = false in .satelle/%s\n", r.Tree, kernel.SettingsFile)
		}
		for _, f := range pr.Changed {
			fmt.Fprintf(out, "refreshed %s hooks: %s\n", f.Harness, f.Path)
		}
		for _, f := range pr.Tracked {
			fmt.Fprintf(out, "left %s: git tracks it; run '%s' there and commit the change in that repo\n", f.Path, wireFix(f.Harness))
		}
		for _, f := range pr.NotOwned {
			fmt.Fprintf(out, "left %s: it is not satelle's file; '%s' there replaces it\n", f.Path, wireFix(f.Harness))
		}
		for _, f := range pr.Failures {
			fmt.Fprintf(out, "%s: %s\n", f.Path, f.Err)
		}
		n += len(pr.Changed)
		failed += len(pr.Failures)
	}
	fmt.Fprintf(out, "harness files: %d refreshed across %d project(s)\n", n, len(repos))
	return failed
}

func refreshAutoMode(out io.Writer, harnesses []string) (failed int) {
	harnesses = hook.AutoModeHarnesses(harnesses)
	if len(harnesses) == 0 {
		return 0
	}
	repos, err := registeredRepos()
	if err != nil {
		fmt.Fprintf(out, "auto-mode guidance: cannot read the registered projects: %v\n", err)
		return 1
	}
	ref := "refs/remotes/" + kernel.DefaultBaseBranch
	rel := config.DefaultDataDir + "/" + kernel.AutoModeFile
	var lines []string
	projects := 0
	for _, r := range repos {
		if len(kernel.LegacyMarkers(r.DataDir)) > 0 {
			continue
		}
		body, found, err := kernel.CommittedFile(r.Tree, ref, rel)
		if err != nil {
			fmt.Fprintf(out, "%s: auto-mode guidance not read from %s: %v\n", r.Tree, ref, err)
			failed++
			continue
		}
		if !found {
			continue
		}
		projects++
		for _, l := range hook.AutoModeLines(body) {
			if !slices.Contains(lines, l) {
				lines = append(lines, l)
			}
		}
		if work, err := readRegularFile(filepath.Join(r.DataDir, kernel.AutoModeFile)); err != nil || !bytes.Equal(work, body) {
			fmt.Fprintf(out, "note: %s differs from its copy on %s; the committed lines were applied\n", filepath.Join(r.Tree, filepath.FromSlash(rel)), ref)
		}
	}
	if failed > 0 {
		fmt.Fprintf(out, "auto-mode guidance: not refreshed; %d project(s) unread\n", failed)
		return failed
	}
	if len(lines) == 0 {
		return 0
	}
	for _, h := range harnesses {
		failed += installAutoMode(out, h, lines, projects)
	}
	return failed
}

func installAutoMode(out io.Writer, harness string, lines []string, projects int) (failed int) {
	res, err := hook.InstallAutoMode(harness, lines)
	switch {
	case errors.Is(err, hook.ErrAutoModeUnavailable):
		return 0
	case err != nil:
		fmt.Fprintf(out, "%v\n", err)
		return 1
	case res.NoSettingsDir:
		return 0
	case !res.Changed:
		fmt.Fprintf(out, "%s auto-mode guidance is current: %s\n", harness, res.Path)
		return 0
	}
	fmt.Fprintf(out, "refreshed %s auto-mode guidance: %s (%d line(s) from %d project(s))\n", harness, res.Path, len(lines), projects)
	for _, l := range res.Added {
		fmt.Fprintf(out, "  + %s\n", strconv.Quote(l))
	}
	for _, l := range res.Removed {
		fmt.Fprintf(out, "  - %s\n", strconv.Quote(l))
	}
	return 0
}
