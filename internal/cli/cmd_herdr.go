package cli

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/hostapp/herdr"
)

const herdrForceFix = "satelle herdr install --force"

func herdrCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "herdr",
		Short: "Install satelle's stories and approvals panel into herdr-app",
		Long: `herdr installs satelle's stories panel and one herdr look, satelle, into
herdr-app (herdr.dev), the desktop app for terminals and coding agents. The
panel shows the focused folder's stories, every row with its repo and state,
their criteria and their workflow progress from 'satelle story list', 'satelle
story board', 'satelle story get', 'satelle story route' and 'satelle ledger
list', and the requests waiting on a person from 'satelle request list' and
'satelle request get'. Its only writes are 'satelle request answer' and
'satelle request note', run as the signed-in person with SATELLE_SESSION unset,
so satelle's own proof and refusals stand; it writes no attachment and moves
no item itself. herdr may send an answer to satelled's gRPC answer call
instead, falling back to 'satelle request answer' for the requests satelled
refuses as needing it; today the panel runs 'satelle request answer' and
'satelle request note --person', the person's own note, which the class's
review gate does not judge.

The panel shows the focused folder's project while that folder is governed or
mapped (a satelle repo, or a checkout a control repository maps, or a linked
worktree of it), and is empty otherwise: while the focused pane is in a folder
nothing governs or maps, its Stories and Approvals tabs list nothing, its
header names no project, and one line says the folder is not a satelle
project. It hides only in a space that has not shown a project yet.

The Approvals tab sits beside Stories. It lists one row per request laid out
like a story row: the question (or the story title when there is none) with a
status badge and the request id (req_<hex>), which copies on click, on the
right; below it chips for the story id, which copies on click, the class and
the state the story was in, then raised by and the request's age, asked by,
the opening origin's role or harness, a recommended chip when the request
recommends an option, and waits on with the addressee. A field the record does
not carry shows nothing. A row expands on a click, space or right to its card under it, every
part a row at one left edge: the question on its own row, the request's
reasoning in plain words, then each option as its own block divided from the
next: a header row with its name (Option A for id a), a recommended marker on
the recommended option and its select; its label on the next row; and a Cost
row when it has a cost; reject all last in the same form on a request with
options; then technical details folded, its notes and a note box. Colours
from herdr's theme: reject all and its select in a muted red, the recommended
option's select in a muted green, and the other selects in the default colour.
Left or a second click closes it, and one row is open at a time. A
request whose body has no options key shows its question, reasoning and folded
details, an ack button and reject all, and the body's top-level link as Open
in browser for an http or https link (any other link shown as text that copies
on click); ack runs 'satelle request answer <id> --option ack' as the person
once they have performed it. A body with a string command field shows the
command on its own row with a copy command button that copies exactly that
text. A body that is not JSON keeps the answer contract unchanged (a non-JSON
body still takes only ack or reject): a markdown body with an Options list of
"id: label (cost: ...)" lines shows in the decision card layout with
display-only option blocks, its question, or else its first line, as the row's
question; any other non-JSON body shows as plain muted text; an open non-JSON
request keeps ack and reject all, and a settled one shows neither.

The header shows the title Approvals, a count badge, two toggles kept per
space, waiting on you (N) and everyone (M) with their counts, an active or all
switch beside them, active by default and kept per space, and refreshed
HH:MM:SS with how long the read took. Waiting on
you (the default) reads the requests addressed to you ('satelle request list
--mine') and everyone reads every request ('satelle request list'); under
active each lists open requests only, and under all each adds its answered,
actioned and withdrawn requests as dim settled lines, so everyone shows
settled lines only under all. A settled line shows answered with the option,
by whom and when; an actioned one adds actioned, by whom and when; or
withdrawn, by whom and when. A click, space or right on a settled line expands
it to its card: the question, reasoning, options, details and notes, and the
decision: the option chosen with its label, who answered, when and how (its
proof), and the act result when there is one, or withdrawn, by whom and when.
On an answered request not yet actioned and addressed to you, each option
shows a change button that runs 'satelle request answer' again as the person,
and the card shows the new answer; an actioned request's card shows actioned,
by whom and when, and offers no change. The tab shows N, the count of open
requests waiting on you, and refreshes on r and every 60 seconds. Keys: j/k or
up/down select a row, space or right/left expand and collapse, r refresh, e
toggle between waiting on you and everyone; a footer line lists them.
A filter box above the toggles, kept per space, matches request id, story id,
story title, class and question, and applies under waiting on you and everyone
and under active and all; the header's count badge and the waiting on you and
everyone counts show the filtered numbers, while the tab's own count stays the
unfiltered count of open requests waiting on you.

Selecting an option runs 'satelle request answer' as the person, and the note
box runs 'satelle request note --person'; a banner under the header shows the time and
the outcome line of the last answer or note until the next one, and a refusal
shows on the card, naming the option that was refused, with the request still
open. A request reworded after the tab first read it (its body_version rose) is
marked reworded, on its row and at the top of its card with the old and new
version, asking the person to read it again before choosing; an answer refused
because the request was reworded says so on the card under the new wording,
with the options still enabled for a new choice. The card renders the class's
declared link as Open in browser for an http or https link only (any other
link is shown as text and copied on click) and its shown fields as label:
value lines, and reads the notes from 'satelle request get' when the notes
section is opened. An answered request's settled line reads answered, waiting
on its worker, with the seat's machine and session, and is marked stale when
it was answered more than 30 minutes ago and its item is still in the state it
was in when answered. An actioned request's settled line shows its answer
and actioned by whom and when; it is not waiting on its worker and never
stale.

The files are mods/satelle/main.js, mods/satelle/mod.json, layouts/satelle.json
and layouts/satelle.svg under herdr's home: ~/.config/herdr-app on Linux, macOS
and Windows, or $` + herdr.EnvHome + `. The machine setting herdr.home
('satelle settings set herdr.home <folder>') points satelle elsewhere, over both.

The satelle look is herdr's standard Herdr layout with the stories panel
added: herdr's main layout, with its sidebar, tab bar, pane headers and
Settings > Look options, and one stories panel, resizable, on the right of the
panes.
It holds the story filter, which matches id, title, status and tag (an epic id
included), the active, open or all switch, active by default, and a grouped or
working switch, grouped by default; each is kept per space. Active hides a
story in a terminal state, and a story in its workflow's start state unless its
working list is non-empty; open hides a story in a terminal state; all
shows every story. Active and open also leave out a story whose workflow does
not resolve, which is listed only under all, in the unresolved group. Active
and open run 'satelle story list' (or 'satelle story
board') with --open, all with no filter. The Stories tab reads from one waiting
satelle process at a time: 'satelle story board --json --wait <mark>' with the
same filter, which prints the rows once the project's ledger changes and exits,
and the panel runs it again at once; the footer's satelle version still
refreshes every 20 seconds. The start state is the state
marked start = true and a terminal state one marked terminal = true, the states
'satelle story list --open' leaves out; the working list is the working field
of 'satelle story board --json'. The states come from the workflow files, never
from their names. The mine switch, off by default and kept per space, adds --mine so
the panel lists only the stories with an event written under the signed-in
satelle account's principal, with active, open or all and grouped or working
still applying; it needs a satelle login, and without one the panel shows
satelle's refusal in place of the stories.

The grouped view lists each phase of 'satelle story board', in the order of the
[board] phases list in .satelle/satelle.toml, as a group with the count of its
stories after the filter and the switch, such as plan [2]: a count above zero is
highlighted in the theme accent. The Show Empty toggle, off by default and kept
per space, decides whether the grouped view lists a group with no story: off, a
group shows only when it holds a story after the filter and the switch; on,
every phase shows as a group, a group with no story with its zero count muted.
The Group By Repo toggle, off by default and kept per space, makes
each repository a top-level group with its stories beneath it, in their
phase groups when grouped is on and newest updated first when working is on;
a story with no repo sits under self, the control repository.
'satelle story board' itself still lists every column. A group's stories are
listed under it, newest updated first, and a row whose state is not named as
its phase shows its state, so approved reads under release. Selecting a group
folds or unfolds it; the folded groups are kept per space. A workflow state
names its phase with phase = "<name>" in its workflow file; a story whose state
declares no phase, or a phase not in the list, counts under a last phase named
other. An item whose workflow does not resolve sits in a last column named
unresolved, whatever its status, in place of the column named by its status,
and its row shows its workflow. [board] phases refuses a phase named
unresolved, as it refuses other. With no [board] phases,
there is one phase per state, in workflow order: the start states first, then
the states in the order each workflow declares them, a state shared by several
workflows at its earliest position, and the terminal states last.
The working view lists every story newest updated first with its phase and
state. Child stories sit under their parent.

Selecting a story in the stories panel opens its detail in the panel, over the
list: its title, id, repo, state, description, criteria, workflow progress,
attachment names and its most recent ledger events, from 'satelle story get',
'satelle story route' and 'satelle ledger list'. The detail refreshes when the
list does, on a ledger change. Back returns to the list with its view, folded
groups, filter, switches and scroll position as they were. A click on a story's
id, in a row or in the detail, copies the id, and the id reads copied for a
moment; a click anywhere else on the row opens its detail. There is no copy
button.

'satelle update' (through 'satelle agents refresh') refreshes the look and the
panel where satelle installed them, and never adds them to a machine that did
not install them. Install and refresh remove the retired satelle board, satelle
board top and satelle board bottom looks (layouts/satelle-board.json,
layouts/satelle-board-top.json, layouts/satelle-board-bottom.json and their
.svg previews) when satelle wrote them and they are unchanged, naming each; a
changed one is left and named, and --force removes it. Over the v1.0.228 look,
with its separate block of phase counts across the top, install and refresh
replace layouts/satelle.json with the one-panel look when satelle wrote it and
it is unchanged; a changed one is left and named, and --force replaces it.
Over the earlier satelle look, cloned from herdr's main layout 0.1.16 with its
status row, install and refresh replace layouts/satelle.json when satelle wrote
it and it is unchanged; a changed one is left and named, and --force replaces
it.`,
		Args: cobra.NoArgs,
	}
	var force bool
	install := &cobra.Command{
		Use:   "install",
		Short: "Write satelle's panel and its satelle look into herdr-app's home",
		Long: `install writes satelle's stories panel and its one look, satelle, into
herdr-app's home and names each file it writes. A file changed outside satelle,
or one satelle never wrote under a name it uses, is left and named; --force
replaces it. When the home came from $` + herdr.EnvHome + ` and is not herdr's default,
install records it as the machine setting herdr.home, so a later refresh finds
it without the variable.

The panel shows the focused folder's project while that folder is governed or
mapped (a satelle repo, or a checkout a control repository maps, or a linked
worktree of it), and is empty otherwise: while the focused pane is in a folder
nothing governs or maps, its Stories and Approvals tabs list nothing, its
header names no project, and one line says the folder is not a satelle
project. It hides only in a space that has not shown a project yet.

The panel's Approvals tab, beside Stories, lists one row per request from
'satelle request list', laid out like a story row: the question (or the story
title) with a status badge and the request id on the right, and chips below for
the story id, the class, the state the story was in and the request's other
fields, expanded on demand to its card, one row
open at a time, under a header with waiting on you (N) and everyone (M) and
their counts and an active or all switch beside them, active by default;
everyone shows settled lines only under all; a click, space or right on a
settled line expands it to its card: the question, reasoning, options, details
and notes, and the decision: the option chosen with its label, who answered,
when and how (its proof), and the act result when there is one, or withdrawn,
by whom and when. On an answered request not yet actioned and addressed to
you, each option shows a change button that runs 'satelle request answer'
again as the person, and the card shows the new answer; an actioned request's
card shows actioned, by whom and when, and offers no change. A body that is not
JSON keeps the answer contract unchanged (a non-JSON body still takes only ack
or reject): a markdown body with an Options list of "id: label (cost: ...)"
lines shows in the decision card layout with display-only option blocks, any
other non-JSON body shows as plain muted text, an open non-JSON request keeps
ack and reject all, and a settled one shows neither. The tab shows the count of open requests waiting on you and
refreshes on r and every 60 seconds. Selecting an option runs 'satelle request
answer' as the signed-in person with SATELLE_SESSION unset, and a note runs
'satelle request note --person' the same way.
A request reworded after the tab first read it (its body_version rose) is
marked reworded, on its row and at the top of its card with the old and new
version, asking the person to read it again before choosing; an answer refused
because the request was reworded says so on the card under the new wording,
with the options still enabled for a new choice.
A filter box above the toggles, kept per space, matches request id, story id,
story title, class and question, and applies under waiting on you and everyone
and under active and all; the header's count badge and the waiting on you and
everyone counts show the filtered numbers, while the tab's own count stays the
unfiltered count of open requests waiting on you.

The satelle look is herdr's standard Herdr layout with the stories panel
added: herdr's main layout, with its sidebar, tab bar, pane headers and
Settings > Look options, and one stories panel, resizable, on the right of the
panes.
It holds the story filter (id, title, status and tag, an epic id included), the
active, open or all switch and a grouped or working switch, each kept per space.
Active hides a story in a terminal state, and a story in its workflow's start
state unless its working list is non-empty; open hides a story in a
terminal state; all shows every story. Active and open also leave out a story
whose workflow does not resolve, which is listed only under all, in the
unresolved group. Active and open run 'satelle story list'
(or 'satelle story board') with --open, all with no filter. The Stories tab
reads from one waiting satelle process at a time: 'satelle story board --json
--wait <mark>' with the same filter, which prints the rows once the project's
ledger changes and exits, and the panel runs it again at once; the footer's
satelle version still refreshes every 20 seconds. The start
state is the state marked start = true and a terminal state one marked
terminal = true in the workflow files (terminal states are what 'satelle story
list --open' leaves out); the working list is the working field of 'satelle
story board --json'. The grouped view, the default, lists each phase of 'satelle
story board' as a group with the count of its stories after the filter and the
switch, such as plan [2], a count above zero highlighted in the theme accent,
and its stories under it newest updated first. The Show Empty toggle, off by
default and kept per space, decides whether the grouped view lists a group with
no story: off, a group shows only when it holds a story after the filter and the
switch; on, every phase shows as a group, a group with no story with its zero
count muted.
The Group By Repo toggle, off by default and kept per space, makes
each repository a top-level group with its stories beneath it, in their
phase groups when grouped is on and newest updated first when working is on;
a story with no repo sits under self, the control repository.
'satelle story board' itself still lists every column. In the
grouped view a row whose state is not named as its phase shows its state. A story whose state
declares no phase, or a phase not in the list, counts under a last phase named
other. An item whose workflow does not resolve sits in a last column named
unresolved, whatever its status, in place of the column named by its status,
and its row shows its workflow. [board] phases refuses a phase named
unresolved, as it refuses other. With no [board] phases,
there is one phase per state, in workflow order: the start states first, then
the states in the order each workflow declares them, a state shared by several
workflows at its earliest position, and the terminal states last. Selecting a
group folds or unfolds it, kept per space. The working view lists every story newest
updated first with its phase and state. The mine switch, off by default and kept per space, adds --mine so
the panel lists only the stories with an event written under the signed-in
satelle account's principal, with active, open or all and grouped or working
still applying; it needs a satelle login, and without one the panel shows
satelle's refusal in place of the stories.

Selecting a story opens its detail over the list, and Back returns to the list.
A click on a story's id, in a row or in the detail, copies the id, and the id
reads copied for a moment; a click anywhere else on the row opens its detail.
There is no copy button.

Over the v1.0.228 look, with its separate block of phase counts across the
top, install replaces layouts/satelle.json when satelle wrote it and it is
unchanged; a changed one is left and named, and --force replaces it.

Over the earlier satelle look, cloned from herdr's main layout 0.1.16 with its
status row, install replaces layouts/satelle.json when satelle wrote it and it
is unchanged; a changed one is left and named, and --force replaces it.

install removes the retired satelle board, satelle board top and satelle board
bottom looks (layouts/satelle-board.json, layouts/satelle-board-top.json,
layouts/satelle-board-bottom.json and their .svg previews) when satelle wrote
them and they are unchanged, and names each file it removes; a changed one is
left and named, and --force removes it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			g, err := config.LoadGlobal()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			dir, src := herdr.Home(g.Herdr.Home)
			res, err := herdr.Install(dir, config.GlobalDir(), force)
			if errors.Is(err, herdr.ErrNoHome) {
				return &exitError{code: ExitError, msg: fmt.Sprintf("herdr's home %s does not exist (from %s); start herdr-app once, or point satelle at it with 'satelle settings set herdr.home <folder>'", dir, src)}
			}
			for _, p := range res.Written {
				fmt.Fprintf(out, "wrote %s\n", p)
			}
			for _, p := range res.Current {
				fmt.Fprintf(out, "current %s\n", p)
			}
			for _, p := range res.Removed {
				fmt.Fprintf(out, "removed %s\n", p)
			}
			printHerdrKept(out, res.Kept)
			if err != nil {
				return err
			}
			if src == herdr.SourceEnv && filepath.Clean(dir) != filepath.Clean(herdr.LocalDefault()) {
				g.Herdr.Home = dir
				if err := config.SaveGlobal(g); err != nil {
					return err
				}
				fmt.Fprintf(out, "recorded herdr.home = %q in %s\n", dir, config.GlobalConfigPath())
			}
			return nil
		},
	}
	install.Flags().BoolVar(&force, "force", false, "replace panel files changed outside satelle")
	cmd.AddCommand(install)
	return cmd
}

func printHerdrKept(out io.Writer, kept []herdr.Kept) {
	for _, k := range kept {
		if k.Reason == herdr.ReasonRetired {
			fmt.Fprintf(out, "left %s: %s; '%s' removes it\n", k.Path, k.Reason, herdrForceFix)
			continue
		}
		fmt.Fprintf(out, "left %s: %s; '%s' replaces it\n", k.Path, k.Reason, herdrForceFix)
	}
}

func refreshHerdr(out io.Writer) {
	g, err := config.LoadGlobal()
	if err != nil {
		fmt.Fprintf(out, "herdr panel: not refreshed: %v\n", err)
		return
	}
	dir, _ := herdr.Home(g.Herdr.Home)
	res, err := herdr.Refresh(dir, config.GlobalDir())
	switch {
	case res.NotInstalled:
		return
	case res.HomeGone:
		fmt.Fprintf(out, "herdr panel: %s is gone; not refreshed\n", dir)
		return
	}
	for _, p := range res.Written {
		fmt.Fprintf(out, "refreshed herdr panel: %s\n", p)
	}
	for _, p := range res.Removed {
		fmt.Fprintf(out, "herdr panel: removed %s\n", p)
	}
	printHerdrKept(out, res.Kept)
	if err != nil {
		fmt.Fprintf(out, "herdr panel: not refreshed: %v\n", err)
	}
}

func refreshMachine(out io.Writer) (failed int) {
	failed = refreshAllHooks(out)
	refreshHerdr(out)
	failed += refreshAutoMode(out, hook.Harnesses)
	return failed
}
