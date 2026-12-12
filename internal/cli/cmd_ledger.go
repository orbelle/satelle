package cli

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/bobmcallan/satelle/internal/hosted"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/kernel"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/ledgerrepl"
	"github.com/bobmcallan/satelle/internal/ledgerstore"
	"github.com/bobmcallan/satelle/internal/remote/provider"
	"github.com/bobmcallan/satelle/internal/workflow"
)

func ledgerCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ledger",
		Short: "Read, append to, verify and rebuild the ledger",
		Long: `The ledger is satelle's history of record: one append-only, hash-chained
JSONL file per item under the runtime directory. The sqlite cache is rebuilt
from it.

push, pull and status are the one replication surface: they replicate the
ledger to and from the [ledger] store (satelle.dev, a store command, or local),
by the same rules for every store. Installing or updating satelle starts
satelle ledger follow (satelle-follow.service), which owns sync: it runs the
same push, then pull, within seconds of a local write or a store change for
each satelle.dev-bound project. satelle-sync.timer (or the dev.satelle.sync
launch agent on macOS, every 30 seconds, each pass waiting a random offset of
up to 30 seconds before its first store call), where a pass that would overlap
another or follow a long one too soon starts nothing, is the fallback pass: it pushes and
pulls each project on this machine whose store is not local, and skips the
store work of a project follow is connected for, or whose server follow
records in backoff until that backoff period ends. A fork whose local events all commute with the store's newer events
(seat releases of this session, not beside a release or bind of the same
session, queue adds, request events, a new non-operator attachment past a
store item.transitioned or an item.updated without moved_state, and any local
event beside such an attachment) is re-based onto the store's head (a queue add passes a fire
only when the fire did not claim or keep its item; a request event, opened,
amended, noted, withdrawn, answered, actioned or assessed, passes
every store event but a request event of the same request, which is a
conflict save the store answer and note cases below; a store attachment.added by another session whose name is neither
on the shared chain up to the fork nor attached by a local event past it
passes every local event, a status transition included; one of a name
already on the chain up to the fork, such as a per-machine sweep result
re-attached on each run, passes every local event but a gate.start or a
gate.run, so it re-bases when no local gate ran past the fork and is a conflict
beside one; and one of a name a local event past the fork also attaches is
always a conflict; a store item.updated setting only title, body, criteria,
tags, category, parent, assignees or assignee passes every local event, a
status transition and a seat bind included, except a local item.updated
setting one of the same fields, which is a conflict whose line ends ": both
set <fields>"). A store request.answered or request.noted moves no status, seat or gate
outcome, so every local event but a queue add passes it, a status transition
and a gate run included, except a request event of the same request. Beside a
store request.answered, a local request.noted, a request.withdrawn timestamped
after the store's answer (the earlier act holds, so the request folds as
answered), and a request.answered with the same option and terminal proof (a
person's own act) pass. A request.answered whose proof is relayed, independent
or unverified, an answer with a different option, a withdrawal timestamped
before the store's answer, or a request.opened, amended, actioned or assessed
of that request is a conflict. One case passes: a local request.actioned of
that request passes a store request.answered that repeats the folded answer
of its request (the answer the shared chain folds for it, with the same
option, body, comment, answerer and proof, and no act) when the actioned
names that folded answer, since the request fold ignores such a repeat; any
other store answer beside a local actioned of that request is a conflict.
Beside a store request.noted, a local
request.noted, withdrawn or answered of that request passes, and any other
request event of that request is a conflict. A queue
fork whose store side holds only setting rewrites already on the local chain
(the queue file's item.updated events) is re-based too, a status transition
excepted; any other fork is a conflict, which adopt resolves for the items
named. See
'satelle help ledger-store'.`,
	}
	cmd.AddCommand(ledgerAppendCmd(), ledgerListCmd(), ledgerVerifyCmd(), ledgerRebuildCmd(), ledgerStoreTestCmd(), ledgerPushCmd(), ledgerPullCmd(), ledgerStatusCmd(), ledgerAdoptCmd(), ledgerAutosyncCmd(), ledgerFollowCmd())
	return cmd
}

func ledgerStoreTestCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "store-test",
		Short: "Prove the configured ledger store command against the adapter contract",
		Long: `Drive the external store command configured as
[ledger] store = { command = "...", args = ["..."] } through the adapter
contract: put-if-absent, get and list, and the error line. It creates and reads
keys under conformance/ only, prints one line per check, and exits 0 only when
every check passes. The contract has no delete, so each run's keys stay under
conformance/<run>/. See 'satelle help ledger-store'.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			spec := k.Settings.Ledger.Store
			c, err := storeCommand(k, spec, "store-test")
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			var failed []string
			for _, r := range ledgerstore.Conformance(cmd.Context(), c) {
				if r.OK {
					fmt.Fprintf(out, "ok    %s\n", r.Name)
					continue
				}
				failed = append(failed, r.Name)
				fmt.Fprintf(out, "FAIL  %s: %s\n", r.Name, r.Reason)
			}
			if len(failed) > 0 {
				return &exitError{code: ExitError, msg: fmt.Sprintf("store-test: %d of %d checks failed: %s",
					len(failed), ledgerstore.ConformanceChecks, strings.Join(failed, "; "))}
			}
			fmt.Fprintf(out, "store-test: %d checks passed against %s\n", ledgerstore.ConformanceChecks, spec.Command)
			return nil
		},
	}
}

func storeCommand(k *kernel.Kernel, spec ledgerstore.Spec, verb string) (ledgerstore.Command, error) {
	const only = "only an external store command ([ledger] store = { command = ..., args = [...] }) implements the adapter operations put-if-absent, get and list"
	if !spec.External() {
		if spec.Kind == "" {
			return ledgerstore.Command{}, &exitError{code: ExitError, msg: "satelle ledger " + verb + ": no [ledger] store is configured; " + only}
		}
		return ledgerstore.Command{}, &exitError{code: ExitError, msg: fmt.Sprintf("satelle ledger %s: [ledger] store is the built-in %q store, which implements no adapter operations; %s", verb, spec.Kind, only)}
	}
	path := spec.Command
	if strings.ContainsRune(path, '/') && !filepath.IsAbs(path) {
		path = filepath.Join(k.Dir, path)
	}
	return ledgerstore.Command{Path: path, Args: spec.Args, Dir: k.Dir,
		Withhold: []string{hosted.SessionTokenEnv, provider.EnvNodeToken}}, nil
}

func replicationFailure(verb string, res ledgerrepl.Result) error {
	if msg := replicationReason(verb, res); msg != "" {
		return &exitError{code: ExitError, msg: msg}
	}
	return nil
}

func replicationReason(verb string, res ledgerrepl.Result) string {
	if !res.Failed() {
		return ""
	}
	var parts []string
	if len(res.Diverged) > 0 {
		parts = append(parts, fmt.Sprintf("%d item(s) diverged from the store: %s", len(res.Diverged), strings.Join(res.DivergedItems(), ", ")))
	}
	if len(res.Refused) > 0 {
		parts = append(parts, fmt.Sprintf("%d item(s) refused: %s", len(res.Refused), strings.Join(res.Refused, "; ")))
	}
	return verb + ": " + strings.Join(parts, "; ")
}

func ledgerPushCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "push [<item>...]",
		Short: "Append each chain, and the blobs it references, to the ledger store",
		Long: `Append every item's chain (or only the named items') to the [ledger] store,
past what the store holds, and each blob a chain references (attachment bodies
and performer outputs) before the event that references it. The store is
satelle.dev, a store command, or local (see 'satelle help ledger-store'); with
no [ledger] store set it is satelle.dev while signed in and local otherwise.
With the local store push says so and makes no store or network call.

An event already in the store with the same hash is already there; a different
hash at a sequence is a divergence: that item's push stops there, naming the
item and sequence, other items continue, and push exits 1. A blob neither this
runtime nor the store holds is a gap: named, never fatal. A store's refusal of
one item (a read, an append or an attachment the store rejects) is named by
item, that item is left untouched, other items continue, and push exits 1. The
one refusal that is not a failure is the store's refusal of an item that moved
to another project (FailedPrecondition, "item <id> moved to project <slug>
(<project id>) as <item>"): push names it as moved with its target, leaves its
chain untouched, and does not exit 1 for it; later pushes skip it. A
store that cannot be reached or used ends the push with its cause and exit 1;
a rerun is safe.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			return withStore(out, out, "push", func(_ *kernel.Kernel, r *ledgerrepl.Replicator) error {
				res, err := r.Push(cmd.Context(), args...)
				if err != nil {
					return err
				}
				fmt.Fprintf(out, "push: %d event(s) and %d blob(s) written on %d item(s); %d blob gap(s)\n",
					res.Events, res.Blobs, res.Items, len(res.Gaps))
				return replicationFailure("push", res)
			})
		},
	}
}

func ledgerPullCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "pull [<item>...]",
		Short: "Bring the ledger store's chains and blobs into this runtime, verified",
		Long: `Read every chain the [ledger] store holds (or only the named items') and
append the events this runtime lacks, after verifying them against the hash
chain. Before appending, the store's event at the last sequence both chains
hold is compared, whatever their lengths. A chain that diverged is re-based
when every local event past the fork commutes with each of the store's newer
events: a seat release of this session, past any store event but a
seat.released or seat.bound of the same session, and a queue add, beside adds of other items or the same cause, removes of other items, seat
events, and a fire that neither claimed nor kept its item on a queue with no
input filter, and a request event (request.opened, amended, noted, withdrawn,
answered, actioned or assessed), beside every store event but a request event of the same request,
and every local event, a status transition included, beside a store
attachment.added by another session (as every store event past the fork is)
whose name is neither on the shared chain up to the fork nor attached by a
local event past it; a transition re-based past such attachments, answers or
notes, or past such a store item.updated, keeps a from that matches the
store's fold, since none of them moves a status. A store request.answered or request.noted moves no status, seat or gate
outcome, so every local event but a queue add passes it, a status transition
and a gate run included, except a request event of the same request. Beside a
store request.answered, a local request.noted, a request.withdrawn timestamped
after the store's answer (the earlier act holds, so the request folds as
answered), and a request.answered with the same option and terminal proof (a
person's own act) pass. A request.answered whose proof is relayed, independent
or unverified, an answer with a different option, a withdrawal timestamped
before the store's answer, or a request.opened, amended, actioned or assessed
of that request is a conflict. One case passes: a local request.actioned of
that request passes a store request.answered that repeats the folded answer
of its request (the answer the shared chain folds for it, with the same
option, body, comment, answerer and proof, and no act) when the actioned
names that folded answer, since the request fold ignores such a repeat; any
other store answer beside a local actioned of that request is a conflict.
Beside a store request.noted, a local
request.noted, withdrawn or answered of that request passes, and any other
request event of that request is a conflict. A store
attachment.added of a name already on the chain up to the fork, such as a
per-machine sweep result re-attached on each run, could supersede a body a
local gate judged or is judging: it is a conflict when a local event past the
fork is a gate.start or a gate.run, and is re-based past every other local
event when no local gate ran past the fork. One of a name a local event past
the fork also attaches is always a conflict.
A store item.updated setting only title, body, criteria, tags, category,
parent, assignees or assignee (not a migration's or a queue file's) moves no
status, seat or gate outcome, so every local event passes it, a status
transition, a seat bind and a gate run included, except a local item.updated
setting one of the same fields: that is a conflict, and its line ends
"(event <seq>): both set <fields>; nothing re-based, ...", naming the fields
both set.
A local attachment.added of a name not on the store chain, other than an
operator attachment (state scoped, so it conflicts), passes a store
item.transitioned and a store item.updated carrying no moved_state by another
session, so a handover note and a release of this session's seat re-base over
another session's update and move; a store item.updated carrying moved_state,
or a name already on the store chain, is a conflict.
A queue fork whose store side holds only setting rewrites
already on the local chain (the queue file's mirror item.updated events, each
setting a title, inputs and trigger this runtime's chain already held) is
re-based too, whatever this runtime's events past the fork, a status
transition excepted. Its events keep their ids, are re-linked onto the store's
head, and the next push writes them. Any other fork, a status transition past any other store
event (save such an attachment, answer, note or item.updated) and every other store request event of the same request included, is a conflict: pull names the item and both sides, re-bases nothing,
keeps this runtime's events for 'satelle ledger adopt', and exits 1. A fork at
event 0, or a chain that does not fold as an item, is refused with nothing
appended. A store chain that is a prefix of the local one is not a conflict: pull imports
nothing and the next push writes the rest. A named item the store does not
hold is refused. An item that arrives without a workflow is placed by this
repo's rules at its workflow's start state. A chain migrated through the
satelle MCP, whose latest item.updated carries moved_state, is placed too,
with or without a workflow: the workflow this repo's rules choose is stamped
and the item moves to moved_state when that names a state of that workflow,
else to the start state, which satelle doctor reports. An item whose repo is
a GitHub owner/name, or an origin URL, that names the canonical origin of
exactly one .satelle/repos.toml entry is read as that entry, so its part's
rules choose; the ledger keeps the value as written, and one matching no entry
or several is read as it is. An item whose repo, read that way, names no
repository .satelle/repos.toml registers, including an owner/name or origin
URL that several registered origins name, is not placed: pull writes nothing for it,
names it among the items that need a registered repo with the registered
repositories and their tags, and tries to place it again on every pull;
satelle <kind> get and list show it needs a registered repo until satelle
<kind> set <id> --repo <registered> stamps the workflow this repo's rules
choose for that repository, or a later pull places it once the repository is
registered. A chain this client
already placed after its moved_state event is left as it is, as is an item
with a workflow and no moved_state. With the local store pull says so and
makes no store or network call.

Then each blob a chain references and this runtime lacks is fetched and
checked against its sha256 before it is stored. One the store lacks, or holds
with other bytes, is a gap: named, never fatal. See 'satelle help
ledger-store'.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			return withStore(out, out, "pull", func(k *kernel.Kernel, r *ledgerrepl.Replicator) error {
				res, err := r.Pull(cmd.Context(), args...)
				if err != nil {
					return err
				}
				fmt.Fprintf(out, "pull: %d event(s) on %d item(s) and %d blob(s); %d blob gap(s)\n",
					res.Events, res.Items, res.Blobs, len(res.Gaps))
				if len(res.Rebased) > 0 {
					fmt.Fprintf(out, "Re-based %d item(s) onto the store's head: %s.\n", len(res.Rebased), strings.Join(res.Rebased, ", "))
				}
				if len(res.Placed) > 0 {
					fmt.Fprintf(out, "Placed %d item(s) by this repo's rules.\n", len(res.Placed))
				}
				if len(res.Unplaced) > 0 {
					fmt.Fprintf(out, "%d item(s) awaiting placement were not placed (local events unpushed or the store kept moving): %s; push, then pull again\n",
						len(res.Unplaced), strings.Join(res.Unplaced, ", "))
				}
				if len(res.NeedsRepo) > 0 {
					fmt.Fprintf(out, "%d item(s) target a repo .satelle/repos.toml does not register and were not placed: %s (registered: %s); set one with satelle <kind> set <id> --repo <name>\n",
						len(res.NeedsRepo), strings.Join(res.NeedsRepo, ", "), k.Repos.TargetsText())
				}
				return replicationFailure("pull", res)
			})
		},
	}
}

func ledgerStatusCmd() *cobra.Command {
	var asJSON *bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Compare each item's chain with the ledger store's",
		Long: `Compare every local chain and every chain the [ledger] store holds, by the
rules push and pull use, and print one row per item: in sync, ahead (push
appends), behind (pull appends), diverged at <seq> (followed by ": both set
<fields>" when an item.updated on each side past the fork sets the same field,
or by ": both seated: this runtime's session <s> (harness <h>, machine <m>, last
event <kind> at <seq>), the store's session <s> (...)" when each side past the
fork holds a seat.bound by a different session; when both hold it reads
": both set <fields>; both seated: ..."), local only or store only.
It writes nothing and exits 0. With the local store it says so and makes no
store or network call.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out, header := cmd.OutOrStdout(), cmd.OutOrStdout()
			if *asJSON {
				out, header = cmd.ErrOrStderr(), nil
			}
			return withStore(out, header, "status", func(_ *kernel.Kernel, r *ledgerrepl.Replicator) error {
				rows, err := r.Status(cmd.Context())
				if err != nil {
					return err
				}
				if *asJSON {
					if rows == nil {
						rows = []ledgerrepl.ItemStatus{}
					}
					return writeJSON(cmd.OutOrStdout(), rows)
				}
				tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
				fmt.Fprintln(tw, "ITEM\tLOCAL\tSTORE\tSTATE")
				for _, row := range rows {
					fmt.Fprintf(tw, "%s\t%d\t%d\t%s\n", row.Item, row.Local, row.Store, row.State)
				}
				return tw.Flush()
			})
		},
	}
	asJSON = jsonFlag(cmd)
	return cmd
}

func ledgerAdoptCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "adopt <item>...",
		Short: "Take the store's chain for a diverged item, setting this runtime's events aside",
		Long: `For each named item whose chain diverged from the [ledger] store's, write
this runtime's events from the fork point on to a file under the runtime's
forks/ directory, then replace the local chain with the store's, verified, and
reset that item's cache. It prints each file it wrote and lists the events set
aside by sequence and kind. It never merges.

Each set-aside event is marked re-appliable or not re-appliable, with the
reason. An event is re-appliable when it is an attachment the store did not
attach by that name, or an item.updated that sets only descriptive fields the
store did not set past the fork, and 'satelle <kind> attach' or 'satelle <kind>
set' can write it exactly; clearing a field counts, but clearing criteria, a
body of '-', a list set would normalise, an attachment with no media type and
an attachment with a blank name do not. Under each re-appliable event adopt
prints, indented, the command that re-applies it on the store's head, and after
the events how many of them are re-appliable. It runs none of them; the forks
file still holds every event in full.

Only named items are adopted. An item that is in sync, ahead, behind, local
only or store only is refused, and when any named item is refused nothing is
written for any of them. With no item named it refuses, naming the items that
diverged. With the local store it says so and makes no store or network call.
See 'satelle help ledger-store'.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			return withStore(out, out, "adopt", func(_ *kernel.Kernel, r *ledgerrepl.Replicator) error {
				if len(args) == 0 {
					diverged, err := r.Divergent(cmd.Context())
					if err != nil {
						return err
					}
					if len(diverged) == 0 {
						return &exitError{code: ExitError, msg: "ledger adopt: name the item(s) to adopt; no item has diverged from the store"}
					}
					return &exitError{code: ExitError, msg: "ledger adopt: name the item(s) to adopt; diverged from the store: " + strings.Join(diverged, ", ")}
				}
				done, res, err := r.Adopt(cmd.Context(), args)
				if err != nil {
					return err
				}
				if res.Failed() {
					return replicationFailure("adopt", res)
				}
				fmt.Fprintf(out, "adopt: %d item(s) adopted; local events set aside in %d file(s)\n", len(res.Adopted), len(done))
				return nil
			})
		},
	}
}

func short(h string) string {
	if h == "" {
		return "-"
	}
	return ledger.ShortHash(h)
}

func ledgerAppendCmd() *cobra.Command {
	var kind, payload string
	cmd := &cobra.Command{
		Use:   "append <item> --kind K [--payload JSON]",
		Short: "Append an event to an item's chain (carried, never read by satelle)",
		Long: `Append an event of a kind satelle carries but never reads. The kinds satelle
reads (its item, seat, attachment and request events, such as
item.transitioned, attachment.added, request.opened, request.amended,
request.withdrawn, request.noted, request.answered, request.actioned and
request.assessed) are refused: only satelle's own verbs, and satelled's gRPC
answer call, write them.

Every event carries the writer's origin in its payload (machine id, worker
role, harness when detected, worktree); satelle sets it, and a payload naming
origin is refused. The origin is provenance for tracing faults, not an
authorisation fact: the role is reported by the writing process itself.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			if _, err := k.Get(args[0]); err != nil {
				return err
			}
			if strings.TrimSpace(kind) == "" {
				return fmt.Errorf("--kind is required")
			}
			if item.Folded(kind) {
				return fmt.Errorf("satelle ledger append carries kinds satelle never reads; %s is written only by satelle's own verbs", kind)
			}
			var p any
			if payload != "" {
				var raw json.RawMessage
				if err := json.Unmarshal([]byte(payload), &raw); err != nil {
					return fmt.Errorf("--payload is not JSON: %w", err)
				}
				if err := payloadObject(raw); err != nil {
					return err
				}
				p = raw
			}
			e, err := k.Ledger.Append(args[0], kind, actor(), p)
			if err != nil {
				return err
			}
			if err := k.Cache.SyncItem(k.Ledger, args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s %s %s\n", e.ID, e.Item, e.Kind)
			return nil
		},
	}
	cmd.Flags().StringVar(&kind, "kind", "", "event kind")
	cmd.Flags().StringVar(&payload, "payload", "", "JSON payload")
	return cmd
}

func payloadObject(raw json.RawMessage) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return fmt.Errorf("--payload must be a JSON object")
	}
	for k := range m {
		if strings.EqualFold(k, ledger.OriginKey) {
			return fmt.Errorf("--payload must not carry %q: satelle records the writer's origin itself", ledger.OriginKey)
		}
	}
	return nil
}

func ledgerListCmd() *cobra.Command {
	var kind string
	var asJSON *bool
	cmd := &cobra.Command{
		Use:   "list [item]",
		Short: "List events: one item's chain, or every item's by time",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			id := ""
			if len(args) == 1 {
				id = args[0]
			}
			events, err := k.Cache.Events(id, kind)
			if err != nil {
				return err
			}
			if *asJSON {
				if events == nil {
					events = []ledger.Event{}
				}
				return writeJSON(cmd.OutOrStdout(), events)
			}
			for _, e := range events {
				fmt.Fprintf(cmd.OutOrStdout(), "%s  %-14s %-20s %-12s %s\n",
					e.At.Local().Format("2006-01-02 15:04:05"), e.Item, e.Kind, e.Actor, compact(e.Payload))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&kind, "kind", "", "only this kind")
	asJSON = jsonFlag(cmd)
	return cmd
}

func compact(p json.RawMessage) string {
	s := strings.Join(strings.Fields(string(p)), " ")
	if len(s) > 160 {
		s = s[:157] + "..."
	}
	return s
}

func ledgerVerifyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "verify",
		Short: "Verify every item's hash chain and the blobs the chains reference",
		Long: `Verify every item's hash chain, then check that this runtime holds every blob
a chain references (attachment bodies and performer outputs) intact, printing
one gap line per missing or corrupt blob with its item, event and sha256.

Exit codes:
  0  every chain is intact and every referenced blob is held
  1  a chain is broken (or the ledger could not be read)
  3  every chain is intact but a referenced blob is missing or corrupt: a
     pipeline can gate on it until a later pull fills the gap`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			if err := k.Ledger.Verify(); err != nil {
				return err
			}
			items, err := k.Ledger.Items()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			gaps := 0
			for _, item := range items {
				events, err := k.Ledger.Read(item)
				if err != nil {
					return err
				}
				gs, err := k.Ledger.BlobGaps(item, kernel.BlobRefs(events))
				if err != nil {
					return err
				}
				for _, g := range gs {
					fmt.Fprintln(out, g)
				}
				gaps += len(gs)
			}
			if gaps == 0 {
				fmt.Fprintf(out, "ledger verified: %d chains intact\n", len(items))
				return nil
			}
			fmt.Fprintf(out, "ledger verified: %d chains intact; %d blob gap(s)\n", len(items), gaps)
			return &exitError{code: ExitBlobGaps, msg: fmt.Sprintf("ledger verify: %d blob gap(s): a chain references a blob this runtime does not hold intact", gaps)}
		},
	}
}

func ledgerRebuildCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rebuild",
		Short: "Drop the cache and rebuild it from the ledger",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			if err := k.Cache.Rebuild(k.Ledger); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "cache rebuilt from the ledger")
			return nil
		},
	}
}

func workflowCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "workflow", Short: "Show the configured workflows"}
	var asJSON *bool
	show := &cobra.Command{
		Use:   "show [name]",
		Short: "Show a workflow's states, transitions and gates (default: the default workflow)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			name := k.Rules.Default
			if len(args) == 1 {
				name = args[0]
			}
			w, ok := k.Workflows[name]
			if !ok {
				names := make([]string, 0, len(k.Workflows))
				for n := range k.Workflows {
					names = append(names, n)
				}
				sort.Strings(names)
				return fmt.Errorf("no workflow %q (have: %s)", name, strings.Join(names, ", "))
			}
			if *asJSON {
				return writeJSON(cmd.OutOrStdout(), workflowJSON(w))
			}
			v := buildRoute(w, item.Item{Workflow: w.Name}, nil)
			v.Item = w.File
			out := cmd.OutOrStdout()
			printRoute(out, v)
			if len(w.Gates) > 0 {
				fmt.Fprintln(out, "\ngates")
				for _, n := range sortedGateNames(w) {
					g := w.Gates[n]
					judges := strings.Join(g.Judges(), ", ")
					if judges == "" {
						judges = "check"
					}
					fmt.Fprintf(out, "  %-24s skill %-20s by %s", n, g.Skill, judges)
					if len(g.Paths) > 0 {
						fmt.Fprintf(out, "  paths %s", strings.Join(g.Paths, " "))
					}
					if g.Trigger != "" {
						fmt.Fprintf(out, "  trigger %s", g.Trigger)
					}
					if g.Carry {
						fmt.Fprint(out, "  carry")
					}
					if g.Timeout != "" {
						fmt.Fprintf(out, "  timeout %s", g.Timeout)
					}
					if limit, ok := g.DiffBound(); ok {
						fmt.Fprintf(out, "  diff_max_bytes %d", limit)
					}
					fmt.Fprintln(out)
				}
			}
			return nil
		},
	}
	asJSON = jsonFlag(show)
	cmd.AddCommand(show, workflowSelectCmd())
	return cmd
}

func workflowSelectCmd() *cobra.Command {
	var kind, category string
	var tags []string
	var asJSON *bool
	cmd := &cobra.Command{
		Use:   "select --kind K [--tag T]... [--category C]",
		Short: "Print the workflow and start state the rules choose for a kind, tags and category",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(kind) == "" {
				return fmt.Errorf("--kind is required")
			}
			k, _, err := openKernel()
			if err != nil {
				return err
			}
			defer k.Close()
			name, start, err := k.WorkflowFor(item.Item{Kind: kind, Tags: tags, Category: category})
			if err != nil {
				return err
			}
			if *asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"workflow": name, "start": start})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s %s\n", name, start)
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&kind, "kind", "", "the item kind (required)")
	fl.StringArrayVar(&tags, "tag", nil, "a tag (repeatable)")
	fl.StringVar(&category, "category", "", "the category")
	asJSON = jsonFlag(cmd)
	return cmd
}

func sortedGateNames(w *workflow.Workflow) []string {
	out := make([]string, 0, len(w.Gates))
	for n := range w.Gates {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func workflowJSON(w *workflow.Workflow) map[string]any {
	return map[string]any{"name": w.Name, "file": w.File, "states": w.States, "gates": w.Gates, "transitions": w.Transitions}
}
