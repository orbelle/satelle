package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/cache"
)

func boardCmd(kind string) *cobra.Command {
	var asJSON, onlyOpen *bool
	cmd := &cobra.Command{
		Use:   "board",
		Short: fmt.Sprintf("List %s items as a kanban board, one column per phase", kind),
		Long: `board lists the items as columns, the way herdr's satelle board look shows them
(the operator chooses it or the satelle look, the stories list on the right,
under herdr's Settings, Look).

A workflow state names its phase with phase = "<name>" in its workflow file;
the column order is the [board] phases list in .satelle/satelle.toml. Each
listed phase is a column, in list order, even when empty. An item whose current
state declares no phase, or a phase not in the list, sits in a last column
named other. With no [board] phases at all, there is one column per state, in
workflow order: the main path from the start state, then the remaining states.

Within a column, items are newest first. --json prints
{"columns":[{"name":...,"stories":[...]}]}, each story the row story list --json
prints.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			k, err := openReadKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			items, err := listedItems(k, kind, cache.Query{}, *onlyOpen)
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
				}{Columns: []column{}}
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
					printListLine(out, it, withRepo)
				}
			}
			return nil
		},
	}
	onlyOpen = openFlag(cmd)
	asJSON = jsonFlag(cmd)
	return cmd
}
