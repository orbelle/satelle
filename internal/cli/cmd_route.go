package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/workflow"
)

type routeView struct {
	Item        string           `json:"item"`
	Workflow    string           `json:"workflow"`
	Status      string           `json:"status"`
	States      []stateView      `json:"states"`
	Transitions []transitionView `json:"transitions"`
}

type stateView struct {
	Name      string   `json:"name"`
	Start     bool     `json:"start,omitempty"`
	Terminal  bool     `json:"terminal,omitempty"`
	Park      bool     `json:"park,omitempty"`
	Resumes   bool     `json:"resumes,omitempty"`
	Performer string   `json:"performer,omitempty"`
	Enqueue   []string `json:"enqueue,omitempty"`
	Hold      string   `json:"hold,omitempty"`
	Waits     string   `json:"waits,omitempty"`
	Current   bool     `json:"current,omitempty"`
}

type transitionView struct {
	From  []string   `json:"from"`
	To    string     `json:"to"`
	Gates []gateView `json:"gates,omitempty"`
}

type gateView struct {
	Group  int    `json:"group"`
	Mode   string `json:"mode"`
	Gate   string `json:"gate"`
	Result string `json:"result,omitempty"`
	Notes  string `json:"notes,omitempty"`
}

func buildRoute(w *workflow.Workflow, it item.Item, results []gate.Result) routeView {
	v := routeView{Item: it.ID, Workflow: w.Name, Status: it.Status}
	names := w.StateNames()
	for _, n := range names {
		st := w.States[n]
		sv := stateView{Name: n, Start: st.Start, Terminal: st.Terminal, Park: st.Park, Resumes: st.Resumes, Current: n == it.Status}
		if typ, ok := st.Operated(); ok {
			sv.Performer = "operator (records " + typ + ")"
		} else if p := st.Agent(); p != nil {
			sv.Performer = p.Agent + "/" + p.Skill
		}
		if len(st.Enqueue) > 0 {
			sv.Enqueue = st.Enqueue
		}
		sv.Waits = st.Waits
		if h := st.Hold; h != nil {
			sv.Hold = fmt.Sprintf("%d -> %s", h.Rounds, h.To)
		}
		v.States = append(v.States, sv)
	}
	latest := func(from, to, g string) (gate.Result, bool) {
		for i := len(results) - 1; i >= 0; i-- {
			r := results[i]
			if r.Gate == g && r.Transition == gate.TransitionKey(from, to) {
				return r, true
			}
		}
		return gate.Result{}, false
	}
	for _, t := range w.Transitions {
		tv := transitionView{From: t.From, To: t.To}
		for gi, grp := range t.Groups {
			for _, g := range grp.Gates {
				gv := gateView{Group: gi + 1, Mode: grp.Mode, Gate: g}
				for _, from := range t.From {
					if from == workflow.AnyState {
						from = it.Status
					}
					if r, ok := latest(from, t.To, g); ok {
						gv.Result, gv.Notes = r.Result, r.Notes
					}
				}
				tv.Gates = append(tv.Gates, gv)
			}
		}
		v.Transitions = append(v.Transitions, tv)
	}
	return v
}

func printRoute(w io.Writer, v routeView) {
	if v.Status != "" {
		fmt.Fprintf(w, "%s  workflow %s, at %s\n\nstates\n", v.Item, v.Workflow, v.Status)
	} else {
		fmt.Fprintf(w, "workflow %s  (%s)\n\nstates\n", v.Workflow, v.Item)
	}
	for _, s := range v.States {
		mark := "  "
		if s.Current {
			mark = "▶ "
		}
		var tags []string
		for _, kv := range []struct {
			on   bool
			name string
		}{{s.Start, "start"}, {s.Park, "park"}, {s.Resumes, "resumes"}, {s.Terminal, "terminal"}} {
			if kv.on {
				tags = append(tags, kv.name)
			}
		}
		if s.Performer != "" {
			tags = append(tags, "performer "+s.Performer)
		}
		if s.Hold != "" {
			tags = append(tags, "hold "+s.Hold)
		}
		if s.Waits != "" {
			tags = append(tags, "waits "+s.Waits)
		}
		if len(s.Enqueue) > 0 {
			tags = append(tags, "enqueue "+strings.Join(s.Enqueue, ","))
		}
		extra := ""
		if len(tags) > 0 {
			extra = "  (" + strings.Join(tags, ", ") + ")"
		}
		fmt.Fprintf(w, "%s%s%s\n", mark, s.Name, extra)
	}
	fmt.Fprintln(w, "\ntransitions")
	for _, t := range v.Transitions {
		fmt.Fprintf(w, "  %s -> %s\n", strings.Join(t.From, "|"), t.To)
		for _, g := range t.Gates {
			res := g.Result
			if res == "" {
				res = "-"
			}
			fmt.Fprintf(w, "      [%d %s] %-24s %-8s %s\n", g.Group, g.Mode, g.Gate, res, firstLine(g.Notes))
		}
	}
}

func routeCmd(kind string) *cobra.Command {
	var asJSON *bool
	cmd := &cobra.Command{
		Use:   "route <id>",
		Short: "Show the item's workflow, its position and its gate results",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			it, err := getItem(k, kind, args[0])
			if err != nil {
				return err
			}
			w, err := k.ItemWorkflow(it)
			if err != nil {
				return err
			}
			results, err := gateResults(k, it.ID)
			if err != nil {
				return err
			}
			v := buildRoute(w, it, results)
			if *asJSON {
				return writeJSON(cmd.OutOrStdout(), v)
			}
			printRoute(cmd.OutOrStdout(), v)
			return nil
		},
	}
	asJSON = jsonFlag(cmd)
	return cmd
}

func diffCmd(kind string) *cobra.Command {
	var asJSON, stat *bool
	cmd := &cobra.Command{
		Use:   "diff <id>",
		Short: "List the paths changed since the item's base commit",
		Long: `diff lists the paths changed in this worktree since the item's base: the
latest seat's base commit, else the commit the item was created at, else the
base its latest released seat recorded, moved to the merge base of HEAD and
the item's base branch (the seat's --base ref, else origin/main) when the
seat's base is behind it, and also when HEAD is wholly inside that branch if
the item has not passed its plan (its current state's agent edits attachments
only), so a code-free branch whose base moved on lists none of its new paths.

Untracked files that git does not ignore are listed after the changed paths,
each marked "untracked:". In --json they are under "untracked", not in "paths".

An item in a terminal state has a frozen diff: the change it reached that state
with (the base and head recorded on that move), which later work in the tree
does not move. --json then adds its head and "frozen": true.

Any other item's --json carries "judged": every gate verdict that recorded the
change it saw, oldest first, with that change's hash ("judged") and the hash of
the item's change now over the same base, branch and paths ("now", ending at
"now_head"). It reports both and decides nothing; a workflow that needs them
equal places a check on its transition.

When the judged branch here is an ancestor of its pushed head
refs/remotes/origin/<branch> (it is behind it), now and now_head are read from
the pushed head. When it has commits the pushed head does not have, they are
read from the local branch and the entry adds pushed_head, the pushed head's
commit. satelle fetches nothing: the pushed head is the remote-tracking ref as
last fetched.

--stat prints each changed path with its added and removed line counts as
tab-separated "<path> +<added> -<removed>", or "<path> binary" for a binary
file, then the untracked lines, then a last line "total: <files> changed, +<added> -<removed>".
The total counts the changed paths, a binary file as one file with no lines;
untracked files are not counted. --stat --json adds "stat", one
{"path", "added", "removed"} object per changed path ("binary": true on a binary
file, its counts 0), and "total" {"files", "added", "removed"}. The counts are
read over the same base as the paths; a frozen diff is counted over its
recorded base and head.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			it, err := getItem(k, kind, args[0])
			if err != nil {
				return err
			}
			d, stale, err := k.ItemChange(it.ID)
			if err != nil {
				return err
			}
			if stale != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", stale)
			}
			if d.Base == "" {
				return fmt.Errorf("%s has no base commit (created outside a git work tree)", it.ID)
			}
			paths := d.Paths
			var stats []gitfacts.FileStat
			var files, added, removed int
			if *stat {
				if stats, err = k.ItemStat(d); err != nil {
					return err
				}
				files = len(stats)
				for _, s := range stats {
					added += s.Added
					removed += s.Removed
				}
			}
			if *asJSON {
				if paths == nil {
					paths = []string{}
				}
				v := map[string]any{"item": it.ID, "base": d.Base, "paths": paths}
				if d.Frozen {
					v["head"], v["frozen"] = d.Head, true
				} else {
					untracked := d.Untracked
					if untracked == nil {
						untracked = []string{}
					}
					v["untracked"] = untracked
					js, err := k.JudgedChanges(it.ID)
					if err != nil {
						return err
					}
					judged := make([]map[string]string, 0, len(js))
					for _, j := range js {
						entry := map[string]string{
							"gate": j.Gate, "transition": j.Transition, "result": j.Result, "attempt": j.Attempt,
							"base": j.Base, "branch": j.Branch, "judged": j.Judged, "now": j.Now, "now_head": j.NowHead,
						}
						if j.PushedHead != "" {
							entry["pushed_head"] = j.PushedHead
						}
						judged = append(judged, entry)
					}
					v["judged"] = judged
				}
				if *stat {
					rows := make([]map[string]any, 0, len(stats))
					for _, s := range stats {
						row := map[string]any{"path": s.Path, "added": s.Added, "removed": s.Removed}
						if s.Binary {
							row["binary"] = true
						}
						rows = append(rows, row)
					}
					v["stat"] = rows
					v["total"] = map[string]int{"files": files, "added": added, "removed": removed}
				}
				return writeJSON(cmd.OutOrStdout(), v)
			}
			if *stat {
				for _, s := range stats {
					if s.Binary {
						fmt.Fprintf(cmd.OutOrStdout(), "%s\tbinary\n", s.Path)
						continue
					}
					fmt.Fprintf(cmd.OutOrStdout(), "%s\t+%d\t-%d\n", s.Path, s.Added, s.Removed)
				}
			} else {
				for _, p := range paths {
					fmt.Fprintln(cmd.OutOrStdout(), p)
				}
			}
			for _, p := range d.Untracked {
				fmt.Fprintln(cmd.OutOrStdout(), "untracked: "+p)
			}
			if *stat {
				fmt.Fprintf(cmd.OutOrStdout(), "total: %d changed, +%d -%d\n", files, added, removed)
			}
			return nil
		},
	}
	asJSON = jsonFlag(cmd)
	stat = cmd.Flags().Bool("stat", false, "print each changed path's added and removed line counts, and a total")
	return cmd
}
