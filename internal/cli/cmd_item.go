package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/bobmcallan/satelle/internal/cache"
	ckout "github.com/bobmcallan/satelle/internal/checkout"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/gitfacts"
	"github.com/bobmcallan/satelle/internal/hook"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/procgroup"
	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/seatlife"
)

func itemCmd(kind string, creatable bool) *cobra.Command {
	cmd := &cobra.Command{Use: kind, Short: fmt.Sprintf("Work with %s items", kind)}
	cmd.AddCommand(itemGetCmd(kind), itemListCmd(kind), boardCmd(kind), itemSetCmd(kind),
		attachCmd(kind), recordCmd(kind), attachmentsCmd(kind), attachmentCmd(kind), routeCmd(kind), diffCmd(kind), waitCmd(kind),
		seatCmd(kind), releaseCmd(kind), performCmd(kind), collectCmd(kind))
	if creatable {
		cmd.AddCommand(itemCreateCmd(kind))
	}
	if kind == "task" {
		cmd.AddCommand(taskRunCmd())
	}
	if kind == item.QueueKind {
		cmd.AddCommand(queueAddCmd(), queueRemoveCmd(), queueFireCmd())
	}
	return cmd
}

func getItem(k *kernel.Kernel, kind, id string) (item.Item, error) {
	if kind == item.QueueKind {
		id, _ = k.ResolveQueue(id)
	}
	it, err := k.Get(id)
	if err != nil {
		return it, err
	}
	if it.Kind != kind {
		return it, fmt.Errorf("%s is a %s, not a %s", id, it.Kind, kind)
	}
	return it, nil
}

func resolveItem(k *kernel.Kernel, kind, ref string) (string, error) {
	it, err := getItem(k, kind, ref)
	return it.ID, err
}

type fieldFlags struct {
	title, body, category, parent, workflow  string
	repo, repoTag                            string
	criteria, tags, addTags, removeTags      []string
	addCriteria, removeCriteria              []string
	assignees, addAssignees, removeAssignees []string
	replace                                  bool
	inKind, inStatus, inTag, inCategory      string
	clearInputs                              bool
	trigTask, trigWorkflow, trigBase         string
	minSize                                  int
}

func (f *fieldFlags) register(cmd *cobra.Command, kind string, create bool) {
	fl := cmd.Flags()
	if kind == item.QueueKind {
		fl.StringVar(&f.trigTask, "trigger-task", "", "the task the queue's trigger runs (an execution under it)")
		fl.StringVar(&f.trigWorkflow, "trigger-workflow", "", "the workflow the queue's trigger starts a run in")
		fl.StringVar(&f.trigBase, "trigger-base", "", "the ref a fired run's base comes from (default HEAD)")
		fl.IntVar(&f.minSize, "min-size", 0, "fire when an enqueue leaves this many members (0: only on queue fire)")
	}
	if !create && (kind == "task" || kind == item.QueueKind) {
		fl.BoolVar(&f.clearInputs, "clear-inputs", false, "clear the input selection")
	}
	fl.StringVar(&f.title, "title", "", "title")
	fl.StringVar(&f.body, "body", "", "body (markdown); '-' reads stdin")
	fl.StringArrayVar(&f.criteria, "criteria", nil, "an acceptance criterion (repeatable; on set, replaces the list only with --replace)")
	fl.StringArrayVar(&f.tags, "tag", nil, "a tag (repeatable; on set, replaces the list only with --replace)")
	fl.StringVar(&f.category, "category", "", "category")
	fl.StringVar(&f.parent, "parent", "", "parent item id")
	if kind != item.QueueKind {
		fl.StringVar(&f.repo, "repo", "", "the repository the item targets: self, or a name in .satelle/repos.toml (default self); set once, before the first seat (for a migrated item, the first seat since its migration)")
		if create {
			fl.StringVar(&f.repoTag, "repo-tag", "", "the repository the item targets, by a tag exactly one registered repository carries in .satelle/repos.toml")
		}
	}
	fl.StringArrayVar(&f.assignees, "assignee", nil, "an assignee (repeatable; on set, replaces the list only with --replace)")
	fl.StringVar(&f.inKind, "input-kind", "", "input selection (a task's inputs, a queue's filter): item kind")
	fl.StringVar(&f.inStatus, "input-status", "", "input selection (a task's inputs, a queue's filter): status")
	fl.StringVar(&f.inTag, "input-tag", "", "input selection (a task's inputs, a queue's filter): tag")
	fl.StringVar(&f.inCategory, "input-category", "", "input selection (a task's inputs, a queue's filter): category")
	if create {
		fl.StringVar(&f.workflow, "workflow", "", "workflow (default: the repository part's rule, else the first matching rule, else the default)")
	} else {
		fl.StringArrayVar(&f.addTags, "add-tag", nil, "add a tag (repeatable)")
		fl.StringArrayVar(&f.removeTags, "remove-tag", nil, "remove a tag (repeatable)")
		fl.StringArrayVar(&f.addCriteria, "add-criteria", nil, "add an acceptance criterion at the end of the list (repeatable)")
		fl.StringArrayVar(&f.removeCriteria, "remove-criteria", nil, "remove an acceptance criterion, by its exact text (repeatable)")
		fl.StringArrayVar(&f.addAssignees, "add-assignee", nil, "add an assignee (repeatable)")
		fl.StringArrayVar(&f.removeAssignees, "remove-assignee", nil, "remove an assignee (repeatable)")
		fl.BoolVar(&f.replace, "replace", false, "let --criteria / --tag / --assignee drop existing entries")
	}
}

func editList(changed func(string) bool, flag string, set, add, remove, cur []string) *[]string {
	if !changed(flag) && !changed("add-"+flag) && !changed("remove-"+flag) {
		return nil
	}
	var list []string
	if changed(flag) {
		list = append(list, set...)
	} else {
		list = append(list, cur...)
	}
	list = append(list, add...)
	var drop []string
	for _, e := range remove {
		drop = append(drop, strings.TrimSpace(e))
	}
	kept := []string{}
	for _, e := range list {
		e = strings.TrimSpace(e)
		if e != "" && !contains(kept, e) && !contains(drop, e) {
			kept = append(kept, e)
		}
	}
	return &kept
}

func (f *fieldFlags) fields(cmd *cobra.Command, cur *item.Item) (item.Fields, error) {
	var out item.Fields
	changed := cmd.Flags().Changed
	str := func(name string, v string, dst **string) {
		if changed(name) {
			s := v
			*dst = &s
		}
	}
	str("title", f.title, &out.Title)
	str("category", f.category, &out.Category)
	str("parent", f.parent, &out.Parent)
	str("workflow", f.workflow, &out.Workflow)
	str("repo", f.repo, &out.Repo)
	if changed("body") {
		body := f.body
		if body == "-" {
			b, err := io.ReadAll(cmd.InOrStdin())
			if err != nil {
				return out, err
			}
			body = string(b)
		}
		out.Body = &body
	}
	if changed("criteria") || changed("add-criteria") || changed("remove-criteria") {
		var crit []string
		if changed("criteria") {
			crit = append(crit, f.criteria...)
		} else if cur != nil {
			crit = append(crit, cur.Criteria...)
		}
		for _, c := range f.addCriteria {
			if !contains(crit, c) {
				crit = append(crit, c)
			}
		}
		var missing []string
		for _, c := range f.removeCriteria {
			if !contains(crit, c) && (cur == nil || !contains(cur.Criteria, c)) {
				missing = append(missing, c)
			}
		}
		if len(missing) > 0 {
			var b strings.Builder
			b.WriteString("--remove-criteria names a criterion the item does not have:")
			for _, c := range missing {
				fmt.Fprintf(&b, "\n  - %s", c)
			}
			b.WriteString("\ncurrent criteria:")
			if cur == nil || len(cur.Criteria) == 0 {
				b.WriteString(" (none)")
			} else {
				for _, c := range cur.Criteria {
					fmt.Fprintf(&b, "\n  - %s", c)
				}
			}
			return out, errors.New(b.String())
		}
		kept := crit[:0]
		for _, c := range crit {
			if !contains(f.removeCriteria, c) {
				kept = append(kept, c)
			}
		}
		out.Criteria = &kept
	}
	var curTags, curAssignees []string
	if cur != nil {
		curTags, curAssignees = cur.Tags, cur.Assignees
	}
	out.Tags = editList(changed, "tag", f.tags, f.addTags, f.removeTags, curTags)
	out.Assignees = editList(changed, "assignee", f.assignees, f.addAssignees, f.removeAssignees, curAssignees)
	if cur != nil && !f.replace {
		var msg strings.Builder
		guard := func(flag, name string, have []string, next *[]string, removed []string) {
			if !changed(flag) || next == nil {
				return
			}
			var drop []string
			for _, e := range have {
				if !contains(*next, e) && !contains(removed, e) {
					drop = append(drop, e)
				}
			}
			if len(drop) == 0 {
				return
			}
			if msg.Len() > 0 {
				msg.WriteString("\n")
			}
			fmt.Fprintf(&msg, "set would drop existing %s; give --replace to replace the list, or use --add-%s/--remove-%s:", name, flag, flag)
			for _, e := range drop {
				fmt.Fprintf(&msg, "\n  - %s", e)
			}
		}
		guard("criteria", "criteria", cur.Criteria, out.Criteria, f.removeCriteria)
		guard("tag", "tags", cur.Tags, out.Tags, f.removeTags)
		guard("assignee", "assignees", cur.Assignees, out.Assignees, f.removeAssignees)
		if msg.Len() > 0 {
			return out, errors.New(msg.String())
		}
	}
	if changed("input-kind") || changed("input-status") || changed("input-tag") || changed("input-category") {
		sel := item.Selection{}
		if cur != nil && cur.Inputs != nil {
			sel = *cur.Inputs
		}
		if changed("input-kind") {
			sel.Kind = f.inKind
		}
		if changed("input-status") {
			sel.Status = f.inStatus
		}
		if changed("input-tag") {
			sel.Tag = f.inTag
		}
		if changed("input-category") {
			sel.Category = f.inCategory
		}
		out.Inputs = &sel
	}
	if changed("clear-inputs") && f.clearInputs {
		if out.Inputs != nil {
			return out, errors.New("--clear-inputs cannot be given with an --input-* flag")
		}
		out.Inputs = &item.Selection{}
	}
	if changed("trigger-task") || changed("trigger-workflow") || changed("trigger-base") || changed("min-size") {
		t := item.Trigger{}
		if cur != nil && cur.Trigger != nil {
			t = *cur.Trigger
		}
		if changed("trigger-task") {
			t.Task, t.Workflow = f.trigTask, ""
		}
		if changed("trigger-workflow") {
			t.Workflow = f.trigWorkflow
			if !changed("trigger-task") {
				t.Task = ""
			}
		}
		if changed("trigger-base") {
			t.Base = f.trigBase
		}
		if changed("min-size") {
			t.MinSize = f.minSize
		}
		out.Trigger = &t
	}
	return out, nil
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func itemCreateCmd(kind string) *cobra.Command {
	var f fieldFlags
	var asJSON *bool
	cmd := &cobra.Command{
		Use:   "create --title T",
		Short: fmt.Sprintf("Create a %s in its workflow's start state", kind),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			fields, err := f.fields(cmd, nil)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("repo-tag") {
				if cmd.Flags().Changed("repo") {
					return errors.New("give --repo or --repo-tag, not both")
				}
				name, err := k.RepoForTag(f.repoTag)
				if err != nil {
					return err
				}
				fields.Repo = &name
			}
			kd := kind
			fields.Kind = &kd
			if id := strings.TrimSpace(k.Identity); kind == "story" && id != "" {
				fields.Owner = &id
			}
			it, err := k.Create(fields, actor())
			if err != nil {
				return err
			}
			if *asJSON {
				return writeJSON(cmd.OutOrStdout(), it)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s created (%s, workflow %s)\n", it.ID, it.Status, it.Workflow)
			return nil
		},
	}
	f.register(cmd, kind, true)
	asJSON = jsonFlag(cmd)
	return cmd
}

func itemGetCmd(kind string) *cobra.Command {
	var asJSON *bool
	cmd := &cobra.Command{
		Use:   "get <id>",
		Short: fmt.Sprintf("Show a %s", kind),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, err := openReadKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			it, err := getItem(k, kind, args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			atts, err := k.Cache.Attachments(it.ID)
			if err != nil {
				return err
			}
			seats, err := k.Cache.Seats("", it.ID)
			if err != nil {
				return err
			}
			if kind == item.QueueKind {
				return showQueue(k, out, it, atts, seats, *asJSON)
			}
			held, err := k.HoldOf(it.ID)
			if err != nil {
				return err
			}
			users, working := itemAssignees(it, seats)
			byItem, err := k.Cache.Authors(it.ID)
			if err != nil {
				return err
			}
			authors := byItem[it.ID]
			if authors == nil {
				authors = []item.Author{}
			}
			if *asJSON {
				return writeJSON(out, struct {
					item.Item
					Repo        string            `json:"repo"`
					Assignees   []string          `json:"assignees"`
					Working     []string          `json:"working"`
					Attachments []item.Attachment `json:"attachments"`
					Seats       []item.Seat       `json:"seats"`
					Held        *item.Hold        `json:"held,omitempty"`
					Authors     []item.Author     `json:"authors"`
					NeedsRepo   bool              `json:"needs_repo,omitempty"`
					MovedTo     *ledger.MovedTo   `json:"moved_to,omitempty"`
				}{it, it.Target(), users, working, atts, seats, held, authors, k.NeedsRepo(it), movedTo(k, it)})
			}
			workflow := it.Workflow
			if k.NeedsRepo(it) {
				workflow = fmt.Sprintf("none: %s; set one with satelle %s set %s --repo <name>", needsRepoText, kind, it.ID)
			}
			printItem(out, it, users, working, repoText(k, it), workflow)
			if to := movedTo(k, it); to != nil {
				fmt.Fprintf(out, "moved      to %s; read-only here\n", to.Text())
			}
			for _, a := range authors {
				fmt.Fprintf(out, "authors    %s\n", authorText(a))
			}
			if held != nil {
				fmt.Fprintf(out, "held       after %d rejected rounds leaving %s; dissent %s; accepted %s\n",
					held.Rounds, held.State, dissentKeys(*held), orNone(held.Accepted))
			}
			for _, a := range atts {
				fmt.Fprintf(out, "attachment %s (%s, %d bytes)\n", a.Name, a.MediaType, a.Size)
			}
			for _, s := range seats {
				fmt.Fprintf(out, "seat       %s at %s", s.Session, s.Location)
				if s.User != "" {
					fmt.Fprintf(out, " by %s", s.User)
				}
				fmt.Fprintln(out)
			}
			return nil
		},
	}
	if kind == item.QueueKind {
		cmd.Aliases = []string{"show"}
		cmd.Short = "Show a queue: its filter, trigger, members and last fire"
	}
	asJSON = jsonFlag(cmd)
	return cmd
}

func itemAssignees(it item.Item, seats []item.Seat) (users, working []string) {
	if len(seats) == 0 {
		return item.AssigneesOf(it.Assignees, nil)
	}
	home := config.GlobalDir()
	here, _ := config.ReadMachineID(home)
	return item.AssigneesOf(it.Assignees, seatlife.Working(home, here, seats))
}

func assigneesText(users, working []string) string {
	parts := make([]string, len(users))
	for i, u := range users {
		parts[i] = u
		if contains(working, u) {
			parts[i] += " (working)"
		}
	}
	return strings.Join(parts, ", ")
}

func repoShown(k *kernel.Kernel, items ...item.Item) bool {
	return k.Repos.Declared() > 0 || slices.ContainsFunc(items, func(it item.Item) bool { return it.Repo != "" })
}

func repoText(k *kernel.Kernel, it item.Item) string {
	if !repoShown(k, it) {
		return ""
	}
	text := reporeg.Literal(it.Target())
	if !k.RepoRegistered(it.Target()) {
		text += " (not registered in .satelle/" + reporeg.TrackedFile + "; registered: " + k.Repos.TargetsText() + ")"
	}
	return text
}

func authorText(a item.Author) string {
	who := a.Identity
	if a.Principal != "" {
		who = strings.TrimSpace(who + " (" + a.Principal + ")")
	}
	text := who + " as " + strings.Join(a.Roles, ", ")
	if len(a.Harnesses) > 0 {
		text += " via " + strings.Join(a.Harnesses, ", ")
	}
	return text
}

const needsRepoText = "needs a registered repo"

func printItem(w io.Writer, it item.Item, users, working []string, repo, workflow string) {
	fmt.Fprintf(w, "%s  %s\n", it.ID, it.Title)
	fmt.Fprintf(w, "kind       %s\nstatus     %s\nworkflow   %s\n", it.Kind, it.Status, workflow)
	if repo != "" {
		fmt.Fprintf(w, "repo       %s\n", repo)
	}
	for _, kv := range [][2]string{{"category", it.Category}, {"parent", it.Parent}, {"owner", it.Owner}, {"assignees", assigneesText(users, working)}, {"tags", strings.Join(it.Tags, ", ")}} {
		if kv[1] != "" {
			fmt.Fprintf(w, "%-10s %s\n", kv[0], kv[1])
		}
	}
	if it.Inputs != nil {
		label := "inputs"
		if it.Kind == item.QueueKind {
			label = "filter"
		}
		repo := ""
		if it.Inputs.Repo != "" {
			repo = " repo=" + reporeg.Literal(it.Inputs.Repo)
		}
		fmt.Fprintf(w, "%-10s kind=%q status=%q tag=%q category=%q%s\n", label, it.Inputs.Kind, it.Inputs.Status, it.Inputs.Tag, it.Inputs.Category, repo)
	}
	if it.Trigger != nil {
		fmt.Fprintf(w, "trigger    %s\n", triggerText(*it.Trigger))
	}
	if it.Body != "" {
		fmt.Fprintf(w, "\n%s\n", strings.TrimRight(it.Body, "\n"))
	}
	if len(it.Criteria) > 0 {
		fmt.Fprintln(w, "\nacceptance criteria")
		for i, c := range it.Criteria {
			fmt.Fprintf(w, "  %d. %s\n", i+1, c)
		}
	}
}

func itemListCmd(kind string) *cobra.Command {
	var q cache.Query
	var asJSON, onlyOpen *bool
	var repoTag *string
	var mine func() (string, error)
	cmd := &cobra.Command{
		Use:   "list",
		Short: fmt.Sprintf("List %s items", kind),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			principal, err := mine()
			if err != nil {
				return err
			}
			q.Principal = principal
			k, err := openReadKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			items, err := listedItems(k, kind, q, *onlyOpen, *repoTag)
			if err != nil {
				return err
			}
			if *asJSON {
				rows, err := listRows(k, items)
				if err != nil {
					return err
				}
				return writeJSON(cmd.OutOrStdout(), rows)
			}
			withRepo := repoShown(k, items...)
			needs := 0
			var moved []string
			for _, it := range items {
				if k.NeedsRepo(it) {
					needs++
					it.Status = "needs-repo"
				}
				if to := movedTo(k, it); to != nil {
					moved = append(moved, it.ID+" → "+to.Text())
					it.Status = "moved"
				}
				printListLine(cmd.OutOrStdout(), it, withRepo)
			}
			if len(moved) > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "%d item(s) moved to another project: %s\n", len(moved), strings.Join(moved, "; "))
			}
			if needs > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "%d item(s) need a registered repo (registered: %s): set one with satelle %s set <id> --repo <name>\n",
					needs, k.Repos.TargetsText(), kind)
			}
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&q.Status, "status", "", "only this status")
	fl.StringVar(&q.Tag, "tag", "", "only items with this tag")
	fl.StringVar(&q.Category, "category", "", "only this category")
	fl.StringVar(&q.Parent, "parent", "", "only children of this item")
	fl.StringVar(&q.Workflow, "workflow", "", "only items under this workflow")
	onlyOpen = openFlag(cmd)
	repoTag = repoTagFlag(cmd)
	mine = mineFlag(cmd)
	asJSON = jsonFlag(cmd)
	return cmd
}

func mineFlag(cmd *cobra.Command) func() (string, error) {
	var on bool
	cmd.Flags().BoolVar(&on, "mine", false, "only items with an event written under the signed-in satelle account's principal")
	return func() (string, error) {
		if !on {
			return "", nil
		}
		identity, principal := ckout.SignedInAccount()
		if principal != "" {
			return principal, nil
		}
		if identity != "" {
			return "", fmt.Errorf("--mine needs a satelle login (the stored credential carries no principal id): run satelle login")
		}
		return "", fmt.Errorf("--mine needs a satelle login: run satelle login")
	}
}

func openFlag(cmd *cobra.Command) *bool {
	var onlyOpen bool
	cmd.Flags().BoolVar(&onlyOpen, "open", false, "only items whose workflow resolves and whose state is not terminal; like the panel's active and open, --open leaves out an item whose workflow does not resolve, which is listed only under all (without --open)")
	return &onlyOpen
}

func repoTagFlag(cmd *cobra.Command) *string {
	var tag string
	cmd.Flags().StringVar(&tag, "repo-tag", "", "only items whose repo carries this tag in .satelle/repos.toml")
	return &tag
}

func listedItems(k *kernel.Kernel, kind string, q cache.Query, onlyOpen bool, repoTag string) ([]item.Item, error) {
	var repos []string
	if repoTag != "" {
		names, err := k.ReposTagged(repoTag)
		if err != nil {
			return nil, err
		}
		repos = names
	}
	q.Kind = kind
	items, err := k.List(q)
	if err != nil || (!onlyOpen && repoTag == "") {
		return items, err
	}
	kept := items[:0]
	for _, it := range items {
		if onlyOpen && !listedOpen(it, k.Resolver()) {
			continue
		}
		if repoTag != "" && !slices.Contains(repos, it.Target()) {
			continue
		}
		kept = append(kept, it)
	}
	return kept, nil
}

func listedOpen(it item.Item, res kernel.Resolver) bool {
	if _, err := res.ItemWorkflow(it); err != nil {
		return false
	}
	return !itemTerminal(it, res)
}

func listedTerminal(it item.Item, res kernel.Resolver) bool {
	if _, err := res.ItemWorkflow(it); err != nil {
		return it.TerminalMark
	}
	return itemTerminal(it, res)
}

type listRow struct {
	item.Item
	Repo       string          `json:"repo"`
	Assignees  []string        `json:"assignees"`
	Working    []string        `json:"working"`
	Authors    []item.Author   `json:"authors"`
	Start      bool            `json:"start,omitempty"`
	Terminal   bool            `json:"terminal,omitempty"`
	Park       bool            `json:"park,omitempty"`
	NeedsRepo  bool            `json:"needs_repo,omitempty"`
	Unresolved bool            `json:"unresolved,omitempty"`
	MovedTo    *ledger.MovedTo `json:"moved_to,omitempty"`
}

func movedTo(k *kernel.Kernel, it item.Item) *ledger.MovedTo {
	if to, ok := k.MovedTo(it); ok {
		return &to
	}
	return nil
}

func listRows(k *kernel.Kernel, items []item.Item) ([]listRow, error) {
	seats, err := k.Cache.Seats("", "")
	if err != nil {
		return nil, err
	}
	byItem := map[string][]item.Seat{}
	for _, s := range seats {
		byItem[s.Item] = append(byItem[s.Item], s)
	}
	authors, err := k.Cache.Authors("")
	if err != nil {
		return nil, err
	}
	rows := []listRow{}
	for _, it := range items {
		users, working := itemAssignees(it, byItem[it.ID])
		row := listRow{Item: it, Repo: it.Target(), Assignees: users, Working: working, Authors: authors[it.ID], NeedsRepo: k.NeedsRepo(it), MovedTo: movedTo(k, it)}
		if row.Authors == nil {
			row.Authors = []item.Author{}
		}
		if w, err := k.Resolver().ItemWorkflow(it); err == nil {
			row.Start = w.StartState() == it.Status
			row.Park = w.States[it.Status].Park
		} else {
			row.Unresolved = true
		}
		row.Terminal = listedTerminal(it, k.Resolver())
		rows = append(rows, row)
	}
	return rows, nil
}

func printListLine(w io.Writer, it item.Item, withRepo bool) {
	if withRepo {
		fmt.Fprintf(w, "%-14s %-14s %-14s %s\n", it.ID, it.Status, reporeg.Literal(it.Target()), it.Title)
		return
	}
	fmt.Fprintf(w, "%-14s %-14s %s\n", it.ID, it.Status, it.Title)
}

func itemSetCmd(kind string) *cobra.Command {
	var f fieldFlags
	var status, reselect, reason, owner string
	var preferJudge []string
	var asJSON *bool
	cmd := &cobra.Command{
		Use:   "set <id>",
		Short: fmt.Sprintf("Update a %s's fields, or present a transition with --status", kind),
		Long: `set updates the fields its flags name. --status presents the transition from
the item's current state to the given one: its gates run in their configured
order and every result is recorded on the ledger. The item moves only when no
gate rejects; otherwise set exits 2 and lists each rejecting gate with its
notes.

--status runs the transition's gates in this command before it returns. A
gate with a long timeout (see satelle workflow show) can outlast a harness's
bound on one shell command. Run such a move as the harness's background
command, with that command's own timeout above the sum of the sequential
gates' bounds.

--prefer-judge <gate>=<binding>, with --status, names the judge the driver
prefers for a gate that has a single-judge slot ([review.select.<gate>] in
satelle.toml). It is a bounded choice, separate from a panel: the binding
must be one the slot lists for the item's tier, and the driver names only
that binding, never a model, level, skill or tool grant, which all come from
the agents catalog and the gate. An unknown binding, one not eligible at the
item's tier, a gate with no slot or a gate not on the move is refused before
any gate runs. Without a preference the slot's configured order applies: the
first eligible binding that can be asked judges, and a binding passed over
(out of quota or capacity, or a failed dispatch) is recorded with why. A real
answer, a rejection included, is final and is never asked of another judge.
Repeat the flag for another gate; naming a gate twice is refused.

--reselect <workflow> moves the item to that workflow, when the repo's rules
now select that workflow for it and its own workflow has neither moved nor
judged it; a client's own migrate placement alone is not a move. Only the
moves and gate runs since its latest migration count for a migrated item. The
item lands at its moved_state when that workflow has that state, else at its start
state; a landing in a terminal state releases its seats. It takes no other
field flag and no --status. A refusal
for the evidence on the item's chain exits 2; any other refusal exits 1.
Nothing is written on a refusal.

--repo on an item that awaits a registered repo stamps the workflow this
repo's rules choose for that repository and places it at the start state (at
its moved_state when that workflow has it).

An item whose workflow does not resolve (its part moved to another factory,
its workflow file removed) has no transition and no gate to run. A person
moves it with --status <state> --reason <text> to a terminal state of its
last committed workflow definition: the definition at the newest commit on
HEAD's history of this checkout that defines it. No gate runs; the move
records the terminal mark, the reason and that commit, and satelle repo
remove then counts the item closed. It is a person's move, run from their
own terminal outside any agent session (SATELLE_SESSION unset, no
--session); an agent session is refused. It is refused for an item that
holds a seat, for a state that is not terminal in that definition (the
refusal names its terminal states), and when no committed definition can be
read. --reason takes no other field flag, and is refused for an item whose
workflow resolves.` + ownerSetHelp(kind),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("owner") {
				return setOwner(cmd, kind, args[0], owner, *asJSON)
			}
			if cmd.Flags().Changed("reselect") {
				var others []string
				cmd.Flags().Visit(func(fl *pflag.Flag) {
					if fl.Name != "reselect" && fl.Name != "json" && fl.Name != sessionFlag && fl.Name != directoryFlag {
						others = append(others, "--"+fl.Name)
					}
				})
				if len(others) > 0 {
					return fmt.Errorf("--reselect takes no other field flag and no --status (got %s)", strings.Join(others, ", "))
				}
			}
			prefer, err := preferJudges(preferJudge, cmd.Flags().Changed("status"))
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("reason") {
				if !cmd.Flags().Changed("status") {
					return errors.New("--reason applies only with --status, to move an item whose workflow does not resolve")
				}
				var others []string
				cmd.Flags().Visit(func(fl *pflag.Flag) {
					if fl.Name != "reason" && fl.Name != "status" && fl.Name != "json" && fl.Name != sessionFlag && fl.Name != directoryFlag {
						others = append(others, "--"+fl.Name)
					}
				})
				if len(others) > 0 {
					return fmt.Errorf("--reason takes only --status, so the move is one event (got %s)", strings.Join(others, ", "))
				}
			}
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			it, err := getItem(k, kind, args[0])
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("reselect") {
				from := it.Status
				moved, released, err := k.Reselect(it.ID, reselect, actor())
				if errors.Is(err, kernel.ErrKeepsWorkflow) {
					return &exitError{code: ExitBlocked, msg: err.Error()}
				}
				if err != nil && (it.Workflow == reselect || moved.Workflow != reselect) {
					return err
				}
				if err == nil && *asJSON {
					return writeJSON(cmd.OutOrStdout(), moved)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s moved to workflow %s (%s -> %s)\n", moved.ID, moved.Workflow, from, moved.Status)
				for _, s := range released {
					fmt.Fprintf(cmd.OutOrStdout(), "%s: released the seat of session %s\n", moved.ID, s)
				}
				return err
			}
			if cmd.Flags().Changed("status") {
				if _, werr := k.ItemWorkflow(it); werr != nil {
					return closeUnresolved(cmd, k, it, status, reason, cmd.Flags().Changed("reason"), *asJSON)
				} else if cmd.Flags().Changed("reason") {
					return fmt.Errorf("--reason applies only to an item whose workflow does not resolve; move %s with --status alone, through its transitions and gates", it.ID)
				}
			}
			fields, err := f.fields(cmd, &it)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if fields != (item.Fields{}) {
				if it, err = k.Update(it.ID, fields, actor()); err != nil {
					return err
				}
				if !cmd.Flags().Changed("status") && !*asJSON {
					fmt.Fprintf(out, "%s updated\n", it.ID)
				}
			}
			if !cmd.Flags().Changed("status") {
				if *asJSON {
					return writeJSON(out, it)
				}
				return nil
			}
			res, err := k.TransitionPrefer(cmd.Context(), it.ID, status, actor(), sessionFromEnv(), prefer)
			var refused *kernel.RequestRefusal
			if errors.As(err, &refused) {
				return &exitError{code: ExitBlocked, msg: refused.Error()}
			}
			if err != nil {
				return err
			}
			return reportTransition(out, res, *asJSON)
		},
	}
	f.register(cmd, kind, false)
	cmd.Flags().StringVar(&status, "status", "", "present the transition to this state; for an item whose workflow does not resolve, with --reason, a terminal state of its last committed workflow definition (a person's move, outside any agent session)")
	cmd.Flags().StringVar(&reason, "reason", "", "with --status, why a person moves an item whose workflow does not resolve to a terminal state of its last committed workflow definition (a person's move; refused in an agent session)")
	cmd.Flags().StringArrayVar(&preferJudge, "prefer-judge", nil, "with --status, <gate>=<binding>: prefer this eligible binding of the gate's single-judge slot ([review.select.<gate>]) for the move; repeat for another gate")
	cmd.Flags().StringVar(&reselect, "reselect", "", "move the item to this workflow (at its moved_state when the workflow has it, else its start state), when the rules now select it and its workflow has neither moved nor judged it; a client's own migrate placement alone is not a move; only the moves and gate runs since its latest migration count for a migrated item")
	if kind == "story" {
		cmd.Flags().StringVar(&owner, "owner", "", "hand the story over to this signed-in identity: a person's verb, run outside any agent session, by the story's owner (or anyone signed in, on an unowned story)")
	}
	asJSON = jsonFlag(cmd)
	return cmd
}

func preferJudges(vals []string, moving bool) (map[string]string, error) {
	if len(vals) == 0 {
		return nil, nil
	}
	if !moving {
		return nil, errors.New("--prefer-judge applies only with --status, to the gates of that move")
	}
	out := map[string]string{}
	for _, v := range vals {
		g, b, ok := strings.Cut(v, "=")
		g, b = strings.TrimSpace(g), strings.TrimSpace(b)
		if !ok || g == "" || b == "" {
			return nil, fmt.Errorf("--prefer-judge %q: want <gate>=<binding>", v)
		}
		if prev, dup := out[g]; dup {
			return nil, fmt.Errorf("--prefer-judge names gate %s twice (%s and %s); a gate has one preferred judge", g, prev, b)
		}
		out[g] = b
	}
	return out, nil
}

func ownerSetHelp(kind string) string {
	if kind != "story" {
		return ""
	}
	return `

--owner <identity> hands the story over. A story's owner is the signed-in
identity that created it; in a project bound to a satelle.dev team workspace
only the owner's sessions seat or perform it. The handover is a person's verb, run
from their own terminal outside any agent session (SATELLE_SESSION unset, no
--session), by the story's owner, or by anyone signed in on an unowned story;
anyone else is refused, naming the owner. It takes no other field flag and no
--status, and records an owner.changed event naming the new owner and who
made the handover.`
}

func setOwner(cmd *cobra.Command, kind, ref, to string, asJSON bool) error {
	var others []string
	cmd.Flags().Visit(func(fl *pflag.Flag) {
		if fl.Name != "owner" && fl.Name != "json" && fl.Name != sessionFlag && fl.Name != directoryFlag {
			others = append(others, "--"+fl.Name)
		}
	})
	if len(others) > 0 {
		return fmt.Errorf("--owner takes no other field flag and no --status, so the handover is one event (got %s)", strings.Join(others, ", "))
	}
	if err := kernel.OwnerSession(sessionFromEnv()); err != nil {
		return err
	}
	k, _, err := openKernel()
	if err != nil {
		return err
	}
	defer k.Close()
	it, err := getItem(k, kind, ref)
	if err != nil {
		return err
	}
	from := it.Owner
	moved, err := k.SetOwner(it.ID, to, actor(), sessionFromEnv())
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), moved)
	}
	if from == "" {
		from = "none"
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s: owner %s -> %s (by %s)\n", moved.ID, from, moved.Owner, strings.TrimSpace(k.Identity))
	return nil
}

func closeUnresolved(cmd *cobra.Command, k *kernel.Kernel, it item.Item, status, reason string, hasReason, asJSON bool) error {
	if !hasReason {
		if err := kernel.UnresolvedSession(sessionFromEnv()); err != nil {
			return err
		}
		return fmt.Errorf("%s's workflow %s does not resolve; a person moves it to a terminal state of its last committed definition with --status <state> --reason <text>", it.ID, reporeg.Literal(it.Workflow))
	}
	res, err := k.CloseUnresolved(it.ID, status, reason, actor(), sessionFromEnv())
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if err := reportTransition(out, res.TransitionResult, asJSON); err != nil || asJSON {
		return err
	}
	fmt.Fprintf(out, "%s: closed under workflow %s as last committed at %.12s; reason: %s\n", it.ID, reporeg.Literal(res.Workflow), res.Definition, reason)
	return nil
}

func reportTransition(w io.Writer, res kernel.TransitionResult, asJSON bool) error {
	if asJSON {
		if err := writeJSON(w, res); err != nil {
			return err
		}
	} else {
		for _, g := range res.Gates {
			fmt.Fprintf(w, "gate %-24s %-8s %s\n", g.Gate, g.Result, firstLine(g.Notes))
			if g.Warning != "" {
				fmt.Fprintf(w, "  warning: %s\n", g.Warning)
			}
		}
		if res.Moved {
			fmt.Fprintf(w, "%s: %s -> %s\n", res.Item.ID, res.From, res.To)
		}
		for _, s := range res.ReleasedGone {
			fmt.Fprintf(w, "%s: released the gone seat of session %s (its session has ended; state %s allows no tree edit)\n", res.Item.ID, s, res.From)
		}
		for _, s := range res.Released {
			fmt.Fprintf(w, "%s: released the seat of session %s\n", res.Item.ID, s)
		}
		for _, q := range res.Queued {
			printQueueOutcome(w, q)
		}
	}
	if res.Moved {
		return nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s did not move %s -> %s:", res.Item.ID, res.From, res.To)
	if r := res.Request; r != nil {
		fmt.Fprintf(&b, " waits on request %s (class %s) addressed to %s; satelle %s wait %s --for request:%s", r.ID, r.Class, r.Addressee.String(), res.Item.Kind, res.Item.ID, r.ID)
		return &exitError{code: ExitBlocked, msg: b.String()}
	}
	rejects, errs := res.Rejects(), res.Errors()
	if len(rejects) > 0 || len(errs) == 0 {
		b.WriteString(" rejected by")
		writeRefusals(&b, rejects)
	}
	if len(errs) > 0 {
		if len(rejects) > 0 {
			b.WriteString("\n ")
		}
		b.WriteString(" could not judge (error)")
		writeRefusals(&b, errs)
	}
	if h := res.Held; h != nil {
		writeHold(&b, res.Item, *h)
	}
	return &exitError{code: ExitBlocked, msg: b.String()}
}

const holdStop = "held for the operator: the driving session reports this hold and stops (satelle help workflows, Hold)"

func writeHold(b *strings.Builder, it item.Item, h item.Hold) {
	fmt.Fprintf(b, "\n%s held at %s after %d rejected rounds leaving %s", it.ID, it.Status, h.Rounds, h.State)
	for _, d := range h.Dissent {
		fmt.Fprintf(b, "\n  dissent: %s rejected %d of %d rounds; class %s in %d", d.Key(), d.Rejected, h.Rounds, d.Class, d.ClassRounds)
	}
	fmt.Fprintf(b, "\n  accepted: %s", orNone(h.Accepted))
	fmt.Fprintf(b, "\n%s", holdStop)
}

func dissentKeys(h item.Hold) string {
	var keys []string
	for _, d := range h.Dissent {
		keys = append(keys, d.Key())
	}
	return orNone(keys)
}

func orNone(xs []string) string {
	if len(xs) == 0 {
		return "none"
	}
	return strings.Join(xs, ", ")
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i] + " …"
	}
	return s
}

func attachCmd(kind string) *cobra.Command {
	var name, file, mediaType string
	cmd := &cobra.Command{
		Use:   "attach <id> --name N --file F",
		Short: "Attach a document to an item (recorded on the ledger)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			if args[0], err = resolveItem(k, kind, args[0]); err != nil {
				return err
			}
			var data []byte
			if file == "-" {
				data, err = io.ReadAll(cmd.InOrStdin())
			} else {
				data, err = os.ReadFile(file)
			}
			if err != nil {
				return err
			}
			if name == "" && file != "-" {
				name = filepath.Base(file)
			}
			if mediaType == "" && file != "-" {
				mediaType = mime.TypeByExtension(filepath.Ext(file))
			}
			a, err := k.Attach(args[0], name, data, mediaType, actor())
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "attached %s to %s (%d bytes, sha256 %s)\n", a.Name, args[0], a.Size, a.SHA256[:12])
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "attachment name (default: the file's base name)")
	cmd.Flags().StringVar(&file, "file", "", "file to attach; '-' reads stdin")
	cmd.Flags().StringVar(&mediaType, "type", "", "media type (default: from the file extension)")
	_ = cmd.MarkFlagRequired("file")
	return cmd
}

func recordCmd(kind string) *cobra.Command {
	var name, file, mediaType string
	cmd := &cobra.Command{
		Use:   "record <id> --file F",
		Short: "Record the operator's word on an item in an operator state (operator only)",
		Long: `record attaches the operator's word to an item whose current state is the
operator's (performer = { operator = "<type>" }): the file is recorded with the
state's declared type, marked as the operator's, and only such a record since
the item entered the state lets it leave. The operator runs it in their own
terminal with no session named (SATELLE_SESSION unset, no --session); it asks for the item id to be retyped on
the controlling terminal and never reads stdin. An agent session may not run it.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			if args[0], err = resolveItem(k, kind, args[0]); err != nil {
				return err
			}
			session := sessionFromEnv()
			if err := kernel.OperatorSession(session); err != nil {
				return err
			}
			it, typ, err := k.OperatorState(args[0])
			if err != nil {
				return err
			}
			data, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			if mediaType == "" {
				mediaType = mime.TypeByExtension(filepath.Ext(file))
			}
			if err := confirmOnTerminal(it.ID, it.Status, typ); err != nil {
				return err
			}
			a, err := k.RecordOperator(it.ID, name, data, mediaType, actor(), session)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "recorded the operator's %s on %s (%d bytes, sha256 %s)\n", typ, it.ID, a.Size, a.SHA256[:12])
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "attachment name (default: the state's declared type)")
	cmd.Flags().StringVar(&file, "file", "", "file to record")
	cmd.Flags().StringVar(&mediaType, "type-media", "", "media type (default: from the file extension, else text/markdown); the declared type is added as its type parameter")
	_ = cmd.MarkFlagRequired("file")
	return cmd
}

func attachmentsCmd(kind string) *cobra.Command {
	var asJSON *bool
	cmd := &cobra.Command{
		Use:   "attachments <id>",
		Short: "List an item's attachments",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, err := openReadKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			if args[0], err = resolveItem(k, kind, args[0]); err != nil {
				return err
			}
			atts, err := k.Cache.Attachments(args[0])
			if err != nil {
				return err
			}
			if *asJSON {
				if atts == nil {
					atts = []item.Attachment{}
				}
				return writeJSON(cmd.OutOrStdout(), atts)
			}
			for _, a := range atts {
				fmt.Fprintf(cmd.OutOrStdout(), "%-24s %-24s %8d  %s  %s\n", a.Name, a.MediaType, a.Size, a.At.Local().Format("2006-01-02 15:04"), a.SHA256[:12])
			}
			return nil
		},
	}
	asJSON = jsonFlag(cmd)
	return cmd
}

func attachmentCmd(kind string) *cobra.Command {
	var sha string
	cmd := &cobra.Command{
		Use:   "attachment <id> <name>",
		Short: "Print an attachment's body (the newest version, or --sha)",
		Long: `attachment prints the body of an item's attachment exactly as stored: the
newest version of the name, or the version whose sha256 is --sha (the full
sha256 or a unique hex prefix of at least 7 characters).`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, r, err := openReadRepo()
			if err != nil {
				return err
			}
			defer k.Close()
			if args[0], err = resolveItem(k, kind, args[0]); err != nil {
				return err
			}
			_, body, err := k.AttachmentBody(args[0], args[1], sha)
			if errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("%w\n%s", err, r.runtimeOrigin())
			}
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(body)
			return err
		},
	}
	cmd.Flags().StringVar(&sha, "sha", "", "the version: its sha256 or a unique prefix of at least 7 hex characters")
	return cmd
}

func seatCmd(kind string) *cobra.Command {
	var location, base string
	cmd := &cobra.Command{
		Use:   "seat <id>",
		Short: "Bind this session, at this worktree, to an item",
		Long: `seat binds a session at a location to an item. While the item's current
state's performer may change the tree, the edit gate allows the seated
session's edits at that location; a state that allows attachments only
(edits = "attachments") refuses every tree edit there, but for the one idle
fast-forward below. The session is --session <id> (the context hook prints it; it
defaults to $SATELLE_SESSION); the location defaults to local:<this worktree>.

The seat records the item's diff base: the commit its gates judge the change
from. It is HEAD on the item's first seat; a later seat keeps the base an
earlier seat recorded, unless --base names a branch, tag or commit (resolved
now, and it must be in HEAD's history). Seat a stacked branch with --base <the branch it
is stacked on> so its gates judge only its own change.

A base behind the item's base branch (the --base ref, else origin/main) is
judged from HEAD's merge base with that branch, so merging main into the
item's branch does not widen the diff.

For an item that targets a registered repository, --location local:<a linked
worktree of its checkout> seats the item at that worktree: its gates, its diff
and its edits then use the worktree, not the checkout, and its base is the
worktree's HEAD. One worktree holds one item's seats.

Binding releases other sessions' seats on the item that satelle classes gone
and whose recorded worktree no longer exists, and reports a gone seat whose
recorded location it cannot confirm is gone, which it keeps.

Seat prints how far behind origin/main (as last fetched) a seated linked
worktree is. When the worktree is idle (it holds no work: no commit
origin/main lacks and a clean tree), it also prints
git -C <worktree> merge --ff-only origin/main and the re-seat with
--base origin/main. The edit gate allows that one fast-forward in any state of
the item, when the merge is alone on its line and origin/main is the commit
origin's main holds; every other tree write stays refused where it is today.
Satelle makes no git write there: the seated session runs the merge.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, r, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			if args[0], err = resolveItem(k, kind, args[0]); err != nil {
				return err
			}
			session := sessionFromEnv()
			if session == "" {
				return errors.New("no session: pass --session <id>")
			}
			if location == "" {
				location = kernel.LocalLocation(r.Tree)
			}
			_ = seatlife.Resolve(config.GlobalDir(), session, procgroup.Ancestors(os.Getpid()), seatlife.Meta{})
			s, err := k.Seat(args[0], session, location, base, actor())
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "seated %s on %s at %s", s.Session, s.Item, s.Location)
			if s.Base != "" {
				fmt.Fprintf(cmd.OutOrStdout(), " (base %s)", short(s.Base))
			}
			fmt.Fprintln(cmd.OutOrStdout())
			released, kept, err := releaseVacatedSeats(k, s.Item, s.Session, actor())
			for _, v := range released {
				fmt.Fprintf(cmd.OutOrStdout(), "released the gone seat of session %s on %s: its worktree %s no longer exists\n", v.session, s.Item, v.path)
			}
			for _, v := range kept {
				fmt.Fprintf(cmd.OutOrStdout(), "kept the gone seat of session %s on %s: satelle cannot confirm local:%s is gone (%v)\n", v.session, s.Item, v.path, v.err)
			}
			printWorktreeRefresh(cmd.OutOrStdout(), kind, s)
			if err != nil {
				return fmt.Errorf("seated %s on %s, but %w", s.Session, s.Item, err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&location, "location", "", "local:<path>, remote:<node> or cloud:<url> (default: this worktree)")
	cmd.Flags().StringVar(&base, "base", "", "the commit the item's diff is judged from: a branch, tag or SHA, resolved now (default: the base an earlier seat recorded, else HEAD)")
	return cmd
}

func printWorktreeRefresh(w io.Writer, kind string, s item.Seat) {
	path, ok := strings.CutPrefix(s.Location, kernel.LocationLocal)
	if !ok {
		return
	}
	if linked, err := (gitfacts.Repo{Dir: path}).IsLinked(); err != nil || !linked {
		return
	}
	rf := hook.WorktreeRefresh(path)
	if rf.Why != "" || rf.Behind == 0 {
		return
	}
	if rf.Idle() {
		fmt.Fprintf(w, "worktree %s holds no work and is %d commits behind origin/main (as last fetched); refresh it with: git -C %s merge --ff-only origin/main\n", path, rf.Behind, path)
		fmt.Fprintf(w, "then record the refreshed base: satelle %s seat %s --base origin/main --session %s\n", kind, s.Item, s.Session)
		return
	}
	fmt.Fprintf(w, "worktree %s: its base is %d commits behind origin/main; it holds work of its own, so the edit gate refreshes it only in a state whose performer may change the tree\n", path, rf.Behind)
}

func releaseCmd(kind string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "release <id>",
		Short: "Release this session's seat on an item",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			if args[0], err = resolveItem(k, kind, args[0]); err != nil {
				return err
			}
			session := sessionFromEnv()
			if session == "" {
				return errors.New("no session: pass --session <id>")
			}
			if err := k.Release(args[0], session, actor()); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "released %s from %s\n", session, args[0])
			return nil
		},
	}
	return cmd
}

func performCmd(kind string) *cobra.Command {
	return &cobra.Command{
		Use:   "perform <id>",
		Short: "Dispatch the performer of the item's current state",
		Long: `perform dispatches the performer of the item's current state where its binding
is placed: here (local), on a node of a remote (remote:<id>, through the bound
project), or in a cloud session (cloud), whose branch 'collect' records.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, r, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			release, err := withRemote(k, r)
			if err != nil {
				return err
			}
			defer release()
			if args[0], err = resolveItem(k, kind, args[0]); err != nil {
				return err
			}
			res, err := k.Perform(cmd.Context(), args[0], actor())
			if res.Text != "" {
				fmt.Fprintln(cmd.OutOrStdout(), strings.TrimRight(res.Text, "\n"))
			}
			return err
		},
	}
}

func taskRunCmd() *cobra.Command {
	var asJSON *bool
	var base string
	cmd := &cobra.Command{
		Use:   "run <id>",
		Short: "Run a task once: create an execution over its input selection",
		Long: `run creates an execution over the task's input selection and records its
base: the commit the execution's diff is judged from, printed with the branch it
came from. Both come from the task's target checkout: the repo the task names,
else this repository. The base is that checkout's HEAD unless --base names a
branch, tag or SHA, resolved now in that checkout. A run worked on another branch
than the one it is cut on, such as a release worked on main, passes
--base <that branch>.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			if args[0], err = resolveItem(k, "task", args[0]); err != nil {
				return err
			}
			exec, rec, err := k.TaskRun(args[0], base, actor())
			if err != nil {
				return err
			}
			if *asJSON {
				return writeJSON(cmd.OutOrStdout(), struct {
					item.Item
					TaskRun kernel.TaskRunRecord `json:"task_run"`
				}{exec, rec})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s created (%s) over %d items", exec.ID, exec.Status, len(rec.Inputs))
			if exec.Base != "" {
				from := rec.BaseRef
				if from == "" {
					from = "detached HEAD"
				}
				fmt.Fprintf(cmd.OutOrStdout(), ", base %s (%s)", short(exec.Base), from)
			}
			fmt.Fprintln(cmd.OutOrStdout())
			for _, id := range rec.Inputs {
				fmt.Fprintf(cmd.OutOrStdout(), "  %s\n", id)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&base, "base", "", "the commit the execution's diff is judged from: a branch, tag or SHA, resolved now in the task's target checkout (default that checkout's HEAD)")
	asJSON = jsonFlag(cmd)
	return cmd
}

func gateResults(k *kernel.Kernel, id string) ([]gate.Result, error) {
	events, err := k.Ledger.Read(id)
	if err != nil {
		return nil, err
	}
	return kernel.GateRuns(events), nil
}

func writeRefusals(b *strings.Builder, gates []gate.Result) {
	for _, g := range gates {
		fmt.Fprintf(b, "\n  gate %s", g.Gate)
		if g.Binding != "" {
			fmt.Fprintf(b, " (%s)", g.Binding)
		}
		if n := strings.TrimSpace(g.Notes); n != "" {
			fmt.Fprintf(b, ":\n    %s", strings.ReplaceAll(n, "\n", "\n    "))
		}
	}
}
