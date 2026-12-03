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
		Short: "Install satelle's stories panel into herdr-app",
		Long: `herdr installs satelle's stories panel and three herdr layouts, satelle,
satelle board top and satelle board bottom, into herdr-app (herdr.dev), the
desktop app for terminals and coding agents. The panel is read-only: it shows
the focused folder's stories, every row with its repo and state, their criteria
and their workflow progress from 'satelle story list', 'satelle story board',
'satelle story route' and 'satelle ledger list'.

The files are mods/satelle/main.js, mods/satelle/mod.json, layouts/satelle.json,
layouts/satelle.svg, layouts/satelle-board-top.json,
layouts/satelle-board-top.svg, layouts/satelle-board-bottom.json and
layouts/satelle-board-bottom.svg under herdr's home: ~/.config/herdr-app on
Linux, macOS and Windows, or $` + herdr.EnvHome + `. The machine setting herdr.home
('satelle settings set herdr.home <folder>') points satelle elsewhere, over both.

Install writes the three looks, each with its own preview. satelle is the
stories list on the right of the panes. satelle board top and satelle board
bottom keep that stories list on the right and add a thin phase toolbar across
the work area, at the top or the bottom of the window. The operator chooses one
under herdr's Settings, Look; satelle never picks it.

The toolbar comes from 'satelle story board': it lists each phase, in the order
of the [board] phases list in .satelle/satelle.toml, with the count of its
stories after the filter and the switch. A workflow state names its phase with
phase = "<name>" in its workflow file; a story whose state declares no phase,
or a phase not in the list, counts under a last phase named other. With no
[board] phases, there is one phase per state in workflow order. The toolbar
keeps the story filter, which matches id, title, status and tag (an epic id
included), and one switch, active or all, active by default. Active hides the
stories in their workflow's start state (the state marked start = true) or in
a terminal state (terminal = true, the states 'satelle story list --open'
leaves out); all shows every story. The states come from the workflow files,
never from their names. Selecting a phase lists only that phase's stories in
the stories list; selecting it again lists every phase the switch allows. The
satelle look keeps the filter and the active or all switch above the list,
child stories under their parent.

'satelle update' (through 'satelle agents refresh') refreshes the layouts and
the panel where satelle installed them, and never adds them to a machine that
did not install them. Install and refresh remove the retired satelle board
layout (layouts/satelle-board.json and .svg) when satelle wrote it and it is
unchanged; a changed one is left and named, and --force removes it.`,
		Args: cobra.NoArgs,
	}
	var force bool
	install := &cobra.Command{
		Use:   "install",
		Short: "Write satelle's panel and its three layouts into herdr-app's home",
		Long: `install writes satelle's stories panel and layouts into herdr-app's home and
names each file it writes. A file changed outside satelle, or one satelle never
wrote under a name it uses, is left and named; --force replaces it. When the
home came from $` + herdr.EnvHome + ` and is not herdr's default, install records it as the
machine setting herdr.home, so a later refresh finds it without the variable.

install always writes the three layouts: satelle (the stories list on the
right), satelle board top and satelle board bottom (a thin phase toolbar across
the work area at the top or the bottom, with the stories list on the right).
The operator chooses one under herdr's Settings, Look.

The toolbar lists each phase with the count of its stories after the filter and
the switch, the story filter (id, title, status and tag, an epic id included)
and one switch, active or all. Active hides the stories in their workflow's
start state or in a terminal state, the states start = true and terminal = true
mark in the workflow files (terminal states are what 'satelle story list
--open' leaves out); all shows every story. Selecting a phase lists only its
stories; selecting it again lists them all.

install removes the retired satelle board layout (layouts/satelle-board.json and
.svg) when satelle wrote it and it is unchanged, and names each file it
removes; a changed one is left and named, and --force removes it.`,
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
