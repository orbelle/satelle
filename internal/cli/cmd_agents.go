package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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

const claudeAssessHelp = ` proposes .satelle/auto-mode.md from the same
files as assess agy: .satelle/workflows/*.toml, every .sh and .md file under
.satelle/skills/**, and the same for each part registered in
.satelle/repos.toml (testdata skipped, unregistered parts ignored, a command
called by path or through a variable not named). stdout is every non-empty
line of .satelle/auto-mode.md, unchanged and in order, followed by one sorted
line per command name found, of the form "Running <bin> is a routine step of
this repository's satelle workflows." A line is left out when
.satelle/auto-mode.md already holds that exact line. stderr names each added
line's source, one "<line> <- <path>:<line number>" line each.
agents install claude and agents refresh write the committed
.satelle/auto-mode.md lines followed by the lines assess claude derives from
the workflows and skills committed on origin/main; assess claude prints those
lines for review and writes no file.`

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
Auto-mode guidance, per harness (agents install <harness> and agents refresh,
and so satelle update, apply it from each registered project's copy as
committed on refs/remotes/origin/main; a project with no committed copy is
skipped, and nothing is written when no project has one):
  claude: satelle's autoMode.environment in ~/.claude/settings.json: every
    project's committed .satelle/auto-mode.md lines (satelle init writes a
    starter), then the lines assess claude derives from each project's
    committed workflows and skills, repeats dropped; a line no longer derived
    is removed, and every other setting is kept.
  agy: permissions.allow and permissions.deny in
    ~/.gemini/antigravity-cli/settings.json, from .satelle/agy-permissions.json
    (satelle init does not write it), a JSON object with string arrays allow
    and deny of agy rules such as "command(go test *)" or "read_file(*)",
    plus .satelle/repos/<part>/agy-permissions.json for each part registered
    in .satelle/repos.toml (other directories under .satelle/repos/ are
    ignored). The rules of every project and part are merged with repeats
    dropped and added after the entries already there; existing custom
    entries and every other key (agentMode, enableTerminalSandbox,
    toolPermission, model, ...) are kept and nothing is removed. A top-level hooks key, in the input or the settings, and
    unsandboxed(...) rules are refused.
The settings file is written by temp file and rename, and not at all when it
is current; it is refused when it or any directory between ~ and it is a
symlink, when it lies inside a git working tree, or when it does not decode.
agents auto-mode <harness> prints a harness's auto-mode configuration block
built from its working-tree file (.satelle/auto-mode.md for claude;
.satelle/agy-permissions.json and registered parts' copies for agy, printed as
{"permissions":{"allow":[...],"deny":[...]}}) to stdout and names where it
belongs on stderr, without writing any file.
agents auto-mode assess agy proposes .satelle/agy-permissions.json from the
repo's workflows, skills, registered parts and .satelle/repos.local.toml:
command(<bin>), read_file(<path>/**) and write_file(<path>/**) allow rules plus
the deny rules already committed, as {"allow":[...],"deny":[...]} on stdout,
with one "<rule> <- <source>" provenance line per rule on stderr. It writes no
file.
agents auto-mode assess claude` + claudeAssessHelp + `
pi, grok and cursor are unavailable for assess.`,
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
	autoMode := &cobra.Command{
		Use:   "auto-mode <harness>",
		Short: "Print a harness's auto-mode guidance block from its " + config.DefaultDataDir + " source file, or propose agy's or claude's with assess",
		Long: `auto-mode <harness> prints a harness's auto-mode configuration block built
from its working-tree file (.satelle/auto-mode.md for claude;
.satelle/agy-permissions.json and registered parts' copies for agy) to stdout
and names where it belongs on stderr, without writing any file.
auto-mode assess agy proposes .satelle/agy-permissions.json from the repo's
workflows, skills, registered parts and .satelle/repos.local.toml.
auto-mode assess claude` + claudeAssessHelp + `
See 'satelle agents auto-mode assess --help'.`,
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
			rules, err := workingAutoMode(r, harness)
			if err != nil {
				return err
			}
			out, err := hook.FormatAutoMode(harness, rules)
			if err != nil {
				return err
			}
			if _, err := cmd.OutOrStdout().Write(out); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.ErrOrStderr(), "belongs in %s\n", display)
			return err
		},
	}
	autoMode.AddCommand(&cobra.Command{
		Use:   "assess <harness>",
		Short: "Propose the harness's auto-mode file from the repo's workflows, skills and registered parts (agy, claude)",
		Long: `assess agy proposes .satelle/agy-permissions.json from what the repository
runs. It scans .satelle/workflows/*.toml, .satelle/skills/** and, for each part
registered in .satelle/repos.toml, .satelle/repos/<part>/workflows/*.toml and
.satelle/repos/<part>/skills/** (directories under .satelle/repos/ that
repos.toml does not register are ignored; testdata directories are skipped).
Each command name in a *.sh script, and in a fenced sh, bash or shell block of
a Markdown or workflow file, becomes a command(<bin>) allow rule; a command
called by path or through a variable is not named. For each registered part
.satelle/repos.local.toml maps to a checkout, read_file(<path>/**) and
write_file(<path>/**) are allowed. Deny rules are kept from
.satelle/agy-permissions.json and registered parts' copies, and an allow rule
equal to a deny rule is dropped. Allow rules already in those files are not
carried over. No unsandboxed(...) rule and no hooks key is ever proposed.
stdout is the proposal, {"allow":[...],"deny":[...]} with both lists sorted;
stderr names where each rule came from, one "<rule> <- <source>" line each.
No file is written: save stdout as .satelle/agy-permissions.json and commit it
through normal story review.
assess claude` + claudeAssessHelp + `
pi, grok and cursor are unavailable for assess.`,
		Args:      cobra.ExactArgs(1),
		ValidArgs: hook.Harnesses,
		RunE: func(cmd *cobra.Command, args []string) error {
			harness := args[0]
			if err := hook.AssessAvailable(harness); err != nil {
				return err
			}
			r, err := findRepo("")
			if err != nil {
				return err
			}
			src, err := hook.AutoModeSourceOf(harness)
			if err != nil {
				return err
			}
			in, err := assessInput(r, src, workFiles{r.DataDir})
			if err != nil {
				return err
			}
			a, err := hook.AssessAutoMode(harness, in)
			if err != nil {
				return fmt.Errorf("agents auto-mode assess: %w", err)
			}
			if _, err := cmd.OutOrStdout().Write(a.Body); err != nil {
				return err
			}
			for _, p := range a.Provenance {
				if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "%s <- %s\n", p.Rule, p.Source); err != nil {
					return err
				}
			}
			return nil
		},
	})
	cmd.AddCommand(autoMode)
	return cmd
}

func autoModeRel(src hook.AutoModeSource) string { return config.DefaultDataDir + "/" + src.File }

func parseAutoModeCopies(harness string, rules *hook.AutoModeRules, parts []kernel.PartCopy) error {
	for _, p := range parts {
		pr, err := hook.ParseAutoMode(harness, p.Body)
		if err != nil {
			return fmt.Errorf("%s: %w", p.Rel, err)
		}
		rules.Merge(pr)
	}
	return nil
}

func workingAutoMode(r repo, harness string) (hook.AutoModeRules, error) {
	src, err := hook.AutoModeSourceOf(harness)
	if err != nil {
		return hook.AutoModeRules{}, err
	}
	rel := autoModeRel(src)
	body, err := readRegularFile(filepath.Join(r.DataDir, src.File), rel, src.Missing)
	if err != nil {
		return hook.AutoModeRules{}, err
	}
	copies := []kernel.PartCopy{{Rel: rel, Body: body}}
	if src.Parts {
		parts, err := kernel.PartFiles(r.DataDir, src.File)
		if err != nil {
			return hook.AutoModeRules{}, err
		}
		copies = append(copies, parts...)
	}
	var rules hook.AutoModeRules
	return rules, parseAutoModeCopies(harness, &rules, copies)
}

func committedAutoMode(r repo, harness string, src hook.AutoModeSource, ref string) (rules hook.AutoModeRules, body []byte, found bool, err error) {
	rel := autoModeRel(src)
	body, found, err = kernel.CommittedFile(r.Tree, ref, rel)
	if err != nil || !found {
		return rules, nil, false, err
	}
	copies := []kernel.PartCopy{{Rel: rel, Body: body}}
	if src.Parts {
		parts, err := kernel.CommittedPartFiles(r.Tree, ref, src.File)
		if err != nil {
			return rules, nil, false, err
		}
		copies = append(copies, parts...)
	}
	return rules, body, true, parseAutoModeCopies(harness, &rules, copies)
}

func readRegularFile(path, rel, missing string) ([]byte, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%s is missing; %s", rel, missing)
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
		path, changed, err := hook.Install(tree, h, stale, protectedReads())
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
		path, changed, err := hook.Pending(r.Tree, h, stale, protectedReads())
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
		if _, changed, err := hook.Refresh(r.Tree, h, stale, protectedReads()); err != nil {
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
	for _, h := range harnesses {
		failed += refreshHarnessAutoMode(out, h, repos)
	}
	return failed
}

func refreshHarnessAutoMode(out io.Writer, harness string, repos []repo) (failed int) {
	src, err := hook.AutoModeSourceOf(harness)
	if err != nil {
		fmt.Fprintf(out, "%v\n", err)
		return 1
	}
	ref := "refs/remotes/" + kernel.DefaultBaseBranch
	rel := autoModeRel(src)
	var rules, derived hook.AutoModeRules
	projects := 0
	for _, r := range repos {
		if len(kernel.LegacyMarkers(r.DataDir)) > 0 {
			continue
		}
		var pr, dr hook.AutoModeRules
		var body []byte
		var found bool
		if src.Derive {
			pr, dr, body, found, err = committedAssessment(r, harness, src, ref)
		} else {
			pr, body, found, err = committedAutoMode(r, harness, src, ref)
		}
		if err != nil {
			fmt.Fprintf(out, "%s: %s auto-mode input not read from %s: %v\n", r.Tree, harness, ref, err)
			failed++
			continue
		}
		if !found {
			continue
		}
		projects++
		rules.Merge(pr)
		derived.Merge(dr)
		if work, err := readRegularFile(filepath.Join(r.DataDir, src.File), rel, src.Missing); err != nil || !bytes.Equal(work, body) {
			fmt.Fprintf(out, "note: %s differs from its copy on %s; the committed lines were applied\n", filepath.Join(r.Tree, filepath.FromSlash(rel)), ref)
		}
	}
	if failed > 0 {
		fmt.Fprintf(out, "%s auto-mode guidance: not refreshed; %d project(s) unread\n", harness, failed)
		return failed
	}
	rules.Merge(derived)
	if rules.Empty() {
		return 0
	}
	return installAutoMode(out, harness, rules, projects)
}

func installAutoMode(out io.Writer, harness string, rules hook.AutoModeRules, projects int) (failed int) {
	res, err := hook.InstallAutoMode(harness, rules)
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
	fmt.Fprintf(out, "refreshed %s auto-mode guidance: %s (%d entries from %d project(s))\n", harness, res.Path, rules.Count(), projects)
	for _, l := range res.Added {
		fmt.Fprintf(out, "  + %s\n", strconv.Quote(l))
	}
	for _, l := range res.Removed {
		fmt.Fprintf(out, "  - %s\n", strconv.Quote(l))
	}
	return 0
}

func protectedReads() []string { return []string{config.AnswerKeyPath(config.GlobalDir())} }
