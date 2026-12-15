package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
)

func doctorCmd() *cobra.Command {
	var asJSON, resolve, noProbe bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Report what is wrong here, each with the command that fixes it; --resolve fixes what it can prove",
		Long: `doctor reports what is wrong with this repo and this machine's satelle, each
issue with the command that fixes it. Without --resolve it changes nothing: no
file, ledger, runtime or git state is written, and it never contacts the
ledger store, except one runtime-cache clear: when a judge with an active quota
or capacity skip in this repo's runtime judge-quota.json answers the agents
probe, doctor removes that entry and notes that it did. Its agents check starts each agent binding a workflow uses once,
in a temporary directory doctor removes (--no-probe does not).

Its checks:
  config        the configuration is invalid (satelle validate)
  unknown-keys  a key satelle does not read in a lenient .satelle file
                (doctor.toml, ui.toml, init.toml, volatile.toml, harness.toml,
                skills/<name>/pack.toml) or in a known advisory table of
                satelle.toml ([hook], [items], [service], [sync], [ledger]):
                listed with its file, table and value without stopping satelle
                from loading (ask what it is for, then remove it if mistyped or
                keep it if intentional)
  substrate     a satelle command, flag, help topic or [[link]] the repo's
             .satelle skills, principles, tasks, workflows or queues name that
             this binary lacks (satelle validate)
  volatile   a line of a file .satelle/volatile.toml names under paths
             (shipped: the .satelle Markdown) that matches one of its
             volatile patterns (a version string, "currently", a model id),
             unless it matches its dated expression (shipped: a YYYY-MM-DD
             date) or carries the exempt marker; files its exclude globs
             match are not read, nor is a fenced code block in Markdown
             (reword, date or mark it; a file an [[upstream]] entry owns
             names its owner and is fixed there)
  init       files this release ships that the repo lacks (a substrate story
             the user decides to raise: the fix line prints the satelle init
             --print command and the satelle story create command, in the
             category .satelle/init.toml names; a repo that names none is
             told the key and the categories its workflow rules select, and
             given no command)
  agents     each agent binding a workflow uses (a state's performer, a
             gate's judge or [review] panel member, a judge's fallback) must
             resolve on this machine, its command found on PATH and every path
             its command line names existing, and answer a probe: the
             adapter's dispatch with read-only tools, a fixed tiny prompt, a
             temporary directory it removes, no dispatch log and a timeout.
             A binding missing or not answering is an issue naming the states
             and gates that use it (install it, sign it in, or set its command
             in .satelle/agents.local.toml); one that answers is an ok note.
             One that answers with an active quota or capacity skip entry in
             this repo's runtime judge-quota.json has that entry cleared, and a
             cleared note instead of the skip note, so its gates go to it
             again. --no-probe and session start resolve without probing and
             leave judge-quota.json alone, as a failed probe does. Each active
             override in .satelle/agents.local.toml is a note, naming the
             agent and each field as tracked -> effective; the local file not
             covered by an ignore rule, or tracked by git, is an issue (add agents.local.toml to .satelle/.gitignore, or
             git rm --cached it, through the repo's workflow)
  repos      with a .satelle/repos.toml or .satelle/repos.local.toml present
             (none: no finding on registered repositories and no git call
             for them): each registered repository
             with no checkout mapped here, a mapped checkout that does not
             exist (fix: satelle repo provision <name> --session <session>),
             has no origin remote, or whose origin names another
             repository than repos.toml (both URLs named, never with
             credentials, query or fragment); a checkout that holds a path
             .satelle/satelle.toml [repo] provision_exclude lists, other than
             a directory holding only directories (fix: satelle repo
             provision <name> --session <session>); a checkout
             whose default branch (origin/<base>, base from repos.toml,
             default main, as this machine last fetched it) tracks .satelle/,
             since a repository a factory governs carries no .satelle of its
             own (fix: remove it from that branch through a change to that
             repository); a .satelle/ in a checkout's working tree that
             origin/<base> does not track, with or without satelle.toml,
             leftover runtime from before its substrate moved to this control
             repository (fix: rm -r it; doctor removes nothing); a checkout
             with no origin/<base> ref is not checked for .satelle until it
             has one; a checkout that another control
             repository of this machine ([projects] paths) also maps, or that
             is either one's own root, naming both; more repositories than
             .satelle/doctor.toml [repos] max_count; and repos.local.toml not
             covered by an ignore rule or tracked by git. Its git commands
             are a read of each existing checkout's origin URL, one
             read-only git ls-tree of each existing checkout's origin/<base>
             for .satelle and, for an
             item below whose workflow does not resolve and whose last move
             carries no terminal mark, a read-only history query and object
             reads (git rev-list, git ls-tree and git cat-file) for the last
             committed version of its workflow; it never runs a repository's
             fetch command (satelle repo add, satelle repo list).
             Whether or not either file is present, an item not in a terminal
             state (one whose workflow does not resolve counts as terminal
             when its last move carries a terminal mark, or its status is
             terminal in the last committed version of its workflow) that
             targets a repository .satelle/repos.toml does not
             register (satelle repo add <name> --origin <url> --path <dir>, or
             drive it from a control repository that registers it) is an
             issue when it holds a seat or its workflow resolves, and a note
             otherwise, since an item whose workflow does not resolve and that
             holds no seat moves only by a person's close (satelle <kind>
             set with --reason)
  origin-pin each origin pin of this checkout, where it came from (person,
             factory registry, satelle.dev binding) and which governs gated
             moves; registries that disagree and a checkout origin that is
             not the pinned one are issues. An undeclared origin is a note of
             optional information, never an issue. It never writes a pin and
             never contacts an origin
  harness    a harness in use (agents.toml runs it, or the repo has its
             .claude, .cursor, .grok or .pi directory) whose hook file differs
             from satelle's current hooks: absent, holding none, running a
             satelle command this binary lacks, or an older set; one git tracks
             is committed in the repo. Of the others, the calling session's
             unwired harness is an issue and the rest a note, and with the
             caller unknown, nothing wired and nothing in use is the issue; a
             hook file an ignore rule hides from git is a note
             (satelle agents install <harness>)
  context    a harness in use whose session-start context, as the index of
             its [hook] inject files, is over its limit in .satelle/harness.toml:
             the issue names the limit and the index size; a harness in use
             whose context with every file inline is over the limit and whose
             index fits is a note naming the limit and the inline size; a
             harness in use with no limit is a note giving its size as
             unbudgeted. It is what satelle hook context would write for that
             harness and the calling session (raise the limit, or shorten what
             the index carries)
  versions   the installed satelle CLI, the running satelled and the installed
             satelled disagree (satelle service restart, satelle update);
             under an external supervisor ([service] supervisor = "external")
             it checks that satelled answers on /healthz at the [service]
             port, not units
  upgrade    this repo's .satelle is pre-1.0 (satelle upgrade --archive, run
             here); each other registered pre-1.0 project is a note
  projects   a project of this machine (~/.satelle/config.toml [projects])
             whose path no longer exists (satelle project remove <path>)
  herdr      a herdr mod or layout file satelle installed (mods/satelle/main.js,
             mods/satelle/mod.json, layouts/satelle.json, layouts/satelle.svg,
             or a retired satelle board look it still records) under the herdr
             home satelle herdr install writes to, whose sha256 differs from
             the one satelle herdr install recorded for it in
             ~/.satelle/herdr-panel.json: named as changed outside satelle
             (satelle herdr install --force replaces it; --resolve leaves it).
             A file that matches its recorded sha256 is not named, even when
             it is older than this binary's copy (satelle update refreshes
             it); a removed file is not named; with no herdr-panel.json, or
             none for that home, there is no herdr check
  sync       the sync timer is missing or not active, or the last automatic
             sync pass failed; the last pass's pushed, pulled and forked items
             are a note (read from the recorded pass, never the store). The
             timer is the fallback to satelle ledger follow, which owns sync:
             for a project follow is connected for, the note says the last
             timer pass was skipped because follow is connected; under an
             external supervisor it
             checks the age of the project's last automatic sync pass
             (stale after 2 minutes, four sync intervals), not units or timers
  seats      a seat whose session has ended on this machine, on an item in a
             terminal state, or at a worktree of this machine that no longer
             exists (satelle <kind> release <id> --session <session>); a note
             classes every seat as here (this machine, session running),
             elsewhere (another machine), gone or unverified
  moved      an item migrated through the satelle MCP and placed by this
             client, with no gate run and not moved since its latest
             migration (only the moves and gate runs since its latest
             migration count for a migrated item), whose repository's rules
             now select another workflow than the one it is on; the
             issue names that workflow and the state it lands at there
             (satelle <kind> set <id> --reselect <workflow>), and --resolve
             reselects it by the satelle <kind> set --reselect rule: at its
             moved_state when that workflow has it, else its start state.
             Else, an item whose moved_state names no state of its workflow,
             placed at the start state and not moved since; the issue names
             the item, the unknown state and that start state (satelle <kind>
             set <id> --status <state>), and it is left to the owner: only
             the owner knows the right state
  check:<s>  each check skill .satelle/doctor.toml names: exit 0 prints each
             non-empty line as a note and raises no issue; exit 1 prints each
             line as an issue with the check's fix; any other exit reports
             could not check
  open:<n>   each open item a .satelle/doctor.toml [[items]] entry selects

Outside a satelle repo only the machine checks (versions, upgrade, projects,
herdr, sync) run; in a pre-1.0 repo only versions, upgrade, projects, herdr
and the sync timer are checked. In a checkout a control repository maps in its
.satelle/repos.local.toml, doctor runs those machine checks and notes the
control repository to run the rest from (satelle -C <control> doctor). The
session-start hook runs the same checks, except context, which measures that
hook's own output, and runs no agent probe, within ` + doctorHookBudget.String() + ` and prints a short
summary; a check still running then is listed as not checked. doctor exits 0
when it finds nothing and 1 when it finds an issue.

With --json it prints the report as issues, unchecked and notes; each issue
carries check, problem, fix and, where one applies, resolve, plus kind, a
stable lower-case identifier of its diagnostic, and repos, a list of repository
names. Only the repos check fills repos, with this factory's name for the
repository the issue is about: its name in .satelle/repos.toml or, for a part
directory repos.toml does not register, the directory name under
.satelle/repos/. A repository another control repository also onboards is named
once, by this factory's name. Every other issue has an empty repos list.

--resolve fixes what doctor can prove and asks about the rest:
  - a missing satelle.service or sync timer, or a timer not active (on macOS
    a missing or unloaded dev.satelle.satelled or dev.satelle.sync launch
    agent): it runs the satelle service install action; satelled not answering or running
    another build than the installed one: satelle service restart;
  - under an external supervisor ([service] supervisor = "external"):
    it installs and restarts nothing: satelled not answering, a build skew or
    a stale sync is listed with a why: line saying the supervisor runs
    satelled and the sync;
  - a project of this machine whose path no longer exists: it removes it from
    ~/.satelle/config.toml [projects], without asking;
  - a seat bound on this machine whose session's process has exited, or a
    seat on an item in a terminal state wherever its session ran: it
    releases it, without asking;
  - every other orphaned seat: it shows the evidence and asks on the
    controlling terminal, release or keep (keep is the default); with no
    terminal it lists it, saying there was no terminal to ask at;
  - a file this release ships that the repo lacks: it lists it with the
    command that raises the story for it, the user's decision, and opens no
    item for it;
  - an agent binding missing on this machine or not answering its probe: it
    lists it, since installing or signing in an agent is done by hand;
  - a migrated item whose repository's rules now select another workflow: it
    reselects it, as satelle <kind> set --reselect does, landing at its
    moved_state when that workflow has it, else its start state, and reports
    how many it moved; an item a gate has judged or that has moved since its
    latest migration is left untouched; only the moves and gate runs since its
    latest migration count for a migrated item;
  - a migrated item whose moved_state named no state of its workflow and
    whose rules select no other workflow: it lists it with its fix and never
    acts on it, since only the owner knows the state the migration meant and
    it is left to the owner;
  - config, substrate, volatile, agents and .satelle/doctor.toml check findings: it
    opens one item listing them all, for the agent to fix in one change
    through the item's workflow (the kind and tag .satelle/doctor.toml
    [resolve] names, which satelle init writes; with either unset it lists
    the findings and names the key to set), and opens no second one while
    that is open. With an invalid configuration no item can be recorded: it
    lists them, satelle validate first.
It never edits or commits files, and the only git commands doctor runs, with
or without --resolve, are read-only queries: the repo's top level, and
git check-ignore for the harness and agents checks, and git ls-files for the
agents check, git ls-tree of each registered target checkout's origin/<base>
for its .satelle path for the repos check, and, for an item whose workflow
does not resolve, git rev-list, git ls-tree and git cat-file; it never
fetches and makes no git write. Everything else is listed with its
fix, and each issue left with a why: line saying why it was left. Plain
doctor's "acts on N" line counts what --resolve would act on from this
terminal: the seats it would ask about only when a terminal is attached, and
no ledger action under an invalid configuration. --resolve exits 0 when
nothing is left and no action failed, else 1.

The sync timer's pass (satelle-sync.timer) makes the fixes that need no
answer in every project on its own, with no doctor run: it releases a seat
whose session has ended on this machine or whose item is in a terminal state,
only where the ledger store is local or the item was proven in sync with the
store that pass (otherwise it leaves the seat, recording why); in a project
satelle ledger follow is connected for, the timer is the fallback that makes
no store call, and the proof is follow's last good pass with no local write
after it. It restarts
satelled when it runs another build than the installed one. It never restarts
a satelled that is not answering and never installs or updates satelle. Each
fix it makes is one line of satelle logs --doctor; session start then lists a
seat release or build-skew restart only when the timer's last pass left it.
satelle doctor itself lists every issue.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			in, err := loadDoctorInput("")
			if err != nil {
				return err
			}
			in.noProbe = noProbe
			if resolve {
				rep := resolveDoctor(cmd.Context(), in)
				if asJSON {
					b, err := json.MarshalIndent(rep, "", "  ")
					if err != nil {
						return err
					}
					fmt.Fprintln(out, string(b))
				} else {
					printResolve(out, rep)
				}
				if len(rep.Left) > 0 || rep.failed() {
					return &exitError{code: ExitError, msg: fmt.Sprintf("%d issue(s) left", len(rep.Left)), quiet: true}
				}
				return nil
			}
			rep := runDoctor(cmd.Context(), in)
			if asJSON {
				b, err := json.MarshalIndent(rep, "", "  ")
				if err != nil {
					return err
				}
				fmt.Fprintln(out, string(b))
			} else {
				for _, is := range rep.Issues {
					fmt.Fprintf(out, "%s: %s\n  fix: %s\n", is.Check, is.Problem, is.Fix)
				}
				for _, n := range rep.Notes {
					fmt.Fprintf(out, "note: %s\n", n)
				}
				for _, u := range rep.Unchecked {
					fmt.Fprintf(out, "not checked: %s\n", u)
				}
				if len(rep.Issues) == 0 {
					fmt.Fprintln(out, "no issues")
				} else {
					fmt.Fprintf(out, "%d issue(s)\n", len(rep.Issues))
				}
				if n := resolvable(in, rep.Issues, terminalAttached()); n > 0 {
					fmt.Fprintf(out, "satelle doctor --resolve acts on %d of them\n", n)
				}
			}
			if len(rep.Issues) > 0 {
				return &exitError{code: ExitError, msg: fmt.Sprintf("%d issue(s)", len(rep.Issues)), quiet: true}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the report as JSON")
	cmd.Flags().BoolVar(&noProbe, "no-probe", false, "check each used binding resolves without starting it")
	cmd.Flags().BoolVar(&resolve, "resolve", false, "fix what doctor can prove, ask about orphaned seats, open one item for the substrate findings")
	return cmd
}

func resolvable(in *doctorInput, issues []doctorIssue, tty bool) int {
	broken := configBroken(in, issues)
	n := 0
	for _, is := range issues {
		switch is.Resolve {
		case resolveInstallService, resolveRestartService, resolveRemoveProject:
			n++
		case resolveFixItem:
			if !broken && len(resolveUnset(in)) == 0 {
				n++
			}
		case resolveReleaseSeat, resolveReselect:
			if !broken {
				n++
			}
		case resolveAsk:
			if !broken && tty {
				n++
			}
		}
	}
	return n
}
