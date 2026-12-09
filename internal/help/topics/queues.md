# Queues

A queue gathers items, and its trigger runs a task or a workflow over them.
A queue fires in one of three ways: inside the command that fills it, when an
enqueue reaches the trigger's minimum size; on `satelle queue fire`; or from
this machine's sync pass, when `[[wake]]` names it (see Wake). Any session may
fire a queue, at any time, normally the one whose item the queue holds.

## Declaring a queue

A queue is declared in a tracked file, `.satelle/queues/<name>.toml`, like a
workflow. The file is the queue's definition; the ledger keeps its members and
fires (`queue.added`, `queue.removed`, `queue.fired`) on the queue's chain.
This repo's `.satelle/queues/release.toml`:

    title = "Release queue: approved stories"
    id = "que_65bc4edc"   # optional: adopt a queue made before it had a file

    [filter]              # optional; without it, explicit adds only
    kind = "story"        # also status, tag, category, repo
    status = "approved"

    [trigger]             # optional; without it, the queue never fires
    task = "tas_42301d36" # or workflow = "<name>", exactly one
    base = "origin/main"  # the ref a run's base comes from
    min_size = 0          # 0 fires only on queue fire
    overlap = "refuse"    # or "allow": fire while earlier runs are open

- The name is the file's name (lower-case letters, digits, dashes). Every queue
  command takes it: `satelle queue show release --session <session>`.
- The queue's chain is `id` when set, keeping that queue's members and fire
  history, else `que_<name>`, created on first use. `satelle validate --session <session>` lists
  a pinned `id` or `[trigger] task` this repository's ledger does not hold
  (`queue_warnings` with `--json`), as a substrate copied from another
  repository would.
- An edit to the file applies on the next command. `satelle queue set` refuses
  the title, filter and trigger of a file-defined queue: edit the file.
- The chain mirrors the file, so a reader of the chain alone (a synced replica,
  satelle.dev) sees the definition. The genesis carries the title, filter and
  trigger; when the file's differ from the chain's, the next command appends
  one `item.updated` with all three (actor `satelle`, cause
  `queue file <path>`), and nothing when they agree. An absent `[filter]` or
  `[trigger]` is written as an empty value, meaning cleared: inputs `{}`, a
  trigger with neither `task` nor `workflow`.
- Only the repository's main checkout writes the mirror. A command in a linked
  git worktree reads its own file but appends nothing to the chain (neither the
  genesis nor an `item.updated`), so worktrees holding an older or newer file
  cannot flip the chain's definition. A new queue's commands there are refused
  until a command in the main checkout creates its chain. When git cannot say
  whether the checkout is linked, the command treats it as linked and writes
  nothing.
- A `que_<name>` chain gives way to the store's chain for that id whenever its
  local events past the fork point are only the file's mirror events: a chain
  the file wrote before this runtime's first ledger pull, or a mirror event
  written while another machine appended. Pull and sync replace it with the
  store's chain and mirror the file onto that. A fork with a local `queue add`
  or fire past that point is re-based onto the store's head when the store's
  events past the fork are only setting rewrites already on the local chain
  (mirror events whose title, inputs and trigger this runtime's chain already
  held), and is otherwise a conflict that
  `satelle ledger adopt <item> --session <session>` resolves.
- `repo = "<name>"` in `[filter]` keeps only items whose target is that
  repository (`self` for this one, also an item with no repo). It holds for
  filter matches and for explicit or state adds alike: an add of an item
  targeting another repository is reported and not queued, and an earlier add
  of one is not a member. Without `repo` the queue matches every repository.
- `satelle validate --session <session>` refuses an unknown key, a missing title, an empty
  `[filter]`, a `[filter]` repo that `.satelle/repos.toml` does not register,
  a trigger naming both or neither target, a negative `min_size`, an
  `overlap` other than `refuse` or `allow`, a trigger workflow that is not
  configured, and two files binding one chain.

`satelle queue create --session <session>` still makes a queue on the ledger alone (no file), for a
one-off or for an external producer:

    satelle queue create --title "Inbox" --input-kind story \
      --trigger-task tas_… --trigger-base origin/main --min-size 0 --session <session>
    satelle queue add <que> <id>... --session <session>      # explicit members
    satelle queue remove <que> <id>... --session <session>   # explicit members only
    satelle queue list [--json] --session <session>
    satelle queue show <que> [--json] --session <session>    # filter, trigger, members, last fire
    satelle queue fire <que> [--base ref] [--json] --session <session>

## Members

A queue's members are its explicit items (added with `queue add` or by a
workflow state, in add order), then every item its filter selects
(`--input-kind`, `--input-status`, `--input-tag`, `--input-category`: the same
selection a task's inputs use). The queue itself, the trigger's task and the
runs under either are never members. `queue remove` takes only explicit items;
a filter member leaves when the item or the filter changes
(the file's `[filter]`, or `satelle queue set <que> --input-… --session <session> | --clear-inputs`
for a queue with no file).

An explicit member lapses when its item moves on, so a fire never takes work
that is no longer ready:

- Added by a state's enqueue (cause `<workflow>:<from>-><to>`): it lapses once
  the item's status is no longer that state, e.g. an approved story sent back
  to in_progress, or moved to done.
- Added by hand or by an external producer (any other cause): it lapses when
  the item reaches a terminal state of its workflow. `queue add` refuses an
  item that is already terminal.

A lapsed member is not in `queue show`'s members and a fire does not take it;
`queue show` lists it under `lapsed (n)` as `left: <status>`. It stays a member
when the filter selects it. Entering the state again enqueues it again. The
ledger keeps its `queue.added`: a lapse is read from the item's status, not
recorded. A cause an external producer writes in the `x:y->z` shape is read
as a state cause. `queue remove` still clears a lapsed member.

An add with a cause that is neither empty nor a state cause is idempotent per
queue, item and cause: if the chain already records that item added with that
cause, before or after any fire, it is reported as already queued and nothing
is written, so a producer's retry never re-queues an item a run took. A
different cause adds again, and `queue add` (no cause) and a state's enqueue
keep re-adding after a fire.

## The trigger

`--trigger-task <tas>` starts an execution under that task, as `task run`
does; `--trigger-workflow <name>` starts an execution under the queue in that
workflow's start state. Either way the run's `task.run` record lists the
members it took, with the queue that fired it, and the queue's ledger records
`queue.fired` naming the run. A fire takes every member, so the explicit list
empties.

- `--min-size 0` fires only on `queue fire`, which any session may run,
  normally the one whose item the queue holds.
- `--min-size N` fires when an enqueue (`queue add`, or a transition into a
  state that enqueues) leaves the queue holding N or more members. The fire
  runs in that same command and process.
- `--trigger-base` is the ref a run's base comes from when `queue fire` gives
  no `--base` (default HEAD).

By default (`overlap = "refuse"`, or no `overlap`) a queue fires again only
after the last run reached a terminal state: while it is open `queue fire`
exits 2 naming it, and an enqueue that reaches the size reports the fire as
held and keeps the items queued.

With `overlap = "allow"` in the file's `[trigger]`, a fire starts a new run
while earlier runs are open, taking only the members no open run took; what an
open run took is read from that run's `task.run` record. An explicit
member an open run holds stays queued across the fire (`kept`), and `min_size`
counts only the members no open run holds. With nothing left to take the fire
starts nothing and exits 0. Only the file sets it; no runs of the queue share a
member.

While a fire's run has no `task.run` record yet (the fire is in flight, or its
process stopped before creating the run), every other fire and enqueue of that
queue holds: `queue fire` completes that fire's run, with its base from the
trigger's `base` and taking the members no other open run holds, then exits 2
asking to be re-run; an enqueue reports the fire as held.

Two processes firing at once are serialised by the queue's chain: the one that
loses exits 2 and creates nothing.

## Enqueue from a state

A workflow state can add every item entering it to queues, by name:

    [states.approved]
    enqueue = ["release"]

Each name must have a `.satelle/queues/<name>.toml` (`satelle validate --session <session>`), and
the queue must be open when the move is presented, or the move is refused
before any gate runs. The item is added (cause `<workflow>:<from>-><to>`)
after the move is recorded, and the trigger fires there when it fills. The
member lapses when the item leaves the state (see Members), and every entry
into the state adds it again.

## Where it shows

`satelle queue show` and satelled's Queues tab show each queue's filter,
trigger, members (added or by filter, with their status) and last fire with
its run's status; the tab updates live as items and runs move. A queue
created by an external producer (satelle-server turning an event into an item)
syncs like any item.

## Wake

A machine wakes a queue by naming it in its own `~/.satelle/config.toml`:

    [[wake]]
    project = "/path/to/repo"   # the project's main checkout
    queue = "release"           # the queue's name or id

The wake is off unless listed: a queue no `[[wake]]` names never fires from
the sync pass. It is machine-local, never tracked, so only the machine that
will operate the run wakes it. Each sync pass (`satelle ledger autosync --session <session>`,
every 30 seconds; a pass that would overlap another or follow a long one too soon starts nothing) reads it, with no restart; removing the entry turns it off.

For each queue listed for a project, the pass, after its seat fixes, fires the
queue as `satelle queue fire` does, with cause `wake` and actor
`satelle-sync.service`, and pushes the fire in the same pass (in a project
`satelle ledger follow --session <session>` is connected for, follow pushes it; see below). The fire only
records `queue.fired` and creates the run at its workflow's start state; the
wake moves, seats and dispatches nothing, and the run is operated by a session
on this machine. Name a queue in `[[wake]]` only once the procedure that
operates its runs can take a woken run. It fires:

- nothing when the queue has no members, and prints nothing;
- nothing while the last fire's run is open (unless overlap = "allow"),
  printing `<path>: wake <name>: held: …`;
- only where the ledger store is local or the whole pass was proven in sync
  with the store: one diverged, refused or unsynced item anywhere in the
  project holds every wake queue until the fork is resolved, because a fire
  reads the last run and every member candidate, not only the queue. Each held
  queue prints `<path>: wake <name>: not fired: not in sync with the store`;
  an unreached store wakes nothing. In a project `satelle ledger follow --session <session>` is
  connected for, the timer is the fallback that makes no store call: the fire
  takes follow's last good pass as its proof when no local write followed it,
  and follow pushes the fire on its next pass; after a later local write each
  queue holds and prints `<path>: wake <name>: not fired: a local write since
  follow's last good pass`; after a failed follow pass, until its next good
  one, it prints `<path>: wake <name>: not fired: no good follow pass since its
  last failed one`.

Any other refusal prints `<path>: wake <name>: not fired: <reason>`. A wake
never fails the pass. A woken run that is cancelled or ends closes the way for
the next pass to fire again.
