# Ledger store adapters

A ledger store is where a repo's ledger replicates off the machine.
`satelle ledger push --session <session>`, `satelle ledger pull --session <session>` and `satelle ledger status --session <session>` are
the one replication surface, with the same rules for every store.

## Choosing the store

Configure it in `satelle.toml`:

    [ledger]
    store = "satelle.dev"     # satelle.dev, built in
    store = "local"           # no replication
    store = { command = "satelle-store-azure", args = ["--account", "...", "--container", "..."] }

- `"satelle.dev"` replicates to the project this repo is bound to
  (`satelle project bind`), through satelle-server's Chain and Attachment
  services. It needs a sign-in (`satelle login --session <session>`) and a binding; unbound,
  push, pull and status exit 1 naming both ways out.
- `"local"` replicates nothing: push, pull and status say
  `ledger store is local` and make no store or network call.
- A table names an external command that implements the adapter contract
  below; satelle links no vendor storage SDK. A command path holding a `/`
  that is not absolute is relative to the working tree; a bare name is looked
  up on `PATH`. `args` is optional: an adapter can take its settings from its
  own environment instead.

With no `[ledger] store` set, the store is `satelle.dev` while signed in
(`SATELLE_TOKEN`, or a stored `satelle login --session <session>`) and `local` otherwise. Any
other value is refused when the configuration loads, naming `[ledger] store`.

The local runtime stays the working copy: only push, pull and status, and
the automatic pass, resolve `[ledger] store` or contact the store (store-test
reads it only to check a configured command). No hook, gate, story or ledger read waits on it,
so they work with the store unreachable.

## The adapter contract (what an external store command implements)

satelle runs the command once per operation, with the configured args, then the operation and its operands; credentials come from the command's own environment (for Azure, the managed identity), never from satelle.

- `put-if-absent <key>`: reads the object body on stdin. Exit 0 = created. Exit 3 = an object with that key already exists, and it prints that object's body to stdout so satelle can compare. Anything else is an error.
- `get <key>`: writes the body to stdout. Exit 0 = found. Exit 4 = no such key.
- `list <prefix> [<after-key>]`: prints the keys under the prefix, one per line, sorted, starting after `<after-key>` when given. Exit 0, including when there are none.
- Errors: exit 1 for a transient failure (satelle may retry), and exit 2 for a permanent one (bad config, access denied). Either way the command prints one line to stderr, `error: <code>: <message>`, where `<code>` is one of `auth`, `not-found`, `conflict`, `unavailable`, `invalid`. satelle shows that line as the cause and never prints the command's environment.
- Keys are ASCII `[A-Za-z0-9._/-]`, at most 512 bytes; bodies are at most 64 MiB.
- satelle ships a conformance test the adapter author can run: `satelle ledger store-test --session <session>` drives these operations against the configured store (it creates and reads keys under a `conformance/` prefix only).

Three rules complete it:

- An operation the command does not know is a permanent error: exit 2 with
  code `invalid` (`error: invalid: unknown operation <op>`).
- `list` sorts in byte order, as `LC_ALL=C sort` does, and compares keys as
  strings even when they look numeric: `1 < 1.0 < 102 < 12 < 1e2`. A prefix is
  a plain string prefix (`p/` lists `p/a`, not `pa`), and `<after-key>` is
  exclusive.
- `store-test` leaves its keys under `conformance/<run>/`, one fresh run prefix
  per run (`conformance/<UTC yyyymmddThhmmssZ>-<8 hex>/`), because the
  contract has no delete.

## How satelle runs the command

- The argv is `<command> <args...> <operation> <operands...>`, executed
  directly with no shell, in the working tree. Stdin carries the body for
  `put-if-absent` and is empty for the other operations.
- The environment is satelle's own, passed through with nothing added, minus
  satelle's credentials `SATELLE_TOKEN` and `SATELLE_NODE_TOKEN`. An adapter
  can therefore read its own settings (an account, a container) from its
  environment, and `args` may be omitted:
  `store = { command = "satelle-store-azure" }`.
- satelle checks every key operand (the key, the list prefix and the
  after-key) and the body against the limits before it runs the command, and
  refuses one outside them naming the limit.
- An operation is bounded to 5 minutes; a timeout counts as transient. Stdout
  above 64 MiB, an exit code the operation does not define, a `list` line that
  is not a key under the prefix, out of order, repeated or not after the
  after-key, and an exit 1 or 2 with no `error:` line are each a broken
  contract. A command ended by a signal is a broken contract too; the error
  names the signal, the command's pid and its process group. The cause line is
  the last stderr line matching
  `^error: (auth|not-found|conflict|unavailable|invalid): .+$`; satelle shows
  only that line, never the rest of stderr or stdout.

## Proving an adapter

    satelle ledger store-test --session <session>

runs eight checks against the configured command, one line each (`ok    <check>`
or `FAIL  <check>: <reason>`), and exits 0 only when every check passes; it
exits 1 naming the failed checks otherwise. The checks, in order:

1. list of a prefix with no keys is empty
2. get reports a missing key
3. put-if-absent creates a new key
4. put-if-absent refuses an existing key and returns its body
5. get returns a present key's body
6. list returns the keys under a prefix, sorted
7. list starts after <after-key>
8. an error prints error: <code>: <message>

The first two run before anything is written, so a store that has never been
written is exercised too. store-test checks only a configured store
command: it never resolves the default, so with no `[ledger] store` (even
while signed in) or a built-in store named, it makes no store or server call
and exits 1, because only a store command implements the adapter operations.

The reference adapter `adapters/satelle-store-fs` in satelle's repository is a
POSIX sh implementation over a directory:

    [ledger]
    store = { command = "/path/to/satelle-store-fs", args = ["--root", "/path/to/dir"] }

## Push, pull and status

    satelle ledger push [<item>...] --session <session>
    satelle ledger pull [<item>...] --session <session>
    satelle ledger status [--json] --session <session>

replicate every item's chain, or only the named items', to and from the store.
An ephemeral container's ledger survives it: push before it exits, pull into
the next fresh runtime. Each verb first names the store (`ledger store:
satelle.dev project <id> at <server>` or `ledger store: command <path>`).

The rules are the same for every store:

- Push appends each local chain past what the store holds, every blob the new
  events reference first. Events the store already holds with the same hashes
  are already there; a different hash at a sequence is a divergence,
  `diverged: <item> at event <seq>: ...; not pushed past it`, that item's push
  stops, other items continue, and push exits 1. A store chain that already
  extends the local one needs nothing. A store's refusal of one item (a read,
  an append or an attachment the store rejects) is named by item, that item is
  left untouched, other items continue, and push, pull or the pass exits 1;
  only a store that cannot be reached or used ends them. The one refusal that
  is not a failure is the store's refusal of an item that moved to another
  project (`FailedPrecondition`, `item <id> moved to project <slug>
  (<project id>) as <item>`): push names it, `moved: <item> moved to project
  <slug> (<project id>) as <item>; not pushed, left untouched`, leaves its
  chain untouched, remembers the move in `<runtime>/moved/<item>.json`, and
  does not exit 1 for it. An item whose pulled chain carries
  `moved_to_project` and `moved_to_item` is moved the same way. Later pushes
  and passes skip a moved item without naming it as refused again (a push
  that names it says it was skipped), `satelle <kind> get` and `list` show it
  as moved with its target project and item, and `satelle <kind> set` refuses
  it and appends nothing. A rerun is safe:
  every append is conditional.
- Pull compares the store's event at the last sequence both chains hold,
  whatever their lengths, and finds the fork point when it differs. A chain
  that forked past event 0, in a longer, an equal-length or a shorter store
  chain, is re-based when every local event past the fork commutes with each of
  the store's newer events, judged on the store's chain up to that event: a
  seat release of this session, past any store event but a `seat.released` or
  `seat.bound` of the same session, and a queue add,
  beside adds of other items or of the same cause, removes of other items, seat
  events, and a fire that neither claimed nor kept its item on a queue with no
  input filter, and a request event (`request.opened`, `request.amended`,
  `request.noted`, `request.withdrawn`, `request.answered` or
  `request.actioned`), beside every
  store event but a request event of the same request, and every local event,
  a status transition included, beside a store `attachment.added` by another
  session (as every store event past the fork is) whose name is neither on the
  shared chain up to the fork nor attached by a local event past it; a
  transition re-based past such attachments, answers or notes, or past such a
  store `item.updated`, keeps a `from` that matches the store's fold, since
  none of them moves a status.
  A store `item.updated` setting only title, body, criteria, tags, category,
  parent, assignees or assignee (not a migration's, carrying `moved_state`, or
  a queue file's) moves no status, seat or gate outcome, so every local event
  passes it, a status transition, a seat bind and a gate run included, except
  a local `item.updated` setting one of the same fields: that is a conflict
  whose line names the fields both set (below).
  A local `attachment.added` of a name not on the store chain, other than an
  operator attachment (state scoped, so it conflicts), passes a store
  `item.transitioned` and a store `item.updated` carrying no `moved_state` by
  another session, so a handover note and a release of this session's seat
  re-base over another session's update and move; a store `item.updated`
  carrying `moved_state`, or a name already on the store chain, is a conflict.
  A store `request.answered` or `request.noted` moves no status, seat or gate
  outcome, so every local event but a queue add passes it, a status transition
  and a gate run included, except a request event of the same request. Beside a
  store `request.answered`, a local `request.noted`, a `request.withdrawn` timestamped
  after the store's answer (the earlier act holds, so the request folds as
  answered), and a `request.answered` with the same option and terminal proof (a
  person's own act) pass. A `request.answered` whose proof is relayed, independent
  or unverified, an answer with a different option, a withdrawal timestamped
  before the store's answer, or a `request.opened`, amended, actioned or assessed
  of that request is a conflict. One case passes: a local `request.actioned` of
  that request passes a store `request.answered` that repeats the folded answer
  of its request (the answer the shared chain folds for it, with the same
  option, body, comment, answerer and proof, and no act) when the actioned
  names that folded answer, since the request fold ignores such a repeat; any
  other store answer beside a local actioned of that request is a conflict.
  Beside a store `request.noted`, a local
  `request.noted`, withdrawn or answered of that request passes, and any other
  request event of that request is a conflict. A store
  `attachment.added` of a name already on the chain up to the fork, such as a
  per-machine sweep result re-attached on each run, could supersede a body a
  local gate judged or is judging: it is a conflict when a local event past
  the fork is a `gate.start` or a `gate.run`, and is re-based past every other
  local event when no local gate ran past the fork. One of a name a local
  event past the fork also attaches is always a conflict. Its events keep their ids and content and are re-linked onto
  the store's head, `rebased: <item>: ...`; nothing is set aside, and the next
  push (or the same automatic pass) writes them. A queue fork whose store side
  holds only setting rewrites already on the local chain is re-based too, the
  same way, whatever this runtime's events past the fork, a status transition
  excepted: every store event past the fork is a queue file's mirror
  `item.updated` (actor `satelle`, cause `queue file <path>`) setting the
  title, inputs and trigger to values this runtime's chain already held after
  one of its own events. Any other fork, a status
  transition past any other store event (save such an attachment, answer,
  note or `item.updated`) and every other store request event
  of the same request included, is a
  conflict, `conflict: <item> at event <seq>: this
  runtime's <kind or transition> does not commute with the store's <kind or
  transition> (event <seq>); nothing re-based, ...`, or, for two
  `item.updated` events setting one field, `... the store's item.updated
  (event <seq>): both set <fields>; nothing re-based, ...`: one such event leaves the
  whole tail un-re-based, this runtime's events are kept for adopt (below), and
  pull exits 1. A fork at event 0, or a chain that does not fold as
  an item, is refused, `diverged: <item> at event <seq>: ...; nothing
  appended`, nothing is appended to it, and pull exits 1. The other exception
  to that refusal is a fork whose local
  events from the fork point on are all a queue file's mirror events (actor
  `satelle`, cause `queue file <path>`): a chain written before the first pull,
  or one whose only local events past the store's are mirror events written
  while another machine appended. It is not refused: the store's chain replaces
  it, `adopted: <item>: ...`, provided the chain the store serves keeps the
  shared prefix, then the file is mirrored onto it as one `item.updated` when
  they differ. A fork with any other local event past the fork point is
  re-based or reported as a conflict as above. A store chain that is a prefix of the
  local one, for a pull of every item or of one, is not a conflict: pull
  imports nothing, exits 0, and the next push writes the rest. New events are
  verified with the local chain before any is appended; one that does not
  verify refuses its item. A named item the store does not hold is refused.
  An item that arrives without a workflow (created by satelle-server) is
  placed by this repo's rules at its workflow's start state, on the store
  first. A chain migrated through the satelle MCP, whose latest `item.updated`
  carries `moved_state`, is placed too, with or without a workflow: the
  workflow this repo's rules choose is stamped (an item whose repo is a GitHub
  owner/name, or an origin URL, that names the canonical origin of exactly one
  `.satelle/repos.toml` entry is read as that entry, so its part's rules
  choose; the ledger keeps the value as written, and one matching no entry or
  several is read as it is), and the item moves to
  `moved_state` when that names a state of that workflow, else to the start
  state, which the moved check of `satelle doctor --session <session>` reports
  until the owner moves it
  (`satelle <kind> set <id> --status <state> --session <session>`). Placement records
  `item.updated {workflow}` then `item.transitioned {from, to}`, by actor
  `satelle`, on the store first. A chain this client already placed after its
  `moved_state` event is left as it is, as is an item with a workflow and no
  `moved_state`. An item whose repo, read that way, names no repository
  `.satelle/repos.toml` registers, including an owner/name or origin URL that
  several registered origins name, is not placed: pull writes nothing for it, names
  it among the items that need a registered repo with the registered
  repositories and their tags, and placement is tried again on every pull;
  `satelle <kind> get` and `list` show it needs a registered repo until
  `satelle <kind> set <id> --repo <registered> --session <session>` stamps the
  workflow this repo's rules choose for that repository, or a later pull
  places it once the repository is registered.
- Status prints one row per item, `ITEM LOCAL STORE STATE`, the event counts
  and `in sync`, `ahead`, `behind`, `diverged at <seq>` (followed by
  `: both set <fields>` when an `item.updated` on each side past the fork sets
  the same field, or by
  `: both seated: this runtime's session <s> (harness <h>, machine <m>, last event <kind> at <seq>), the store's session <s> (...)`
  when each side past the fork holds a `seat.bound` by a different session;
  when both hold it reads `: both set <fields>; both seated: ...`), `local only`,
  `store only` or `moved to project <slug> as <item>`. It writes nothing and exits 0.
- Adopt, `satelle ledger adopt <item>... --session <session>`, resolves a fork pull refuses or
  reports as a conflict, for the named items only. For each named item whose chain diverged it writes this
  runtime's events from the fork point on, verbatim, to
  `<runtime>/forks/<item>.<seq>.<stamp>.jsonl` and lists them by sequence and
  kind, then takes the store's chain, verified, in place of the local one and
  resets that item's cache. It never merges. A named item that is in sync,
  ahead, behind, local only or store only is refused, and then nothing is
  written for any named item. With no item named it refuses, naming the items
  that diverged. A queue item's file is mirrored onto the adopted chain by the
  next satelle command when they differ, as one `item.updated` the next push
  sends.
  Each set-aside event is marked `re-appliable` or `not re-appliable: <reason>`.
  An event is re-appliable when it is an attachment the store did not attach by
  that name, or an `item.updated` that sets only descriptive fields the store
  did not set past the fork, and `satelle <kind> attach` or `satelle <kind> set`
  can write it exactly. Clearing a field counts; clearing criteria, a body of
  `-`, a list `set` would normalise, an attachment with no media type and an
  attachment with a blank name do not. Under each re-appliable event adopt
  prints, indented, the command that re-applies it on the store's head, and
  after the events `re-apply: <n> of <m> set-aside event(s) re-appliable`. It
  runs none of them; the forks file still holds every event in full.

satelle.dev appends through `Chain.Append`, compare-and-append on the head,
and lists chains with `Chain.Heads`. Blobs travel as attachments of their item
(`AttachmentService`): an attachment under its own name, a performer output as
`performer-output-<event id>`. Push also stores the item summaries the server
lists.

## Automatic sync

`satelle ledger follow --session <session>` (`satelle-follow.service`, below)
owns sync: it pushes and pulls each project it covers within seconds. `satelle-sync.timer` is the
fallback pass, and makes no push, pull or other store call for a project
follow is connected for, or whose server follow records in backoff until that
backoff period ends.

Installing or updating satelle (`scripts/install.sh`, `satelle update --session <session>`)
installs and starts `satelle-sync.timer`, a systemd user timer, so syncing is
the default; `--no-service` or `SATELLE_NO_SERVICE=1` opts out, and
`satelle service install --session <session>` or `satelle service refresh --session <session>` installs it later.
Every 30 seconds after its last run ended it starts one
pass over this machine's projects, unless another pass on this machine is
still running, or the last pass took longer than 30 seconds and ended less
than its own length ago: such a pass starts nothing, contacts no store,
records no pass, and prints when the next pass may run. A pass that starts
then waits a random offset of up to 30 seconds, drawn afresh for each pass,
before it contacts any store, so machines whose passes start at the same
moment reach satelle.dev at different moments; `--no-offset` skips the wait
for a pass run by hand. How long a pass took does not count that offset. A
pass that runs goes over this machine's projects (`~/.satelle/config.toml [projects]`;
`satelle project bind` adds the repo): for each project whose store is not
local, that follow is not connected for and whose server follow does not
record in backoff, it pushes the items this runtime is ahead on, then pulls the items the
store is ahead on, by the same rules as push and pull. On a satelle.dev
project the pass first asks `SyncService.Watermark`: when the watermark equals
the one the last clean pass stored, this runtime's ledger is unchanged since that
pass began and no fork is held, it reads no `Chain.Heads` and pulls nothing; a
refused or unimplemented `Watermark` pages heads as before and stores no
watermark. An item in sync is not
touched. One that moved to another project is skipped and does
not fail the pass. One that diverged or was refused does not stop the pass for any
other item; it is left on both sides and named, never merged (an item that
diverged in the last pass is not read from satelle.dev again while neither its
local head nor the store's head has changed: the pass names it with the same
state, fails as before and holds the wakes, and the first pass after either
head changes pulls it again), except a fork whose local events past the fork point are only a
queue file's mirror events: it is pulled, the store's chain replacing it, and its mirror event is
pushed in the same pass. A fork past event 0 whose local events all commute with the store's newer
events (see pull) is re-based onto the store's head and pushed in the same pass; so is a queue fork
whose store side holds only setting rewrites already on the local chain; any other such fork
is named as a conflict with both sides. `satelle ledger adopt <item> --session <session>` resolves any other fork. `satelle doctor --session <session>` reports each fork the last recorded pass names as a sync issue, with its fork point, the count of local events past it and the fix `satelle ledger adopt <item> --session <session>`, and the session-start and prompt context name each such fork on one line, all read from the recorded pass with no store call. A write made while the store is unreachable stays in the local
ledger and is pushed by the next pass that reaches it. A change on one machine
therefore reaches satelle.dev within one period plus the offset (up to 30
seconds) plus a pass, and another signed-in, bound machine within 120 seconds;
after a pass longer than the period, within that pass's length plus one period
plus the offset plus a pass after it ended, and another machine 90 seconds
after that. Each project's outcome is shown on
its satelled project page: `synced` and when, or `sync failing` and why. A
pre-1.0 project is skipped with one `needs upgrade` line and does not fail the
pass; its page reads `upgrade needed` with `satelle upgrade --archive --session <session>`, the
command to run in it. With
no systemd, `install.sh`, `satelle update --session <session>` and `satelle service install --session <session>` print
the units instead: run `satelle ledger autosync --session <session>` every 30 seconds yourself; the
pass itself waits the random offset, so such a loop gets it too.
On macOS the same commands install three launchd agents in the `gui/<uid>` domain
instead: `~/Library/LaunchAgents/dev.satelle.satelled.plist` runs satelled, and
`dev.satelle.sync.plist` runs `satelle ledger autosync --session <session>` every
30 seconds, each pass waiting the same random offset before it contacts any store.

The same commands also install `satelle-follow.service` (on macOS the
`dev.satelle.follow` launch agent), which keeps `satelle ledger follow --session <session>`
running. For each project on this machine whose store is satelle.dev and which
is bound, it keeps a subscription to the store open and watches the local
ledger: a local write, an event another location appended, and the first
successful probe after each reconnect start the same pass, so a story created,
updated or moved at one location reaches every other online, bound location
within seconds, and a location coming back online catches up within seconds
of its first answered probe. A reconnect alone runs no pass. It never applies
a streamed event itself, and leaves seat releases and queue wakes to the
timer. A dropped subscription or failed probe against a server answering
Unavailable, DeadlineExceeded or ResourceExhausted is re-dialled after a wait
that doubles from the first failure (10 seconds) to a cap of 5 minutes, with
random jitter of up to half the wait added, shared by every project this
machine follows on that server, and reset only by a successful probe: the
machine sends that server at most one probe per backoff period. Any other
drop keeps the short re-dial, within 2 seconds.

A request satelle.dev refuses with ResourceExhausted or Unavailable and a
Retry-After (a `google.rpc.RetryInfo` detail or a `retry-after` header) is
retried by every satelle client after that value plus random jitter of up to
half of it, so clients refused together do not return together. Each repeated
refusal of the same request doubles the wait, never below the Retry-After, to a
cap of 60 seconds; after 4 tries the client gives up with an error naming the
refused call, the number of tries and the server's reason. A refusal without a
Retry-After is not retried, and a call whose deadline comes before the wait
returns the refusal at once. Follow's backoff never re-probes a server before
its Retry-After.

Follow records a project as connected only while its subscription is open and
satelle.dev answers its probe (one `Chain.Heads` call every 10 seconds, on the
same connection); a stream the server rejects, a probe it does not answer, or
a dropped subscription records it as not connected. The timer skips a
project's store work only when follow is connected for it, its process is
alive, its last answered probe is at most 30 seconds old, and the project is
still satelle.dev-bound. Such a project still gets its hook refresh, mirror
confirmation, seat fixes and wakes; its pass is recorded as skipped because
follow is connected, and `satelle doctor --session <session>` notes it so.
The timer also skips a project's store work while follow records that
project's server in backoff (in `~/.satelle/follow-backoff.json`), until the
backoff period ends, under the same proof rule for seat releases and wakes,
and records the pass as skipped for that reason
("satelle ledger follow backs off from a failing satelle.dev").
`satelle-sync.timer` stays the fallback for every other project: it pushes and
pulls a project follow is not running for, not connected for, or does not
cover, and so catches up whatever the follower missed.

Each pass also confirms satelled's mirror of every project it visits, local
store or not: it sends the digest of the project's full snapshot, satelled
marks the mirror fresh when that matches the last one it applied, and the full
snapshot is sent only when it does not. A pass that finds satelled not
answering confirms nothing. The project header and landing read `stale` once no
pass has confirmed the mirror for over 6 minutes; its hover says since when
and asks whether `satelle-sync.timer` is running.

Each pass also makes doctor's fixes that need no answer, with no doctor run. In each project it releases a seat whose session has ended on this
machine or whose item is in a terminal state, recorded as
`satelle-sync.service`, and pushes the release in the same pass. It releases
only where the store is local or the item was proven in sync with the store
that pass: with the store unreachable, or the item diverged or refused, it
leaves the seat, records why, and the first pass that syncs it releases it.
In a project follow is connected for, the timer makes no store call: it takes
follow's last good pass as the proof when no local write followed it,
releases as a local write and leaves the push to follow's next pass;
otherwise it leaves the seat and records `a local write since follow's last
good pass`. A failed follow pass drops that proof, so until follow's next good
pass the timer leaves the seat and records `no good follow pass since its last
failed one`. After the last project it restarts satelled once when it runs another build
than the installed one; it never restarts a satelled that is not answering and
never installs or updates satelle. Each fix is one line of
`satelle logs --doctor --session <session>`. Session start then lists a seat
release or a build-skew restart only when the last pass, within 6 minutes,
left it or did not clear it; `satelle doctor --session <session>` still lists
every issue.

After its seat fixes the pass wakes each queue `[[wake]]` in this machine's
`~/.satelle/config.toml` names for the project (off unless listed; see
`satelle help queues --session <session>`): where the store is local or the whole pass was
proven in sync (one diverged, refused or unsynced item anywhere holds every
wake), it fires the queue when it has members and no open run, and
pushes the fire in the same pass. An unreached store wakes nothing.

`satelle remote fire`, a remote placement (`remote:<id>`), a remote node and
`satelle remote status` move their run's item through satelle-server whatever
`[ledger] store` names, because the node runs there, by the same replicator
and rules: fire and a placement push only that item's chain, and refuse with
exit 1 when it diverged; a node and `remote status` pull only that item. No
hook, gate or read contacts the store.

A store command's object layout:

- `chains/<item>/<seq>.json`: one object per event, `<seq>` the event's
  0-based position on its chain as 12 digits (`chains/sto_1/000000000000.json`),
  the body the event exactly as satelle writes it, including its hash. The key
  carries no hash, so a conditional create tests exactly "no event at this
  sequence".
- `blobs/<sha256>`: one object per blob a chain references, an attachment's
  body or a performer run's stored output, written before the event that
  references it.

Push writes each event by `put-if-absent`. An exit 3 at a sequence compares
the hash in the returned body: the same hash is already there and the push
continues past it; a different hash is a divergence, `diverged: <item> at event
<seq>: ...; not pushed past it`, that item's push stops, other items continue,
and push exits 1. A rerun is safe: every write is conditional.

Pull lists `chains/`, compares the store's event at the last sequence both
chains hold, whatever their lengths, and finds the fork point when it
differs. A chain that forked past event 0 is re-based onto the store's head
when its local events commute with the store's newer events, or when the
store's newer events are only setting rewrites already on the local chain, and
is otherwise a conflict naming both sides, by the rules above. A fork at event 0, or a chain
that does not fold as an item, in a longer, an equal-length or a shorter store
chain, is refused, `diverged: <item> at event <seq>: ...; nothing appended`,
nothing is appended to it, and pull exits 1. A store chain that is a prefix of
the local one is not a conflict: pull appends nothing and the next push writes
the rest. New events are fetched in order and verified with the local chain
before any is appended; one that does not verify refuses its item.

Blobs are tolerant and recorded. Chains always replicate; a referenced blob
that is missing is a gap, named on one line with its item, event and sha256:

    gap: <item> event <seq> <kind> <event-id> blob <sha256> (<what>): <why>

Push names a blob neither side holds (`not in this runtime and not in the
store`); pull names one the store lacks (`not in the store`) or holds with
other bytes (`the store's body hashes to <sha256>; not stored`). A blob that
arrives later is checked against its sha256 before it fills the gap
(`filled: <item> event <seq> blob <sha256>`). Gaps never change push's or
pull's exit code. `satelle ledger verify --session <session>` exits 3 while any gap remains (every
chain intact, a referenced blob missing or corrupt), so a pipeline can gate on
it; it exits 1 for a broken chain and 0 when everything is held.
