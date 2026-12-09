package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/cache"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/reporeg"
)

func boardCmd(kind string) *cobra.Command {
	var asJSON, onlyOpen *bool
	var repoTag, since *string
	var mine func() (string, error)
	cmd := &cobra.Command{
		Use:   "board",
		Short: fmt.Sprintf("List %s items as a board, one column per phase", kind),
		Long: `board lists the items as columns, one per phase. Its phases, in order, are
the groups of the grouped view in the one stories panel of herdr's satelle
look, on the right of the panes. The grouped view, the default, shows each phase
with the count of its stories after the filter and the switch, such as plan [2],
a count above zero highlighted in the theme accent, and its stories under it
newest updated first. The Show Empty toggle, off by default and kept per space,
decides whether the grouped view lists a group with no story: off, a group shows
only when it holds a story after the filter and the switch; on, every phase
shows as a group, a group with no story with its zero count muted.
The Group By Repo toggle, off by default and kept per space, makes
each repository a top-level group with its stories beneath it, in their
phase groups when grouped is on and newest updated first when working is on;
a story with no repo sits under self, the control repository.
'satelle story board' itself still lists every column. A row whose state is not
named as its phase shows its state, so approved reads under release. Selecting
a group folds or unfolds it. The working view lists every story newest updated
first with its phase and state. The stories panel holds the story filter (id,
title, status and tag, an epic id included), the active, open or all switch,
active by default, and the grouped or working switch, each kept per space. Active
hides a story in a terminal state, and a story in its workflow's start state
unless its working list is non-empty; open hides a story in a terminal
state; all shows every story. Active and open also leave out a story whose
workflow does not resolve, which is listed only under all, in the unresolved
group. Active and open run 'satelle story list' (or
'satelle story board') with --open, all with no filter. The Stories tab reads
from one waiting satelle process at a time: 'satelle story board --json --wait
<mark>' with the same filter, which prints the rows once the project's ledger
changes and exits, and the panel runs it again at once; the footer's satelle
version still refreshes every 20 seconds. The start state is
the state marked start = true and a terminal state one marked terminal = true in
the workflow files (--open leaves out the terminal ones; --mine keeps only
items with an event written under the signed-in account's principal, and
--open applies within that set; --repo-tag keeps only items whose repo carries
that tag in .satelle/repos.toml); the working list is
the working field of --json. A story whose workflow does not resolve keeps the
terminal mark its last transition recorded: a transition into a state its
workflow marks terminal = true records terminal on its item.transitioned event,
and the terminal field of --json carries that mark when the workflow no longer
resolves, while --open and the active and open switches leave the story out
whatever the mark; on the board the story sits in the unresolved column. The mine switch, off by default and kept per space, adds --mine so
the panel lists only the stories with an event written under the signed-in
satelle account's principal, with active, open or all and grouped or working
still applying; it needs a satelle login, and without one the panel shows
satelle's refusal in place of the stories. Install and refresh
remove the retired satelle board top and satelle board bottom looks satelle
wrote unchanged.

A workflow state names its phase with phase = "<name>" in its workflow file;
the column order is the [board] phases list in .satelle/satelle.toml. Each
listed phase is a column, in list order, even when empty. An item whose current
state declares no phase, or a phase not in the list, sits in a last column
named other. An item whose workflow does not resolve sits in a last column
named unresolved, whatever its status, in place of the column named by its
status, and its row shows its workflow. [board] phases refuses a phase named
unresolved, as it refuses other. With no [board]
phases at all, there is one column per state, in workflow order: the start
states first, then the states in the order each workflow declares them, a state
shared by several workflows at its earliest position, and the terminal states
last.

Within a column, items are newest first. --json prints
{"columns":[{"name":...,"stories":[...]}]}, each story the row story list --json
prints, which carries start, terminal and park: true when the story is in its
workflow's start state, a terminal state or a park state, and unresolved: true
when its workflow does not resolve. --json also prints "mark", a digest of the
size and modification time of each item file in this runtime's ledger, taken
before the board is read; it is "" when the runtime has no ledger folder.

--wait <mark>, with --json, waits until this runtime's ledger differs from
<mark> (the mark an earlier story board --json printed), then prints the board
once, with its new mark, and exits. It checks the ledger every 500ms, and once
it sees a change it waits for the ledger to hold still for 200ms, for at most 1
second, so a burst of writes prints once. It reads only this runtime's own
ledger and cache, holds nothing open while it waits, and exits with an error if
the process that started it goes. A mark that is no longer current prints at
once. --open, --mine and --repo-tag apply as without --wait. The herdr satelle
panel's Stories tab runs it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			principal, err := mine()
			if err != nil {
				return err
			}
			waiting := cmd.Flags().Changed("wait")
			if waiting && (!*asJSON || *since == "") {
				return fmt.Errorf("--wait needs --json and the mark an earlier story board --json printed")
			}
			v, err := resolveTarget("", true)
			if err != nil {
				return err
			}
			mark := ledgerMark(v.control.Runtime)
			if waiting {
				if mark, err = waitLedger(cmd.Context(), v.control.Runtime, *since); err != nil {
					return err
				}
			}
			k, err := v.openRead()
			if err != nil {
				return err
			}
			defer k.Close()
			items, err := listedItems(k, kind, cache.Query{Principal: principal}, *onlyOpen, *repoTag)
			if err != nil {
				return err
			}
			cols := k.Board(items)
			out := cmd.OutOrStdout()
			if *asJSON {
				type column struct {
					Name    string    `json:"name"`
					Stories []listRow `json:"stories"`
				}
				view := struct {
					Columns []column `json:"columns"`
					Mark    string   `json:"mark"`
				}{Columns: []column{}, Mark: mark}
				rows, err := listRows(k, items)
				if err != nil {
					return err
				}
				byID := map[string]listRow{}
				for _, r := range rows {
					byID[r.ID] = r
				}
				for _, c := range cols {
					col := column{Name: c.Name, Stories: []listRow{}}
					for _, it := range c.Items {
						col.Stories = append(col.Stories, byID[it.ID])
					}
					view.Columns = append(view.Columns, col)
				}
				return writeJSON(out, view)
			}
			withRepo := repoShown(k, items...)
			for i, c := range cols {
				if i > 0 {
					fmt.Fprintln(out)
				}
				fmt.Fprintf(out, "%s (%d)\n", c.Name, len(c.Items))
				for _, it := range c.Items {
					if c.Name == kernel.BoardUnresolved {
						printUnresolvedLine(out, it, withRepo)
						continue
					}
					printListLine(out, it, withRepo)
				}
			}
			return nil
		},
	}
	onlyOpen = openFlag(cmd)
	repoTag = repoTagFlag(cmd)
	mine = mineFlag(cmd)
	asJSON = jsonFlag(cmd)
	since = cmd.Flags().String("wait", "", "with --json, wait until the project's ledger differs from <mark> (the mark an earlier story board --json printed), then print the board once and exit")
	return cmd
}

func printUnresolvedLine(w io.Writer, it item.Item, withRepo bool) {
	it.Title = "workflow:" + reporeg.Literal(it.Workflow) + " " + it.Title
	printListLine(w, it, withRepo)
}
