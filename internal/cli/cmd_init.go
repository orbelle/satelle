package cli

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/cache"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/substrate"
	"github.com/bobmcallan/satelle/internal/syncstate"
	"github.com/bobmcallan/satelle/internal/workflow"
)

func initCmd() *cobra.Command {
	var hooks []string
	var print string
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create .satelle/ here, or list what a configured repo lacks; --print gives a shipped file",
		Long: `In a directory with no .satelle/satelle.toml, init writes the starter
configuration into ./.satelle (satelle.toml, agents.toml, init.toml and
workflows/default.toml: backlog → done through the satelle-tidy-check check
gate, shipped in skills/satelle-tidy-check/, which removes the linked worktrees
of finished items) and validates the result.
The configuration is yours to edit and replace. When it writes volatile.toml it
says so, and how many lines the volatile check then flags.

In a repo that already has a satelle.toml, init writes nothing under .satelle/.
It lists the files this release ships that the repo lacks and prints the
satelle story create command that raises a story for them, in the category
.satelle/init.toml names: adding them changes the substrate, and raising that
story is the user's decision. Where the repo names no category it prints no
command and says which key must name it and which categories the repo's
workflow rules select. removed in .satelle/init.toml records a shipped file the
repo removed on purpose; init and doctor then do not report it.

--print <path> prints one file this release ships, exactly, and nothing else,
for that story's session to write; it writes nothing and needs no repo.

--hooks installs harness hook files as well (claude when given bare; or name
them: --hooks claude,pi,grok, the same as --hooks=claude,pi,grok). Without it no
harness file is touched; see
'satelle agents install'. init ends by naming each harness it left unwired and
the command that wires one.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("hooks") {
				return cobra.NoArgs(cmd, args)
			}
			_, err := initHarnesses(hooks, true, args)
			return err
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			harnesses, err := initHarnesses(hooks, cmd.Flags().Changed("hooks"), args)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("print") {
				return printShipped(cmd, print)
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			dataDir := filepath.Join(cwd, config.DefaultDataDir)
			if config.IsGlobalDir(dataDir) {
				return fmt.Errorf("%s is satelle's machine-wide home, not a repo", dataDir)
			}
			out := cmd.OutOrStdout()
			if kernel.Configured(dataDir) {
				if err := reportConfigured(out, dataDir); err != nil {
					return err
				}
			} else if err := firstInit(out, dataDir); err != nil {
				return err
			}
			if err := installHooks(out, cwd, harnesses, staleHook(substrateTree(NewRootCmd()))); err != nil {
				return err
			}
			r, err := findRepo("")
			if errors.Is(err, config.ErrNodeHint) {
				return err
			}
			if err == nil {
				var unwired []string
				for _, w := range hook.WiringOf(r.Tree) {
					if !w.Wired() {
						unwired = append(unwired, w.Harness)
					}
				}
				if len(unwired) > 0 {
					fmt.Fprintf(out, "harness hooks not installed: %s\n", strings.Join(unwired, ", "))
					fmt.Fprintf(out, "  %s   # gives that harness's sessions satelle's context and the edit gate; commit the file it writes\n", wireFix("<harness>"))
				}
			}
			return nil
		},
	}
	cmd.Flags().StringSliceVar(&hooks, "hooks", nil, "install harness hooks ("+strings.Join(hook.Harnesses, ", ")+")")
	cmd.Flags().Lookup("hooks").NoOptDefVal = hooksBare
	cmd.Flags().StringVar(&print, "print", "", "print one file this release ships (.satelle/<file>) and write nothing")
	return cmd
}

const hooksBare = "default"

func initHarnesses(flag []string, changed bool, args []string) ([]string, error) {
	if len(args) == 0 {
		harnesses := []string{}
		if !changed {
			return harnesses, nil
		}
		for _, h := range flag {
			if h == hooksBare {
				h = hook.Claude
			}
			harnesses = append(harnesses, h)
		}
		return harnesses, nil
	}
	bare := changed && slices.Equal(flag, []string{hooksBare})
	if bare && len(args) == 1 {
		return strings.Split(args[0], ","), nil
	}
	word := args[0]
	if bare {
		word = args[1]
	}
	return nil, fmt.Errorf("unexpected argument %q for satelle init: name the harnesses after a bare --hooks as one comma-separated word, for example --hooks claude,pi", word)
}

func printShipped(cmd *cobra.Command, path string) error {
	if cmd.Flags().Changed("hooks") {
		return errors.New("--print prints one shipped file and installs nothing")
	}
	rel := strings.TrimPrefix(filepath.ToSlash(path), config.DefaultDataDir+"/")
	b, err := kernel.Shipped(rel)
	if err != nil {
		return fmt.Errorf("%s is not a file this release ships; satelle init lists the ones this repo lacks", path)
	}
	_, err = cmd.OutOrStdout().Write(b)
	return err
}

func reportConfigured(out io.Writer, dataDir string) error {
	plan, err := kernel.InitPlan(dataDir)
	if err != nil {
		return err
	}
	valid := kernel.Validate(dataDir)
	if len(plan) == 0 {
		if len(valid) > 0 {
			return problemsError(dataDir, errors.Join(valid...))
		}
		fmt.Fprintf(out, "%s: nothing to add (configuration valid)\n", dataDir)
		return nil
	}
	pol := kernel.InitPolicy(dataDir)
	fmt.Fprintf(out, "satelle init: nothing written under %s/\n", config.DefaultDataDir)
	fmt.Fprintf(out, "%s lacks %d file(s) this release ships:\n", dataDir, len(plan))
	for _, rel := range plan {
		fmt.Fprintf(out, "  %s/%s\n", config.DefaultDataDir, rel)
	}
	fmt.Fprintln(out, "adding them changes the substrate, which is a substrate story, and raising one is the user's decision:")
	if pol.CategorySet() {
		fmt.Fprintf(out, "  %s\n", substrateStoryCommand(pol.Category, plan))
	} else {
		fmt.Fprintf(out, "%s\n  %s\n", categoryUnsetProblem(len(plan)), categoryUnsetFix(ruleCategories(dataDir)))
	}
	fmt.Fprintln(out, "that story's session writes each file itself, from the content this prints:")
	fmt.Fprintf(out, "  satelle init --print %s/<file> --session <session>\n", config.DefaultDataDir)
	if len(valid) > 0 {
		return problemsError(dataDir, errors.Join(valid...))
	}
	return nil
}

func firstInit(out io.Writer, dataDir string) error {
	plan, _ := kernel.InitPlan(dataDir)
	addsVolatile := slices.Contains(plan, kernel.VolatileFile)
	if err := kernel.Init(dataDir); err != nil {
		return problemsError(dataDir, err)
	}
	fmt.Fprintf(out, "initialised %s (configuration valid)\n", dataDir)
	if addsVolatile {
		rel := filepath.Join(config.DefaultDataDir, kernel.VolatileFile)
		if found, err := volatileFindings(dataDir); err != nil {
			fmt.Fprintf(out, "volatile check enabled: wrote %s; could not count the lines it flags: %v\n", rel, err)
		} else {
			lines := map[string]bool{}
			for _, f := range found {
				lines[fmt.Sprintf("%s:%d", f.File, f.Line)] = true
			}
			fmt.Fprintf(out, "volatile check enabled: wrote %s, which flags %d line(s) here; satelle validate lists them, and the file holds the patterns\n", rel, len(lines))
		}
	}
	return nil
}

func problemsError(dataDir string, err error) error {
	return fmt.Errorf("configuration in %s is invalid:\n%w", dataDir, err)
}

func volatileFindings(dataDir string) ([]substrate.Finding, error) {
	cfg, _ := kernel.LoadConfig(dataDir)
	if cfg == nil || len(cfg.Volatile.Problems()) > 0 {
		return []substrate.Finding{}, nil
	}
	found, err := cfg.VolatileFindings()
	if err != nil || found == nil {
		return []substrate.Finding{}, err
	}
	return found, nil
}

func ledgerWarnings(r repo, configValid bool) ([]kernel.TagWarning, []kernel.QueueWarning, error) {
	if !configValid {
		return []kernel.TagWarning{}, []kernel.QueueWarning{}, nil
	}
	k, err := r.openWith("satelle validate")
	if err != nil {
		return []kernel.TagWarning{}, []kernel.QueueWarning{}, err
	}
	defer k.Close()
	items, err := k.List(cache.Query{})
	if err != nil {
		return []kernel.TagWarning{}, []kernel.QueueWarning{}, err
	}
	queues, err := k.QueueWarnings()
	if err != nil {
		return kernel.TagWarnings(items), []kernel.QueueWarning{}, err
	}
	return kernel.TagWarnings(items), queues, nil
}

func unknownKeyFindings(dataDir string) []workflow.UnknownKey {
	cfg, _ := kernel.LoadConfig(dataDir)
	if cfg == nil || len(cfg.UnknownKeys) == 0 {
		return []workflow.UnknownKey{}
	}
	return cfg.UnknownKeys
}

func partFindings(dataDir string) ([]kernel.PartWarning, map[string][]string, []kernel.PartCheckRead) {
	cfg, _ := kernel.LoadConfig(dataDir)
	if cfg == nil {
		return nil, nil, nil
	}
	var problems map[string][]string
	for x, ps := range cfg.Unresolved() {
		if problems == nil {
			problems = map[string][]string{}
		}
		for _, e := range ps {
			problems[x] = append(problems[x], e.Error())
		}
	}
	return cfg.PartWarnings, problems, cfg.PartCheckReads()
}

func skillWarnings(dataDir string, configValid bool) []kernel.SkillWarning {
	if !configValid {
		return []kernel.SkillWarning{}
	}
	cfg, err := kernel.LoadConfig(dataDir)
	if err != nil || cfg == nil {
		return []kernel.SkillWarning{}
	}
	return cfg.SkillWarnings()
}

func validateCmd() *cobra.Command {
	var asJSON *bool
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Validate this repo's .satelle configuration and its substrate",
		Long: `validate checks this repo's .satelle configuration (the problems that stop
the kernel opening) and its substrate against this binary: every satelle
command, flag and help topic its skills, principles, tasks, workflows and
queues name in code, and every [[link]], must exist. So must every command a
principle or skill keys itself to with a commands line in its frontmatter
(commands: story create, story seat). A substrate finding is
printed as <file>:<line>: <kind>: <subject> — <why> (listed under the
substrate key with --json) and fails the check, but never stops the kernel opening.

Each remote definition (remotes/<id>/remote.toml) is checked against the v1
schema; a finding is a problem, remotes/<id>/remote.toml: <key>: <message>,
that fails the check but never stops the kernel opening.

A tracked satelle.dev workspace setup checklist (.satelle/workspace-setup.md,
which satelle setup check reads) is checked the same way: front matter that does
not parse, an unknown key, or a missing or invalid field is a problem,
workspace-setup.md: front matter: <field>: <message>, that fails the check but
never stops the kernel opening. With no such file nothing is checked.

It also lists each line of the files .satelle/volatile.toml names under
paths (shipped: the .satelle Markdown) that matches one of that file's
volatile patterns (a version string, "currently", a model id), as
<file>:<line>: volatile: <pattern> — <why> (under the volatile key with
--json). A line its dated expression matches (shipped: a YYYY-MM-DD date),
or holding the file's exempt marker, is not listed, no file its exclude globs
match is read, and no line of a fenced code block in Markdown is read. A line in a file an [[upstream]] entry owns
names that owner. Volatile lines are listed without failing the check;
satelle doctor reports each as an issue.
With no volatile.toml, or no pattern in it, none is listed.

When the configuration is valid it also lists each item's tag whose key has
conventional values (satelle help satelle) and whose value is none of them, as
<item>: tag "<tag>": conventional values are <values> (under the tag_warnings
key with --json). These are listed without failing the check.

When the configuration is valid it also lists each queue file
(queues/<name>.toml) whose id, or whose [trigger] task, names an item this
repository's ledger does not hold, as <file>: id <id>: ... or
<file>: trigger task <id>: ... (under the queue_warnings key with --json). A
substrate copied from another repository shows up here. These are listed
without failing the check, since a pinned id can still arrive with the next
ledger pull.

When the configuration is valid it also lists each skill in skills/
(skills/<name>.md or skills/<name>/SKILL.md) that no workflow (a performer
skill, a gate skill, trigger or after), doctor check, [hook] inject entry,
pack.toml (its entry skill and the member skills its skills lists) or request
class [assess] or [review] gate (requests/<name>.toml) names, that satelle
init does not ship, and whose skills/<name>.md or skills/<name>/SKILL.md path
no skill so reached names in its body, as
<file>: skill <name>: ... (under the skill_warnings key with --json). A
README.md in skills/ and subdirectories without SKILL.md are not skills. These
are listed without failing the check.

It also lists each unknown key in a lenient .satelle configuration file
(doctor.toml, ui.toml, init.toml, volatile.toml, harness.toml,
skills/<name>/pack.toml) or in a known advisory table of satelle.toml
([hook], [items], [service], [sync], [ledger]),
as <file>: [<table>] <key> = <value> (or <file>: <key> = <value> at top level),
under the unknown_keys key with --json. These are listed without failing the
check; satelle doctor reports each as an unknown-keys issue. Unknown keys in
workflows/*.toml, queues/*.toml, requests/*.toml, agents.toml,
agents.local.toml, repos.toml, repos.local.toml, in
satelle.toml's [workflows], [gate] or [review] tables, or any unknown top-level
key or table in satelle.toml fail configuration loading.

It also lists each .satelle/repos/<name>/ that repos.toml does not register,
as repos/<name>: not loaded: <why> (under the part_warnings key with --json);
such a directory is never read. A registered repository's part whose
satelle.toml [workflows] rules or workflows/*.toml cannot be read, or name a
skill, agent, queue or workflow it cannot resolve, is listed under that part
(under the part_problems key with --json), and that repository's stories are
refused until it resolves. Neither fails the check; satelle doctor reports
each as a repos issue.

It also lists each entry of this machine's repo map (.satelle/repos.local.toml,
or in a linked worktree the main working tree's shared one) whose name
.satelle/repos.toml does not declare, with its fix (under the repo_warnings
key with --json). Such an entry is not used, and is listed without failing
the check.

It also lists each line of a part check skill's check block (the first fenced sh
or check block of a type: check skill under repos/<name>/skills/) that
reads .satelle/ by a relative path, or through a shell variable as
$root/.satelle/ or ${root}/.satelle/ (any variable but SATELLE_SUBSTRATE_DIR
and SATELLE_PROJECT_DIR, which name the control substrate and the control
repository), naming SATELLE_SUBSTRATE_DIR as the way to read the control
substrate (under the part_check_reads key with --json). A part check runs in
the target repository's worktree, so such a path reads that tree. Only the
literal text of the check block is read: a path built at run time, a word that
starts with none of .satelle/, ./.satelle/ or such a variable, an argument of
echo or printf (message text, not a read), and the scripts the block calls
are not. These are listed without failing the check,
and the repository's stories are not refused.

When the configuration is valid and satelle.toml sets a [substrate] budget
(skill_bytes, principle_bytes, gate_bytes, session_start_bytes), it measures
the substrate as satelle substrate report does and refuses each skill,
principle, gate load or session-start load over its limit that no
[[substrate.exception]] holds, and each one above its exception's recorded
bytes, as <subject>: <kind> is <n> bytes, ... (failing the check, never
stopping the kernel opening). An exception for a subject now within its limit,
whose kind has no budget, or that names nothing measured is listed as
removable without failing the check. Every finding is under the
substrate_budget key with --json. With no budget set nothing is measured.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := findRepo("")
			if err != nil {
				return err
			}
			problems := kernel.Validate(r.DataDir)
			drift, err := substrate.Check(r.DataDir, substrateTree(NewRootCmd()))
			if err != nil {
				return fmt.Errorf("checking the substrate in %s: %w", r.DataDir, err)
			}
			if drift == nil {
				drift = []substrate.Finding{}
			}
			volatile, err := volatileFindings(r.DataDir)
			if err != nil {
				problems = append(problems, fmt.Errorf("%s: %w", substrate.VolatileField, err))
			}
			tagged, unheld, err := ledgerWarnings(r, len(problems) == 0)
			if err != nil {
				problems = append(problems, fmt.Errorf("tag_warnings: %w", err))
			}
			unnamed := skillWarnings(r.DataDir, len(problems) == 0)
			unknown := unknownKeyFindings(r.DataDir)
			partWarns, partProblems, checkReads := partFindings(r.DataDir)
			var repoWarns []string
			if reg, err := reporeg.Load(r.DataDir); err == nil {
				repoWarns = undeclaredRepoNotes(r.DataDir, reg)
			}
			problems = append(problems, kernel.RemoteDefinitionProblems(r.DataDir)...)
			problems = append(problems, kernel.WorkspaceSetupProblems(r.DataDir)...)
			var budget []kernel.BudgetFinding
			if len(problems) == 0 {
				cfg, err := kernel.LoadConfig(r.DataDir)
				if err == nil {
					budget, err = substrateBudget(r, cfg)
				}
				if err != nil {
					problems = append(problems, fmt.Errorf("substrate_budget: %w", err))
				}
			}
			overBudget := refusedBudget(budget)
			valid := len(problems) == 0 && len(drift) == 0 && len(overBudget) == 0
			if *asJSON {
				msgs := []string{}
				for _, p := range problems {
					msgs = append(msgs, p.Error())
				}
				doc := map[string]any{"root": r.DataDir, "valid": valid, "problems": msgs, substrate.Field: drift,
					substrate.VolatileField: volatile, "tag_warnings": tagged, "queue_warnings": unheld, "skill_warnings": unnamed, "unknown_keys": unknown}
				if len(partWarns) > 0 {
					lines := make([]string, len(partWarns))
					for i, w := range partWarns {
						lines[i] = w.String()
					}
					doc["part_warnings"] = lines
				}
				if len(partProblems) > 0 {
					doc["part_problems"] = partProblems
				}
				if len(repoWarns) > 0 {
					doc["repo_warnings"] = repoWarns
				}
				if len(checkReads) > 0 {
					doc["part_check_reads"] = checkReads
				}
				if len(budget) > 0 {
					doc["substrate_budget"] = budget
				}
				if err := writeJSON(cmd.OutOrStdout(), doc); err != nil {
					return err
				}
			} else {
				if valid {
					fmt.Fprintf(cmd.OutOrStdout(), "%s: configuration valid\n", r.DataDir)
				}
				if len(unknown) > 0 {
					fmt.Fprintf(cmd.OutOrStdout(), "unknown keys in %s (%d):\n", r.DataDir, len(unknown))
					for _, u := range unknown {
						fmt.Fprintln(cmd.OutOrStdout(), u.String())
					}
				}
				if len(repoWarns) > 0 {
					fmt.Fprintf(cmd.OutOrStdout(), "repo map names this checkout's repos.toml does not declare in %s (%d):\n", r.DataDir, len(repoWarns))
					for _, w := range repoWarns {
						fmt.Fprintln(cmd.OutOrStdout(), w)
					}
				}
				printPartFindings(cmd.OutOrStdout(), r.DataDir, partWarns, partProblems, checkReads)
				if len(volatile) > 0 {
					fmt.Fprintf(cmd.OutOrStdout(), "volatile literals in %s (%d):\n", r.DataDir, len(volatile))
					for _, f := range volatile {
						fmt.Fprintln(cmd.OutOrStdout(), f.String())
					}
				}
				if len(tagged) > 0 {
					fmt.Fprintf(cmd.OutOrStdout(), "tags outside their conventional values in %s (%d):\n", r.DataDir, len(tagged))
					for _, w := range tagged {
						fmt.Fprintln(cmd.OutOrStdout(), w.String())
					}
				}
				if len(unheld) > 0 {
					fmt.Fprintf(cmd.OutOrStdout(), "queue ids this repository's ledger does not hold in %s (%d):\n", r.DataDir, len(unheld))
					for _, w := range unheld {
						fmt.Fprintln(cmd.OutOrStdout(), w.String())
					}
				}
				if len(unnamed) > 0 {
					fmt.Fprintf(cmd.OutOrStdout(), "skills nothing names in %s (%d):\n", r.DataDir, len(unnamed))
					for _, w := range unnamed {
						fmt.Fprintln(cmd.OutOrStdout(), w.String())
					}
				}
				var removable []string
				for _, f := range budget {
					if f.Verdict == kernel.BudgetRemovable {
						removable = append(removable, f.String())
					}
				}
				if len(removable) > 0 {
					fmt.Fprintf(cmd.OutOrStdout(), "substrate exceptions that can be removed in %s (%d):\n", r.DataDir, len(removable))
					for _, l := range removable {
						fmt.Fprintln(cmd.OutOrStdout(), l)
					}
				}
			}
			if valid {
				return nil
			}
			var errs []error
			if len(problems) > 0 {
				errs = append(errs, problemsError(r.DataDir, errors.Join(problems...)))
			}
			if len(drift) > 0 {
				lines := make([]string, len(drift))
				for i, f := range drift {
					lines[i] = f.String()
				}
				errs = append(errs, fmt.Errorf("substrate in %s names what this binary lacks:\n%s", r.DataDir, strings.Join(lines, "\n")))
			}
			if len(overBudget) > 0 {
				lines := make([]string, len(overBudget))
				for i, f := range overBudget {
					lines[i] = f.String()
				}
				errs = append(errs, fmt.Errorf("substrate in %s is over its budgets:\n%s", r.DataDir, strings.Join(lines, "\n")))
			}
			return errors.Join(errs...)
		},
	}
	asJSON = jsonFlag(cmd)
	return cmd
}

type statusReport struct {
	Control   string           `json:"control"`
	Root      string           `json:"root"`
	Tree      string           `json:"tree"`
	Target    string           `json:"target"`
	Runtime   string           `json:"runtime"`
	Workflows []string         `json:"workflows"`
	Harnesses []hook.Wiring    `json:"harnesses"`
	Items     map[string]int   `json:"items"`
	Session   string           `json:"session,omitempty"`
	Seats     []seatView       `json:"seats,omitempty"`
	Seed      *seedFailure     `json:"seed_failure,omitempty"`
	NotAdded  *projectNotAdded `json:"project_not_added,omitempty"`
	Sync      *syncView        `json:"sync,omitempty"`
}

type syncView struct {
	Store       string           `json:"store,omitempty"`
	LastSuccess time.Time        `json:"last_success,omitzero"`
	LastFailure time.Time        `json:"last_failure,omitzero"`
	Reason      string           `json:"reason,omitempty"`
	Failures    int              `json:"failures,omitempty"`
	Backoff     *syncBackoffView `json:"backoff,omitempty"`
}

type syncBackoffView struct {
	Server string    `json:"server"`
	Since  time.Time `json:"since"`
	Until  time.Time `json:"until"`
}

func syncViewOf(k *kernel.Kernel, r repo, st syncstate.State, ok bool) *syncView {
	var backoff *syncBackoffView
	if b, bound := followTarget(r, k); bound {
		if rec, found := followBackoff(b); found {
			backoff = &syncBackoffView{Server: b.Server, Since: rec.Since, Until: rec.Until}
		}
	}
	if !replicates(st, ok) && backoff == nil && st.SyncUpgrade == "" {
		return nil
	}
	v := &syncView{Store: st.SyncStore, LastSuccess: st.SyncLastSuccess, LastFailure: st.SyncLastFailure, Reason: st.SyncReason, Failures: st.SyncPasses, Backoff: backoff}
	if st.SyncUpgrade != "" {
		v.Reason = "satelle.dev asks for a newer satelle: " + st.SyncUpgrade
	}
	return v
}

func (v *syncView) line() string {
	s := "never synced"
	if !v.LastSuccess.IsZero() {
		s = "last synced " + v.LastSuccess.Local().Format(time.RFC3339)
	}
	if v.Store != "" {
		s += " with " + v.Store
	}
	if v.Reason != "" {
		s += "; failing: " + v.Reason
	}
	if v.Backoff != nil {
		s += "; follow backing off until " + v.Backoff.Until.Local().Format(time.RFC3339)
	}
	return s
}

type projectNotAdded struct {
	Slug    string `json:"slug"`
	Project string `json:"project"`
	Fix     string `json:"fix"`
}

func notAddedOf(r repo) *projectNotAdded {
	b, ok, err := loadBinding(r)
	if err != nil || !ok {
		return nil
	}
	added, err := addedKeys()
	if err != nil || added[config.RepoKey(uiRepoRoot(r))] {
		return nil
	}
	slug := b.Slug
	if slug == "" {
		slug = b.Project
	}
	return &projectNotAdded{Slug: slug, Project: b.Project, Fix: "satelle project add"}
}

type seedFailure struct {
	FailedAt time.Time `json:"failed_at"`
	Reason   string    `json:"reason"`
	Attempts int       `json:"attempts"`
}

type seatView struct {
	Item       string `json:"item"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Location   string `json:"location"`
	Performing bool   `json:"performing"`
	Edits      string `json:"edits,omitempty"`
}

func statusCmd() *cobra.Command {
	var asJSON *bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show this repo's configuration, item counts and the session's seats",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			session := sessionFromEnv()
			v, err := resolveTarget("", true)
			if err != nil {
				return err
			}
			r := v.control
			open := r.open
			if v.mapped() {
				open = v.open
			}
			k, err := open()
			if err != nil {
				return err
			}
			defer k.Close()
			rep := statusReport{Control: r.control(), Root: r.DataDir, Tree: v.Tree, Target: v.Target, Runtime: r.Runtime, Harnesses: hook.WiringOf(r.Tree), Items: map[string]int{}, Session: session}
			for name := range k.Workflows {
				rep.Workflows = append(rep.Workflows, name)
			}
			sort.Strings(rep.Workflows)
			items, err := k.List(cache.Query{})
			if err != nil {
				return err
			}
			for _, it := range items {
				rep.Items[it.Kind+" "+it.Status]++
			}
			st, stOK, _ := syncstate.Load(config.GlobalDir(), uiRepoRoot(r))
			if st.SnapshotReason != "" {
				rep.Seed = &seedFailure{FailedAt: st.SnapshotLastFailure, Reason: st.SnapshotReason, Attempts: st.SnapshotPasses}
			}
			rep.Sync = syncViewOf(k, r, st, stOK)
			rep.NotAdded = notAddedOf(r)
			if session != "" {
				if rep.Seats, err = seatsOf(k, session); err != nil {
					return err
				}
			}
			if *asJSON {
				return writeJSON(cmd.OutOrStdout(), rep)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "control   %s\nconfig    %s\ntree      %s\ntarget    %s\nruntime   %s\nworkflows %s\n", rep.Control, rep.Root, rep.Tree, rep.Target, rep.Runtime, strings.Join(rep.Workflows, ", "))
			keys := make([]string, 0, len(rep.Items))
			for key := range rep.Items {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			fmt.Fprintln(out, "harness")
			for _, w := range rep.Harnesses {
				line := fmt.Sprintf("  %-8s %-26s %s", w.Harness, w.State, w.File)
				if w.Rule != "" {
					line += " (" + w.Rule + ")"
				}
				fmt.Fprintln(out, line)
			}
			fmt.Fprintln(out, "items")
			for _, key := range keys {
				fmt.Fprintf(out, "  %-30s %d\n", key, rep.Items[key])
			}
			if p := rep.NotAdded; p != nil {
				fmt.Fprintf(out, "project   bound to %s on satelle.dev, but this repo is not one of this machine's projects, so satelled does not show it\n", p.Slug)
				fmt.Fprintf(out, "          %s adds it\n", p.Fix)
			}
			if s := rep.Sync; s != nil {
				fmt.Fprintf(out, "sync      %s\n", s.line())
			}
			if s := rep.Seed; s != nil {
				fmt.Fprintf(out, "satelled  seed failed %s (%d attempt(s)): %s\n", s.FailedAt.Format(time.RFC3339), s.Attempts, s.Reason)
				fmt.Fprintln(out, "          satelle project add re-seeds once the cause is fixed")
			}
			if session != "" {
				fmt.Fprintf(out, "session   %s\n", session)
				printSeats(out, rep.Seats)
			}
			return nil
		},
	}
	asJSON = jsonFlag(cmd)
	return cmd
}

func printPartFindings(w io.Writer, dataDir string, warns []kernel.PartWarning, problems map[string][]string, reads []kernel.PartCheckRead) {
	if len(warns) > 0 {
		fmt.Fprintf(w, "repository parts not loaded in %s (%d):\n", dataDir, len(warns))
		for _, pw := range warns {
			fmt.Fprintln(w, pw.String())
		}
	}
	if len(problems) > 0 {
		fmt.Fprintf(w, "repository parts that do not resolve in %s (%d):\n", dataDir, len(problems))
		for _, x := range slices.Sorted(maps.Keys(problems)) {
			fmt.Fprintf(w, "%s/%s: its stories are refused until it resolves\n", kernel.PartsDir, reporeg.Literal(x))
			for _, e := range problems[x] {
				fmt.Fprintln(w, "  "+e)
			}
		}
	}
	if len(reads) > 0 {
		fmt.Fprintf(w, "part checks that read .satelle/ by a relative path in %s (%d):\n", dataDir, len(reads))
		for _, r := range reads {
			fmt.Fprintln(w, r.String())
		}
	}
}
