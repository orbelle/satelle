# Workflows, gates, performers and agents

A workflow is one file, `.satelle/workflows/<name>.toml`: its states and the
transitions between them, written out explicitly.

    name = "default"
    [states.backlog]
    start = true                 # exactly one start state
    [states.blocked]
    park = true                  # a park state; resumes = true lets "@prior" return
    resumes = true
    [states.done]
    terminal = true

    [[transition]]
    from = ["backlog"]           # "*" = any state that is not terminal or park
    to = "done"
    groups = [{ mode = "sequential", gates = ["review"] }]

An item gets its workflow at create: `--workflow`, else the first
`[[workflows.rule]]` in `satelle.toml` whose `category`, `tag` and `kind` all
match, else `[workflows] default`. It keeps that workflow, with one
exception: `satelle <kind> set <id> --reselect <w> --session <session>` moves it to `<w>` when
the rules now select `<w>` for it and its workflow has neither moved it nor
judged it (no transition out of a status, no gate run). A client's own migrate
placement alone is not a move: the placement `satelle ledger pull --session <session>` writes for
a migrated item does not count. Only the moves and gate runs since its latest
migration count for a migrated item: those recorded before its latest
`moved_state` event judged the source project's workflow. The item lands at its `moved_state` when `<w>`
has that state, else at `<w>`'s start state. A landing in a terminal state
releases the item's seats, as a transition into one does. A refusal for that
evidence exits 2; any other refusal exits 1; neither writes anything.
`satelle workflow select --kind <k> [--tag <t>]... [--category <c>] --session <session>` prints the
workflow and start state the rules choose for those fields.

A story whose repo is a repository `X` that `.satelle/repos.toml` registers is
placed first by the `[[workflows.rule]]` and `[workflows] default` of
`.satelle/repos/X/satelle.toml`, on the workflows under
`.satelle/repos/X/workflows/`; it falls to the shared rules when none of them
applies. Such a workflow is recorded and shown as `X/<name>` and serves `X`'s
items and items whose repo is a GitHub owner/name, or an origin URL, that
names the canonical origin of `X`'s entry and of no other entry, read as `X`
while the ledger keeps the value as written: an item on it that targets another
repository gets no gate, edit, push or terminal release, and its repo cannot
change. When `X`'s part places a
story, `story create` refuses an explicit `--workflow` other than that one, and
the refusal names the part's workflow. A `.satelle/repos/<name>/`
that repos.toml does not register is not loaded, and
`satelle validate --session <session>` and `satelle doctor --session <session>`
list it. A registered part whose rules or workflows cannot be
read, or name a skill, agent, queue or workflow it cannot resolve, is listed
under that part, and that repository's stories are refused until it resolves;
the shared configuration stays valid. Without `.satelle/repos/` every story is
placed by the shared rules.

`.satelle/repos/X/satelle.toml` may also carry `[review]`. Its panels judge
only the stories whose repo is `X`, on `X`'s own workflows and on shared ones
alike; self and every other repository keep the shared panels. A gate it names
replaces the shared panel of that gate with all its tiers, and the gates it
does not name keep the shared panels. It may not set a `tier_tag` other than
the shared one. Its panel agents must be ones the part resolves, and on a gate
a shared workflow also has, ones the shared `agents.toml` binds, as a shared
workflow dispatches from it. A part `[review]` that cannot be read or does not
validate refuses `X`'s stories; the shared panels are never used in its place.

A workflow may name a panel, `panel = "<name>"` at the top of its file: satelled
lists its stories on a tab of that name instead of Stories (they leave the
Stories count, its backlog badge and the projects list's count), and the tab
counts those not in a terminal state, highlighted while that count is above
zero. Workflows naming the same panel share its tab. A blank panel is refused.
By default they leave Stories; satelled's Stories filter still lists them,
with the same chips, order and expansion as any other row, when it holds
`workflow:<name>` naming their workflow, `workflow:all`, or search text
matching one of their ids or titles.

A state may name queues an item entering it joins, `enqueue = ["<name>"]`,
each a `.satelle/queues/<name>.toml`: `satelle validate --session <session>` refuses a name with no
file, and the move is refused when the queue is closed (`satelle help
queues --session <session>`).

A state may declare what its exit waits on outside the session that drives
the item, `waits = "<on what>"` (a person's approval, an outside CI or
score). It is free text, shown by `satelle story route <id> --session
<session>`, and refused on a terminal or park state and when blank. It is the
one place a wait is declared: a session drives each seated item to a terminal
state, and its turn may end with one short of that only at a park state, a
`waits` state, the operator's state, or while the item holds an open request
of a blocking class (`blocks = true`, see `satelle help requests --session
<session>`), which waits on its addressee; otherwise the stop is blocked once,
naming the next move (`satelle help edit-gate --session <session>`). Such an
item also refuses `story set --status` and `story perform`, naming the request
and its addressee, until the request is answered or withdrawn. A queue
an outside party fires is declared by `waits` on the state that enqueues into
it.

A session parked at a `waits` state learns of the answer from the ledger, not
from a message: it runs `satelle story wait <id> --for
attachment:<name>|status:<state>|event --session <session>` as a background
command its harness holds (a Claude Code background command, for example), so
the session resumes when the wait returns. The wait prints the first matching
event after `--since` (an event id or an RFC3339 time; by default the chain
head when it begins) and exits 0, or exits 3 when `--timeout` passes with
nothing matching. It reads only the local runtime ledger, polling the item's
mark at the ledger-follow cadence (about 500ms); the sync pass brings another
machine's events into it within about 30 seconds. satelle sends no message to
the session or any agent.

A state may name the board phase it belongs to, `phase = "<name>"`:
`satelle story board --session <session>` puts a story in the column of its current state's
phase, columns ordered by `[board] phases` in `satelle.toml`
(`satelle help configuration --session <session>`), and the grouped view of the stories panel in
herdr's satelle look lists those phases as groups, each with the count of their
stories after the filter (id, title, status and tag) and the switch, such as
plan [2], a count above zero highlighted in the theme accent, and the stories
under each newest updated first. The Show Empty toggle, off by default and kept
per space, decides whether the grouped view lists a group with no story: off, a
group shows only when it holds a story after the filter and the switch; on,
every phase shows as a group, a group with no story with its zero count muted.
The Group By Repo toggle, off by default and kept per space, makes
each repository a top-level group with its stories beneath it, in their
phase groups when grouped is on and newest updated first when working is on;
a story with no repo sits under self, the control repository.
`satelle story board --session <session>` itself still lists every column. In
the grouped view a row whose state is not named as its phase shows its state, so
approved reads under release. A
state with no phase, or one the list does not name, goes in the column `other`.
An item whose workflow does not resolve sits in a last column named
`unresolved`, whatever its status, in place of the column named by its status,
and its row shows its workflow.
A blank phase is refused. `[board] phases` refuses a phase named `unresolved`,
as it refuses `other`. The working view lists every story newest updated
first with its phase and state. The stories panel on the right holds the
filter, the grouped or working switch and the active, open or all switch, which
reads the state marks, not names: active hides a story in a terminal state, and
a story in its workflow's start state unless its working list is non-empty; open
hides a story in a terminal state; all shows every story. Active and open
also leave out a story whose workflow does not resolve, which is listed only
under all, in the unresolved group. Active and open
run `satelle story list --session <session>` (or
`satelle story board --session <session>`) with `--open`, all with no filter.
The Stories tab reads from one waiting satelle process at a time:
`satelle story board --json --wait <mark> --session <session>` with the same
filter, which prints the rows once the project's ledger changes and exits, and
the panel runs it again at once; the footer's satelle version still refreshes
every 20 seconds.
The panel header shows when the focused project last synced with its ledger
store ("synced 5m ago", the `sync` field of `satelle status --json --session <session>`),
and marks it "possibly stale" with the reason while the last sync pass failed
or satelle.dev is in follow backoff; the mark clears on the panel's next
refresh after a successful sync, within 20 seconds.
The start state is the one marked `start = true` and a
terminal state one marked `terminal = true`, what
`satelle story list --open --session <session>` leaves out; the working list is the `working`
field of `satelle story board --json --session <session>`. A story whose
workflow does not resolve keeps the terminal mark its last transition recorded:
a transition into a state its workflow marks `terminal = true` records
`terminal` on its `item.transitioned` event, and the `terminal` field of
`--json` carries that mark when the workflow no longer resolves, while `--open`
and the active and open switches leave the story out whatever the mark; on the
board the story sits in the unresolved column.
An open item whose workflow does not resolve has no transition and no gate to
run, so a person moves an item whose workflow does not resolve: `satelle
<kind> set` with `--status <state>` and `--reason <text>` moves it to a
terminal state of its last committed workflow definition, the newest commit on HEAD's history of the checkout that defines
the workflow. No gate runs; the move records the terminal mark, the reason
and that commit on its `item.transitioned` event, and `satelle repo remove`
then counts the item closed. The person runs it from their own terminal
outside any agent session (SATELLE_SESSION unset, no `--session`); an agent
session is refused, in the kernel and by
the edit gate (see `satelle help edit-gate --session <session>`). The move is
refused for an item that holds a seat, for a state that is not terminal in
that definition (the refusal names its terminal states), and when no
committed definition can be read. An item whose workflow resolves moves only
through its transitions and gates, and `--reason` is refused for it.
The mine switch, off by default and kept per space, adds `--mine` so
the panel lists only the stories with an event written under the signed-in
satelle account's principal, with active, open or all and grouped or working
still applying; it needs a satelle login, and without one the panel shows
satelle's refusal in place of the stories. Beside Stories, the panel's
Approvals tab lists satelle request list (waiting on you or everyone, with an active or all
switch beside them; everyone shows settled lines only under all); its writes are
satelle request answer and satelle request note, run as the signed-in person
with `SATELLE_SESSION` unset; an answer may instead go through satelled's gRPC
answer call, which refuses [act], [review], terminal-proof and not-held
requests in favour of satelle request answer (`satelle help requests --session <session>`,
`satelle help agents --session <session>`). The retired satelle board top and satelle board bottom looks are
removed by `satelle herdr install --session <session>` when satelle wrote them unchanged.

## Gates

A gate is a named judgement on a transition:

    [gates.review]
    skill = "review"             # .satelle/skills/review.md or .satelle/skills/review/SKILL.md
    agent = "reviewer"           # or panel = ["a", "b"], combine = "all|any|majority"; satelle.toml [review] may pick them by the item's tier
    paths = ["**/*.go"]          # relevance: runs only when a changed path matches
    trigger = "relevant"         # relevance: a check skill; exit 0 runs the gate, exit 1 skips it
    carry = true                 # an earlier accept over unchanged coverage carries across transitions
    after = ["notes", "publish"] # check skills run in order once the gate has a verdict
    timeout = "30m"              # bounds this gate's check scripts (default 10m) and each judge run (default 30m)
    diff_max_bytes = 64000       # bounds the diff in a judge's prompt; default 64000
    placement = "remote:integration"  # a check gate only: run its check on a node

A transition runs its groups in order. A `sequential` group stops at its first
reject or error (fail-fast); a `parallel` group runs every gate. Every gate's
result — accept, reject, skipped (not relevant), carried or error — is
recorded on the ledger with its notes, tokens and duration. The item moves
only when no gate rejects or errors.

A gate's result is `error` when its judge could not be asked: the dispatch
failed (the harness would not start, exited with an error, or settled with
no answer), or the judge ran past its time limit and was stopped. An error is not the judge's verdict: `story set` lists it under
`could not judge (error)`, not `rejected by`, and the web shows it in the
warning colour. It still refuses the move (exit 2), but it is not a rejected
round toward a hold, is not dissent, and is not handed to a re-run as a
finding; carry never carries over it. A judge or panel member that could not
be asked and has no fallback, or that ran past its time limit and was stopped
(fallback or not), makes the gate an error, whatever its `combine` and
whatever the other members answered; the notes open with the binding, its
model and command, the cause read from the harness output and the fix.
Otherwise a panel that does not pass is a reject when any member rejected,
else an error. Other failures (a missing skill or agent, an answer with no
verdict) stay rejects. A judge whose binding names a
`fallback` (`satelle help agents --session <session>`) is not an error when
its dispatch fails and the fallback answers: the fallback is asked with the
same prompt and its verdict is the judge's result. An answer with no verdict
never falls back.

Every model gate's verdict (a skill that is not `type: check`) records the
change it saw: its base, head, branch and the hash of the diff alone. `story
diff --json` reports those verdicts as `judged`, each with `now`, the hash of
the item's change today over the same base, branch and paths: read from the
judged branch when it still resolves (this tree when it is that branch, else
the branch's commits, whatever the presenting checkout's HEAD carries), else
from the presented tree. When the judged branch here is an ancestor of its
pushed head `refs/remotes/origin/<branch>` (it is behind it), `now` and
`now_head` are read from the pushed head. When it has commits the pushed head
does not have, they are read from the local branch and the entry adds
`pushed_head`, the pushed head's commit. satelle fetches nothing: the pushed
head is the remote-tracking ref as last fetched. The diff hashed is git's text
with `a/` and `b/` prefixes and the myers algorithm, whatever the user's diff config says, so a
change hashed in its own tree hashes the same once its branch lands; a
verdict read between commits ending at the head it recorded reports `now`
equal to `judged`. The binary does not refuse a terminal move on its
own. A workflow that needs a terminal state reached only with a change a judge
accepted places a check gate on that transition, as satelle's own repository
places `satelle-change-judged-check` first on each move into `done` no model
gate judges; that check's reject names the gate and transition to re-run. A terminal transition with its own
judge covers the change that judge sees. The move into a terminal state
records the change it was made with, and `story diff` of a terminal item lists
that frozen change; later work in the tree is not attributed to it.

A skill whose frontmatter says `type: check` is a deterministic check: its first
fenced `sh` block runs with `SATELLE_ITEM`, `SATELLE_FROM`, `SATELLE_TO` and
`SATELLE_BASE` set; exit 0 accepts, exit 75 (`EX_TEMPFAIL`, a temporary
failure such as an outside service being down) records the gate as error,
which refuses the move without counting a rejected round toward the hold,
any other nonzero exit rejects, and its output is the notes. Each check also gets one JSON object on stdin with the same values:
`id` (`SATELLE_ITEM`) is the item's id, `from` (`SATELLE_FROM`) the state
the move leaves, `to` (`SATELLE_TO`) the state it enters, and `base`
(`SATELLE_BASE`) the base commit the item's change is read against.

When a check skill is a directory (`.satelle/skills/<name>/SKILL.md`),
`SATELLE_SKILL_DIR` is set to the skill's directory (in the read-only copy of
the move's verified origin/main snapshot, see "Gates come from the verified
origin/main snapshot") and `skill_dir`
is added to the stdin JSON object. The script still runs with the item's worktree as its
working directory, and shell check scripts resolve relative `scripts/<file>`
and `assets/<file>` paths against `$SATELLE_SKILL_DIR` automatically, both
locally and on a remote node. On a remote node `SATELLE_SKILL_DIR` names a
read-only copy of the skill directory, staged from the verified origin/main
snapshot's `.satelle` into the node's gate input and never read from the checked-out head:
the target repo needs no `.satelle/skills`, and a commit cannot change the
check that judges it. A remote gate refuses a skill that holds a symlink or special file, and
`*.local.*` files in the skill are not shipped.

When the item targets a repository registered in `.satelle/repos.toml`, every
check also gets `SATELLE_WORKTREE`, and `worktree` is added to the stdin JSON
object: the top level of that repository's checkout, mapped in
`.satelle/repos.local.toml` and the one the item was seated at, or the linked
worktree of it the item was seated at
(`satelle story seat <id> --location local:<worktree> --session <session>`).
A seated worktree
that is gone, swapped for a link, no longer linked to the checkout, or held by
another item's seat is refused, and nothing is judged until the item is
re-seated. The tree judged is the checkout of the item's live seats; a
released seat is never judged, an item with no live seat is judged at the
mapped checkout, and live seats at different checkouts are refused, naming
each, until all but one are released.
A gone seat (one satelle classes gone on this machine) does not split the tree
for a gated move when the item's current state's performer may not change the
tree and another live seat here with a recorded checkout remains: the gates
judge that live seat's checkout, and the gone seat is released with reason
`session-gone` only by a gated move whose gates passed on the live anchoring
seat's tree with at least one gate accepting it, after the move is recorded.
A move with no gates leaves
the gone seat in place. A gone seat that is the item's only seat, or that is
on a state whose performer may change the tree, is kept.
When the item's live seat is at a
linked worktree on another machine (a seat records the machine and host it was
bound on), satelle does not read that worktree from this machine: a gated move
for an item seated on another machine is refused here before any gate runs,
naming the seat's machine, host and worktree, never as a moved checkout; present
the move on that machine, or release that seat first. A move with no gates runs
on any machine. Gates still always run in the seated tree, so every check still
receives `SATELLE_WORKTREE` and `SATELLE_BASE` from the seated tree. satelle
guarantees the value holds only the characters `A-Z a-z 0-9 . _ / + @ -`
(`[A-Za-z0-9._/+@-]`); a checkout at any other path is refused before a check
runs. satelle reads a target checkout only with git 2.44 or later and only when
it is a complete clone, not a partial one (`git clone --filter=…`); otherwise
the item is refused a seat and a gated move, naming the git version or the
partial clone. `SATELLE_BASE` is then a commit of that repository. A check,
trigger or after skill runs with that worktree as its working directory, so
git, go, make and `scripts/` work there as written, when it is read from that
repository's own part skills (`.satelle/repos/X/skills/`), whatever workflow
binds it, or when its gate belongs to X's own part workflow
(`.satelle/repos/X/workflows/`), even when its skill falls back to the shared
`.satelle/skills/`. A gate of a shared or control-repository workflow that
binds a shared skill runs in the control repository's work tree, so an edit to
X cannot replace its relative programs, and reaches the target through
`$SATELLE_WORKTREE`. A part check in the worktree, either way, gets the
environment a target dispatch gets, not satelle's own: the base names (`PATH`,
`HOME`, `LANG`, `LC_*`, `XDG_*` and the like), proxies without credentials,
`SATELLE_HOME`, its own `SATELLE_*` variables and the names `[dispatch]
target_env` lists; a token, a secret-shaped name, a withheld name and every
inherited `GIT_*` or `SATELLE_*` variable are withheld, and a withheld value
the check prints is redacted from its notes. `SATELLE_PROJECT_DIR` names the
control repository's work tree, a `satelle`
command run inside the worktree reads the control repository and refuses to
write it, and git ignores the checkout's own credential helper and askpass
program, ssh command, hooks, fsmonitor, attributes file and submodule
recursion, and never prompts. It keeps the credential helpers your system and
global git config set, and while it keeps them git allows only the https and
ssh transports, plus file for a path the check itself names but never one a
submodule names (so never clear-text `http://`, `ftp://`, `git://` or a
`<transport>::` remote helper), and refuses submodule recursion. When the
checkout's own config
has any `http.*`, `url.*`, `include.*`, `includeIf.*` or `protocol.*` key, a
remote proxy or `vcs` key, `core.gitProxy`, a `credential.*` key other than a
helper, a `submodule.*` key, or an `http://` or `::` URL, or the checkout has
a `.gitmodules` file (in the index, at its top or committed on `HEAD`), a
submodule entry committed on `HEAD`, or submodule git dirs, the
check runs with no helper, and its notes name those keys with any URL part
shown as `*`, and name `submodules` for a checkout with submodules. Filter
and diff drivers that the target's committed attributes select, Git LFS
included, run as they always have and can use these helpers, because a
target's committed content is reviewed like the control repository's own.
Read the control repository's work-tree `.satelle` through
`$SATELLE_SUBSTRATE_DIR`, and trusted policy files through `$SATELLE_POLICY_DIR`
(the read-only copy of the verified origin/main snapshot) or
`$SATELLE_SKILL_DIR`. The validate command lists a part check whose check block reads
`.satelle/` by a relative path or through a variable such as `$root/.satelle/`
(an `echo` or `printf` argument is message text, not a read). When the worktree cannot be resolved the move is refused, and a
part check never runs in another tree. For a self item neither variable is set
(a `SATELLE_WORKTREE` in satelle's own environment is not passed on), and the
working directory is the item's work tree.

A gate or performer of a story whose repo is a registered repository X reads a
skill from `.satelle/repos/X/skills/` when it is there, and from the shared
`.satelle/skills/` otherwise; `SATELLE_SKILL_DIR` names the skill's own
directory, under the part when the part has it. Falling back to a shared
skill does not move a check of X's own part workflow out of X's worktree, so a
part need not copy a shared check skill to make it run in its tree. A part skill named like a
shared skill keeps that skill's `type` and `after`. A part's skills directory
holds no symlink or special file. A problem with a part skill is listed under
that part by validate and doctor, and X's stories are
refused until it resolves. Changing a story's repo to or from one with skills
of its own ends any accept a gate would carry. A control repository with no
`.satelle/repos/` reads skills as before.

A judge of a story whose repo is X gets, in the prompt's last block ("Rule
files for this judgement", directly before the answer line), copies in the
run's read-only record folder of `.satelle/repos/X/constitution.md` and
`.satelle/repos/X/principles/*.md` as committed at the move's verified
origin/main snapshot (see "Gates come from the verified origin/main
snapshot"), each in place of the shared file of the same name,
and of the shared `.satelle/constitution.md` and `.satelle/principles/`
otherwise. A branch's edit of a principle or the constitution, committed or
not, does not reach its own judges; it applies on a later move that verifies
an `origin/main` tip containing it. Outside
a gated move (a repository with no git, or one with no main branch or no
`.satelle` on main), only
committed files count: a tracked file's uncommitted edit or delete does not
change the rules, while a new
uncommitted part rule file, or a committed part removed from the worktree,
refuses X's stories until it is committed, restored or removed. A
principle's name is its file stem and must be a valid repository-style name.
A `principles/` directory holds only regular principle files, `README.md`
and `.gitkeep`; anything else is a config load error in the shared
`.satelle/` and a part problem that refuses X's stories. Before the first
commit the shared files are read from disk and a part with rule files is
refused; an unborn HEAD beside existing refs is a config load error. These
checks catch honest mistakes; they are not a defence against someone who
deliberately rewrites the repository's git state. Changing a story's repo,
committing a change to its part's rule files, or changing its part's skills
ends any carried accept.
A part may also name its own constitution and principles for session-start
injection, in `[hook] inject` of `.satelle/repos/X/satelle.toml`; see
`satelle help configuration --session <session>`.

Every check (a gate's check, its trigger, an after skill, a doctor check),
every dispatched performer and every judge also gets `SATELLE_SUBSTRATE_DIR`:
the absolute `.satelle` of the work tree under test, the checkout the move
runs in, which holds the branch's own `.satelle` (its tests and fixtures).
Every check also gets `SATELLE_POLICY_DIR`: for a gated move, and for
`satelle gate run` unless `--from-worktree` is given, the read-only copy of
the move's verified origin/main snapshot, the `.satelle` of the exact commit
the governing origin (declared or pinned) answered when the move started, or
for a delivery item or a factory with no declared origin the `.satelle`
committed on main, materialised for the run and removed when it ends. A judge
also gets `SATELLE_POLICY_DIR` when a snapshot applies. Where no snapshot
applies (see the table below) `SATELLE_POLICY_DIR` names the same directory as
`SATELLE_SUBSTRATE_DIR`. A script reads trusted policy files through
`SATELLE_POLICY_DIR` or `SATELLE_SKILL_DIR`, and the work tree's `.satelle`
through `SATELLE_SUBSTRATE_DIR`, never through a `.satelle/...` path relative
to its working directory. On a remote gate `SATELLE_SUBSTRATE_DIR` is the work
tree's `$root/work/.satelle` and `SATELLE_POLICY_DIR` the copy staged on the
node (`$root/in/substrate`); on a node a local fire started, both name the
snapshot copy the fire shipped.
`satelle doctor --session <session>` notes each skill, task or remote `[setup]`
line that reads the substrate by such a relative path, suggesting
`"$SATELLE_POLICY_DIR"` for a line in a check skill's check block, since a
check reads trusted policy, and `"$SATELLE_SUBSTRATE_DIR"` for a task or any
other skill or `[setup]` line.

Reviewer independence is the repo's configuration, not the binary's. `satelle
init --session <session>` writes the check skill `satelle-judge-differs-from-performer-check` to
`.satelle/skills`, and a repo opts in by naming it as the `skill` of a gate
with no `agent` or `panel` on the transitions it chooses. It fails each gate
where no judge is of another model family (claude, gpt, gemini, grok, its
`FAMILIES` table) than the dispatched performer of the from-state: a single
judge must differ, and a panel passes when one member differs. A judge whose
binding names a `fallback` counts as differing only when its fallback is of
another family than the performer too. A session performer has no model in
config and is not compared. It also judges each part's `[review]` panels: on
shared workflows against the shared bindings, and on the part's workflows
against the part's. It reads `[review.select]` single-judge slots the same
way, and a slot tier passes only when every member is of another family than
the performer, since any member may be the one judge.

A gate's `trigger` is a check skill whose exit decides relevance: exit 0 means
relevant and the gate runs; exit 1 means not relevant, and the gate is recorded
`skipped` with the trigger's output as its notes. Any other exit, or a trigger
killed by a signal, means the trigger failed: the gate runs anyway (it fails
closed) and its notes start
`trigger <skill> failed (exit <code>); the gate ran` (or
`failed (killed by a signal)`), then the trigger's output. A trigger
that times out, cannot start or names a missing skill rejects the gate.

A gate's `after` is a list of check skills run, in order, once the gate has a
verdict: an accept or reject from its check or judge (every panel member
answered), or a carry. They do not run on a skip, on an error, or on a reject
that is a failure rather than a verdict (a missing skill or agent, a trigger
that timed out or could not run, a coverage error, an answer with no
verdict). Besides the check variables each sees
`SATELLE_GATE`, `SATELLE_GATE_RESULT` (accept, reject or carried) and
`SATELLE_GATE_BINDING`, and its stdin JSON object adds `gate`, `result`, `binding`,
`notes` and, for a judged gate, `members`: each judge's own `binding`,
`result` and `notes` (one entry for a single judge, one per panel member in
panel order; none for a check gate or a carry). For a gate a single-judge
slot (`[review.select.<gate>]`) judged or carried, each also sees
`SATELLE_GATE_TIER`, `SATELLE_GATE_REQUESTED` (empty without a preference),
`SATELLE_GATE_CHOSEN` and `SATELLE_GATE_ELIGIBLE` (the eligible bindings,
comma-joined in configured order), and its stdin adds `selection`, the same
object the gate.run records; a gate without a slot sees none of them, so an
after check can verify the effective choice and refuse it. Exit 0 keeps the result and
its output, if any, joins the notes as `after <skill>: …`. Any other exit (or a
check that times out, cannot start or is missing) turns the result into a
reject with its output, and the checks after it do not run: each is noted
`after <skill>: not run: after <failed> refused the verdict`. When the list
refuses a judged verdict, the gate.run keeps the judge's raw answer: `answer`
for a single judge, `members[].answer` for a panel (the panel's own members
keep their verdicts, so such a round shows no member dissent). `satelle
validate --session <session>` refuses an entry that is not a check skill and an entry listed
twice. `after` is a list only: a single string (`after = "publish"`) is
refused, naming the key and the list form to write (`after = ["publish"]`).

An entry whose check skill says `after: always` in its frontmatter runs on
every result of the gate, not only on a verdict: accept, reject (a failure
included: a check that timed out or could not start, a missing skill, an
answer with no verdict), carried, skipped and error, and after an earlier
entry refused the verdict. It sees the result as it then stands, so
`SATELLE_GATE_RESULT` may also be `skipped` or `error` and the stdin notes
hold the earlier entries' lines. It can never change the result: exit 0 adds
its output as `after <skill>: …`; any other exit, a timeout or a failure to
start adds `after <skill>: failed, the result stands: …`, and the entries after
it still run. Use it to report a result (a commit status, say) rather than to
judge one. `satelle validate --session <session>` refuses `after` with any other value
and `after: always` on a skill that is not a check.

Each gate of a presentation is recorded as it happens: a `gate.start`
(`transition`, `gate`, `attempt`, `seq`, its position in the presentation)
immediately before it runs, and its `gate.run` (with the same `seq`) as soon
as it finishes, not after the whole presentation returns. A gate runs only
when its start is on the ledger; after a failed write no further gate starts,
the gates already started still record their results, and the item does not
move. Results are read in declared order, so the round cap and carry see what
they saw before. satelled shows a step's exit gates running while it holds a
start with no result for the item's newest presentation leaving the step. A
dry run (`satelle gate run`) records neither. A gate with `carry = true`
reuses an earlier accept of the same gate on the same item across transitions
while its coverage is unchanged (and while its review `tier` is unchanged when
`[review]` in `satelle.toml` picked its reviewers; `satelle help configuration --session <session>`).
A gate a single-judge slot judges carries an accept only when the earlier
accept also has a `selection` with the same `eligible` list and, when the
move prefers a binding (`--prefer-judge`), only when that binding was the
`chosen` one; the carried `gate.run` keeps the earlier `selection` with
`reason` `carried`.
The carried `gate.run` names the reused accept's transition and time in
`notes` and `carried_from`, even across chained carries; any change to
coverage, or a newer reject or error, runs the gate again.
Each judged `gate.run` also records the judge's `command`, `model`, `effort`
(when its binding sets one; omitted when unset) and `prompt_bytes` (the byte
length of the prompt given to the judge): on the top-level record for a single
judge, and on each `members[]` entry for a panel.
When a judge's dispatch failed and its fallback judged, that record (the
top level for a single judge, the member's `members[]` entry for a panel)
names the fallback as its `binding`, `command` and `model`, sums both
attempts' tokens and duration, starts its `notes` with `<first> could not be
asked (...); fallback <fallback> judged`, and carries `fallback_from`: the
first judge's `binding`, `command`, `model` and `error` (its `dispatch
failed: ...` text, which passes through the same redaction as `notes`).
When that error was a quota refusal stating a reset time, `fallback_from` also
carries `quota_until`, the reset time. Until then the judge is skipped: its
gates' records carry `fallback_from` with `skipped: true`, `quota_until`, and
the `error` `skipped: out of quota until <time>`, and their `notes` start
`<first> skipped (out of quota until <time>); fallback <fallback> judged`.

Use `after` to hold a verdict to a rule the gate declares, or to publish it.
This repo's judged gates list `satelle-verdict-notes-check` (each judge's notes
hold at least 40 non-whitespace characters) and, on gates that judge a plan or
a change, `satelle-verdict-reference-check` (an accept quotes the work or names
a file, criterion or record path); a refusal's notes say `the judge gave no
reasons`. The rules live in those skills, not in the binary: a gate that
declares none records its judge's verdict as given, and `satelle init --session <session>` declares
none.

A gate's `timeout` (a Go duration such as `"30m"` or `"1h30m"`, positive)
bounds each check script the gate runs — its check skill, its trigger and its
`after` — each run separately; without it the default of 10m applies.

The same `timeout` key on `[gates.<name>]` is the judge time limit: it bounds
each judge run the gate dispatches — each panel member and a fallback,
separately — with a default of 30m when `[gates.<name>]` sets no `timeout`.
At the bound satelle stops the judge, its process group and every descendant
process, so a judge's search of the whole home directory does not hold a
move. A stopped judge is an error, not a reject: it uses no round toward a
hold, and it does not fall back, as an interrupted run does not. A panel with
a stopped member is an error. Its notes say `timed out after 30m0s (default;
set timeout on [gates.review] to raise it)`, or `(gates.review timeout)`.

On Linux every judge run also has a read bound: satelle wraps the judge in
its own mount namespace (bwrap, with its own pid namespace) that hides
`$HOME`, `/home` and `/root` except the item tree, its record copy, its
scratch folder, the governing substrate directory (`SATELLE_SUBSTRATE_DIR`)
and the judge harness's own folders: its sign-in and data folders under
`$HOME` (for claude `~/.claude` and `~/.claude.json`, agy `~/.gemini`,
cursor-agent `~/.cursor` and `~/.config/cursor`, grok `~/.grok` with a fresh
`~/.grok/agent-host`, pi `~/.pi`), a sign-in directory named in its
environment such as `CLAUDE_CONFIG_DIR`, and the launcher folder and install
folder of the harness executable and its interpreter (such as `~/.local/bin`
and `~/.local/share/claude`). Each folder that `[dispatch] read_bound` in
the project `.satelle/satelle.toml` lists (`~` expanded) is also visible,
read-only, so a harness resolved through a version manager such as mise sees
its installs and settings; an entry that is or holds a home folder fails
configuration loading. A search past those folders finds nothing.
Where bwrap is missing, the platform is not Linux, the namespace cannot be
made, `TMPDIR` lies under one of the hidden folders (the harness writes its
run files there), or a folder to keep visible is or holds one of them, the
judge runs as before and its dispatch trace says `satelle: read
bound: not applied: <reason>`; where it applies the trace says `satelle: read
bound: applied: hid <folders>; visible <folders>`.

`satelle validate --session <session>` refuses a timeout that does not parse
or is not positive. A check cut at its bound rejects the gate, and the notes
name the bound and where it came from: `timed out after 30m0s (gates.full-test
timeout)`, or `timed out after 10m0s (default; set timeout on
[gates.full-test] to raise it)`. A trigger or `after` that times out keeps its
`trigger <skill>: ` or `after <skill>: ` prefix. A timeout is a failure, not a
verdict, so of the `after` list only an `after: always` entry runs on it.

A judged gate's `diff_max_bytes` (a positive integer) bounds the diff included
in its judge prompt; without it the default of 64,000 bytes applies.
`satelle validate --session <session>` refuses a value that is not positive or
`diff_max_bytes` on a check gate (strict workflow decoding also refuses
`diff_max_bytes` on older satelle versions). Before the bound is measured, each
deleted file is summarised to its path and line count (`deleted file: <path>
(<N> lines)`, or `(binary)` for a deleted binary file) rather than its removed
lines. When the assembled diff exceeds the bound, it is cut on a UTF-8 rune
boundary at or below `diff_max_bytes` and ends with `… diff truncated at
<bound> bytes; cut files:` naming each file whose section was cut or omitted.

`satelle story set <id> --status <to> --session <session>` runs the gates in that command before
it returns. A gate with a long `timeout` (see `satelle workflow show --session <session>`) can
outlast a harness's bound on one shell command: run such a move as the
harness's background command, with that command's own timeout above the sum
of the sequential gates' bounds.

A check gate's `placement` says where its check skill runs: `local` (the
default) here, or `remote:<id>` on a node of the docker-local or fly-sprite
remote `.satelle/remotes/<id>/` (see `satelle help remotes --session <session>`). Only a check
gate may be placed on a remote; `satelle validate --session <session>` refuses any other.
Relevance (`paths`, `trigger`), carry and `after` still run
here, so a skipped or carried gate starts no node and an `after` keeps its
credentials here. The node judges the item's pushed head: its collected
branch's commit, else HEAD on its branch, which must be committed (a clean
tree, not detached) and in the history of `origin/<branch>`; otherwise the gate
rejects saying to push. The gate's `timeout` bounds the whole node run (start,
setup, fetch and the check). The result is the gate's gate.run as a local
check records it, with `location: remote:<node>` and notes that start
`remote <id>: node <node> at <sha>: exit <code>`. A node that fails to start,
a head that does not check out, a timeout, or a run that brings back no exit
code rejects with the cause named; none of them is a verdict, and none passes.

### Hold

A state may cap the rejected rounds of leaving it, and name the park state
that holds the item for the operator once the cap is reached:

    [states.plan]
    hold = { rounds = 3, to = "blocked" }
    [states.blocked]
    park = true
    resumes = true

    [[transition]]
    from = ["plan"]
    to = "blocked"               # declared, and gateless
    [[transition]]
    from = ["blocked"]
    to = "@prior"

A round is one presentation of a transition leaving the state, to a target
that is not a park state, that at least one gate rejected. The count starts
again whenever the item moves, so the rounds counted are rejections in a row.
When a rejection brings the count to `rounds`, the item is moved to `to` in
the same command; the move records a summary: the state and rounds, each
dissenting verdict (gate/binding, or the gate for a check) with how many
rounds it rejected and the class it gave most often (a judge's optional
`"class"` in its verdict object, `unclassified` when it gave none), and the
verdicts that accepted in the last round. `story set` exits 2 and prints it;
`story get` shows it while the item stays held. A park state has no performer,
so the item is not performed again.

`satelle validate --session <session>` refuses a hold whose `rounds` is below 1, whose `to` is not
a park state, that sits on a terminal or park state, or that has no declared
transition from the state to `to`, or one that carries gates.

The move out of the hold is the operator's, never the driving session's: the
session reports the hold and stops. Once the operator has decided, they run
`satelle <kind> set <id> --status <state> --session <session>` (for a resuming park, the state it
was held from), which starts the count again.

### A transition's request

A transition may ask a person before it moves, through the requests register
(`satelle help requests --session <session>`), instead of an operator's state:

    [[transition]]
    from = ["review"]
    to = "release"
    groups = [{ gates = ["checks"] }]
    request = { class = "approval", role = "ops" }

`request` names a class the repository declares in
`.satelle/requests/<class>.toml`, and exactly one of `to` (a list of
identities) or `role` (a role the class declares), as `satelle request open`
takes `--to` or `--role`. `satelle validate --session <session>` refuses a
transition whose request names an undeclared class, a role its class does not
declare, or both or neither of `to` and `role`, naming the workflow and the
transition.

Presenting it is decided by the latest request that transition opened on the
item since the item last entered its state; a request from an earlier visit
does not count, as for an operator's record:

- None, or the latest was withdrawn or actioned: `satelle <kind> set --status`
  opens one, as `satelle request open` does (the class's `[review]` and
  `[assess]` gates run there, and a `[review]` reject refuses the
  presentation with its notes, opening nothing). No gate runs, the item stays,
  and `set` exits 2 naming the request, its addressee and
  `satelle <kind> wait <id> --for request:<request> --session <session>`. The request is stamped
  blocking whatever the class's `blocks` key, so the item is held on it: a
  turn may end there (the request is the declared wait, on its addressee).
- The request is open: the hold refuses the presentation, naming the request
  and its addressee, with that refusal's exit (1).
- The request is answered with anything but reject all (`approve`, or text
  under a text class): the transition's gates run as usual and the move
  completes when none rejects. Before the move, satelle checks that the answer
  is still the one it read and marks it actioned, so an answer changed while
  the gates ran refuses the move.
- The request is answered reject all: the move is refused, `set` exits 2 with
  the request, who answered and reject as the reason, and the answer is marked
  actioned, so the next presentation opens a new request.

None of these counts as a rejected round toward a state's hold: only a gate's
reject does. The presenting session must be named (`--session` or
`SATELLE_SESSION`) and signed in to satelle. The body is satelle's
own: a question asking whether the item may move to the target state, the
item's title as the summary, the technical detail in `details`, and one
option, `approve`; it cannot be amended. The answer's proof and accepted
kinds are the class's, as for any request. The operator's states, below, are
unchanged.

## The base

`SATELLE_BASE` is the item's diff base: the commit its gates judge the change
from. A seat records it: HEAD when the item's first seat is taken (a later
seat keeps the base an earlier one recorded), or the commit
`satelle story seat <id> --base <ref> --session <session>` names (a stacked branch is seated on the
branch it is stacked on). When HEAD's history no longer contains the base (the
branch was rebased or reset), every transition with gates refuses before any
gate runs, naming the base, HEAD and the re-seat that fixes it; gateless moves
still go through. A gate skipped for relevance (its `paths` or trigger matched
nothing) on an empty diff, or on one missing paths the item's last judged diff
had, says so in a warning on the output and its `gate.run` record.

The base is judged against the item's base branch: the ref the seat's `--base`
named, else `origin/main`. When the recorded base is an ancestor of HEAD's
merge base with that branch, the gates judge from the merge base instead, so
merging `origin/main` into the item's branch never widens the judged diff. The
recorded base stands when the branch is not there, when HEAD is wholly inside
it, or when the base is not behind it (a stacked or story-branch seat). An item
that has not passed its plan (its current state has an agent performer that
edits attachments only) is judged from the merge base even when HEAD is
wholly inside the branch, so a code-free branch whose base moved on shows no
foreign paths.

The item's changed paths are the paths changed by its commits since the base
and by uncommitted changes to tracked files. Untracked files in the worktree
are not changed paths: `satelle <kind> diff` lists them apart, each marked
`untracked:`, and a judge's prompt names them in their own block, marked
untracked. A new file counts as a changed path once it is added (`git add`).
`satelle <kind> diff <id> --stat --session <session>` adds each changed path's
added and removed line counts and a total; a binary file is marked `binary`;
untracked files are not counted.

## Gates come from the verified origin/main snapshot

Each gated move selects one verified origin/main snapshot when it starts and
uses it for the whole move, even if `origin/main` advances, locally or on the
remote, while the move runs. Every policy input of the move comes from that
snapshot, never from the branch under judgement: the move's workflows and
transitions, each gate, its check skill and scripts, its trigger and after
skills, its judge binding (`agents.toml`), and the constitution, principles
and part rule files its judges get. The snapshot is materialised as a
read-only copy for the run and removed when the run ends, also on a refusal or
a failure; `SATELLE_POLICY_DIR` names that read-only copy, and
`SATELLE_SUBSTRATE_DIR` names the work tree's `.satelle`, so a helper reached
through `SATELLE_SUBSTRATE_DIR` is the branch's. A capped move's
hold reuses the same snapshot.

The recorded base is for the diff only. The item's seat base still decides
`SATELLE_BASE`, the changed paths, the story diff, tree-unchanged, a stacked
story's diff against its parent and a drift run's diff against the previous
tag; it is never read as policy, and a move is not refused because its base is
off `origin/main` or carries a different `.satelle`. The change itself is
still the branch's work tree.

When policy changes take effect: a change to a workflow, gate, check skill or
script, binding or rule file takes effect only on a later move that verifies
an `origin/main` tip containing it, and the workflow-change gate keeps judging
such changes. Keep a check's scripts in its skill directory: a script
elsewhere in the repository is the branch's.

Verified means proved: `origin/main` is checked against the governing origin
(declared or pinned) with a `git ls-remote` of its URL, run outside every
repository with system and global config off, so no url rewrite (`insteadOf`,
`pushInsteadOf`), proxy, `http.*` or other transport setting applies and no
`~/.ssh/config` entry is dialled. Before it runs, satelle reads only the
`credential.*` settings (`helper`, `username`, `useHttpPath`, URL-scoped ones
included) that the system and global config give, with their `include` and
`includeIf` conditions evaluated for a scratch repository whose origin is the
pinned URL, and applies those alone to the proof. The snapshot is the exact commit
the governing origin answered, never a second read of `origin/main`. A local `origin/main` that is
not that commit refuses the move until `git fetch origin main`. A move to a
park state (`blocked`, or any state the workflow on `main` marks `park = true`)
never depends on the proof. When the proof fails or cannot be read
(`origin/main` unproved, `remote.origin.url` changed or gone, an unusable
`[repo] origin`, or a pin inside the work tree), the park move reads the
`.satelle` committed on `main` and records the failure instead of refusing.
Every other gated move is still refused. A `.satelle`
on that commit that is not a directory, or holds a link, is refused. A
delivery item in a registered target takes its policy from the factory's rules
committed on `main`, `.satelle/repos/<part>/` included, and consults no origin
pin: never the target branch and never a factory item branch.

Only a factory checks its origin. A factory declares its own origin in its
tracked `.satelle/satelle.toml` as `[repo] origin = "<url>"`, and satelle reads
it from the `.satelle` committed on `main`, never from the branch under
judgement or an uncommitted edit. A gated move on one of the factory's own
items (an item with no target repository) proves `origin/main` against that
declaration, and is refused, naming both, when `remote.origin.url` differs from
it or is gone. A declaration that is not a plain repository URL (one with
credentials, a query or a fragment) is refused, and `satelle validate --session <session>` reports
it. A delivery item, whose repository is a registered target, is never checked:
its moves read the factory's rules committed on `main` and never read or write
an origin pin. A factory with no declaration is never refused for it: its
moves read the `.satelle` committed on `main`, and the work tree only where
there is no `main` branch or `main` holds no `.satelle`, recorded either way.
`satelle doctor --session <session>` shows the declared origin and where it
came from, or the missing line as optional information with no fix line; an
undeclared origin is never counted as an issue. The pin-origin subcommand of the
project command is a person's override of the declared origin, kept in
satelle's runtime outside the repository and outranking the declaration; only
a person sets or changes it (its `--replace` flag changes an existing pin),
from their own terminal with no session named, and the project command's own
help shows its usage. Every agent session is refused, by the bash scan and by
the kernel, a bound project's override must name one of its satelle.dev
repositories, and a gate, a move, a dry run, a fire or the doctor never writes
a pin. A URL with credentials, a query or a fragment is never pinned or
recorded, and a `remote.origin.url` that differs from a person's pin refuses
the move too. A private https origin is signed in with those credential
settings; an `ssh://user@host:port/path` origin still uses default identities
and `ssh-agent` but no `~/.ssh/config` entry. An origin that refuses the
sign-in refuses the move, naming an authentication failure at the pinned
origin and its fix, never a moved `origin/main`.

A checkout that git cannot read (for example with `PATH` or `GIT_*` changed in
satelle's environment) is refused, never treated as having no repository.

A local fire (`satelle remote fire` to a docker-local or command node) takes
the remote's definition and overlay from the verified origin/main snapshot and
ships the snapshot copy as the node's substrate; a remote added or changed on
a branch fires that way only once a verified tip contains it, and the fire is
refused when a gated move here would be. A work-tree remote's `[secrets]`
never withholds `PATH`, `HOME`, `XDG_CONFIG_HOME`, `TMPDIR`, satelle's own
locating `SATELLE_*` names or a `GIT_*` name before the snapshot is read.

`satelle gate run` reads the trusted snapshot by default, as a gated move
does. Only the explicit `--from-worktree` dry-runs the work tree's copy, to try
a gate a branch adds or changes; it prints that it did and never records a
move or gate result, and it never counts as a move.

Machine-local files: `repos.local.toml` is read from the main checkout as
before. A gated move never applies `agents.local.toml` from the work tree under
judgement; the main checkout's applies to a seat in a linked worktree, and a
seat at the checkout itself is judged without it, noted in the run's
`substrate`.

Every `gate.run` records its `substrate`: `origin/main <tip> of <origin>; pin
from <source>`, where the source is `person` or `[repo] origin on main`;
`main <tip>; delivery item for target <name>, no origin pin`; `main <tip>; no
origin declared ([repo] origin on main) and no person's pin`; `main <tip>;
park move to <state>; origin proof <reason>: <message>`; or
`worktree: <reason>` where no committed rules apply:

| Case | What happens |
| --- | --- |
| Any recorded base (own branch, stacked parent, tag, earlier main) | The diff only; policy is the snapshot |
| `origin/main` not proved against the governing origin | Refused (any move but a park move) |
| The governing origin refuses the proof's sign-in | Refused (any move but a park move), naming an authentication failure at the pinned origin and how to configure a credential helper for it |
| A park move whose origin proof fails or cannot be read | The `.satelle` committed on `main`, recorded with the failure |
| `origin/main` moved after the proof | No effect on this move: the proved commit judges; a later move proves the new tip |
| `remote.origin.url` differs from the declared origin or the person's pin, or is gone | Refused (any move but a park move) |
| A delivery item (its repository is a registered target) | The factory's rules committed on `main`; no origin pin consulted |
| A `[repo] origin` on `main` that is not a plain repository URL | Refused (any move but a park move) |
| No declared origin and no person's pin | The `.satelle` committed on `main`, recorded |
| No `main` branch, or `main` with no `.satelle` | The work tree, recorded |
| Declared or pinned, proved `origin/main` with no `.satelle` | The work tree, recorded |
| A `.satelle` that is a link, a gitlink or a file, or holds a link | Refused |
| The runtime (the override pin) inside the repository | Refused |
| A checkout git cannot read | Refused |
| No git repository at all | The work tree, recorded |
| An invalid snapshot configuration | Refused |

Scope: these rules keep a branch from choosing its own judge. They do not
defend against a hostile program already running as your OS user (its
environment such as `GIT_DIR` or `GIT_WORK_TREE`, its git or user
configuration, its local refs or object store, or a script that unsets
`SATELLE_SESSION`), which is tracked as sto_f1fa28ff. A plumbing `git
update-ref` of `main`, or a push to `main` the edit gate does not judge, moves
the ref the declaration and the committed-main rules are read from, and stays
in that scope.

## Performers

A state may carry a performer, an agent plus a skill:

    [states.build]
    performer = { agent = "builder", skill = "build" }

`satelle story perform <id> --session <session>` dispatches it. A performer whose agent's command is
`session` is the interactive session itself: nothing is dispatched, and the
session does the work under the edit gate.

### What a performer may change

A state with an agent performer says what that performer may change with
`edits`: `edits = "tree"` (the default when the key is absent) lets a seat on
the state edit the worktree; `edits = "attachments"` lets it record only the
item's attachments, so the edit gate refuses every edit and shell write to the
tree from that seat, exempt and locked paths included (see
`satelle help edit-gate --session <session>`). The one exception, at any state
(attachments only, no performer or an operator state), is
`git -C <worktree> merge --ff-only origin/main` in an idle seated linked
worktree (no commit origin/main lacks, a clean tree, the merge alone on its
line, origin/main the commit origin's main holds); every other tree write
stays refused where it is today:

    [states.plan]
    performer = { agent = "planner", skill = "plan" }
    edits = "attachments"

`satelle validate --session <session>` refuses any other value, and the key on
a state with no agent performer (no performer, or the operator's).

A planning state is judged before any code, so the move out of it can also
refuse a branch that already holds code. `satelle init --session <session>`
writes the check skill `satelle-tree-unchanged-check`, which refuses the move
when the item's tree differs from where its branch left origin/main (or the
branch on origin of an item it is stacked on) outside `.satelle/runs`; its file
in `.satelle/skills/` states the rule. Wire it first on the move:

    [gates.tree-unchanged]
    skill = "satelle-tree-unchanged-check"

    [[transition]]
    from = ["plan"]
    to = "in_progress"
    groups = [{ gates = ["tree-unchanged", "plan-review"] }]

### The operator's states

A state can be the operator's alone: no agent performs it, and leaving it needs
the operator's recorded word. Its performer names the attachment type the
operator records, and takes no agent or skill:

    [states.deploy]
    performer = { operator = "deploy-record" }

While an item is in such a state, satelle dispatches nothing (`perform`
refuses, a drive stops there) and a seat on it allows no agent edits. Every
transition out of it, `*` moves such as cancel included, is refused until the
operator has recorded an attachment of the declared type since the item last
entered the state; a record from an earlier visit does not count. The
transition then runs its configured gates as usual.

The operator records it from their own terminal, with no session named
(`SATELLE_SESSION` unset and no `--session`):

    satelle story record <id> --file F [--name N] [--type-media M]

The type comes from the state; the name defaults to it. Before writing
anything the verb asks for the item id to be retyped on the controlling
terminal (`/dev/tty`); it never reads stdin, and without a terminal it refuses.

Three checks refuse an agent: the kernel refuses any call made with an agent
session (`--session` or `SATELLE_SESSION`), the edit-gate hook refuses the verb in any agent
shell call (behind wrappers such as `env`, `timeout` or `xargs`, and named in
quoted, heredoc or `-c` program text), and the terminal retype needs the
person at the keyboard. The operator mark is set only by this verb: `attach`,
performer artifacts and the server's attach tool never set it, and
`satelle ledger append` refuses every kind satelle reads (item, seat and
attachment events), so a raw append can neither forge the record nor move the
item.

### Who wrote an event

Every event satelle writes carries `origin` in its payload. The origin names
the machine, the role and harness of the writer and the signed-in identity,
plus the worktree. The identity is the stored credential's email, else its
display name, read from the credential stored at login, with no network call;
with no stored credential origin holds no identity.

`actor` keeps its meaning: the session id when one is named, else the OS user,
else `cli`. An agent session under the same credential carries the same
identity, so identity alone does not tell a person from an agent: read
`actor`, where a session id names an agent session.

`satelle story attachments <id> --json --session <session>` shows each
attachment's origin beside its actor;
`satelle ledger list <id> --json --session <session>` shows every event's
origin in its payload.

Origin also carries `principal`, the `principal_id` of the stored credential,
read with no network call like identity. satelle login stores it from
satelle.dev's answer; a token refresh, a sync pass and satelle whoami replace
it, with email and display name, whenever satelle.dev now answers with another
id. satelle.dev checks a pushed
event against the pushing account with it. With no stored credential origin
holds neither identity nor principal. Events written before principal existed
carry none and still verify and fold.

`satelle story get <id> --json --session <session>` and
`satelle story list --json --session <session>` carry `authors`: each distinct
principal and identity pair from the item's events, with the harnesses and
roles it wrote under. `satelle story board --json --session <session>` carries
them on each story.

`satelle story list --mine --session <session>` and
`satelle story board --mine --session <session>` show only items with an event
whose origin principal is the signed-in account's; `--open`, `--status` and the
other filters apply within that set. Without a satelle login, `--mine` refuses.

### What a performer and a judge receive

Each dispatched performer gets its skill and the item (title, body, criteria).
When the latest attempt to leave the item's state was rejected, the prompt also
lists each rejecting gate with its notes (8 KiB each), so a re-run can address
them. Each judge gets the item, the change it judges, and the same record.
A judge answers with a JSON object `{"verdict": "accept"|"reject", "notes":
"..."}`. The last fenced `json` block holding a verdict object counts first,
its notes read even when they hold unescaped double quotes as long as notes is
the object's last member; a verdict object after that block that disagrees
with it makes the answer a reject naming both. Else the last such object in its
answer counts, and an answer without one is a reject. When the answer holds a
`"verdict"` key whose object is not valid JSON, the reject's notes name the
parse error and its byte offset in the answer instead.

Each judge's dispatch is logged under the runtime logs dir (`satelle logs
--path --session <session>`, then `dispatch/`), one file per dispatch named for the binding, the
time and the item: the command line, then for `pi` every RPC line written
(`> `) and read (`< `) in order, for `claude` and `grok` their stdout (`< `),
then stderr. `satelle logs --session <session>` shows the newest. Only the newest few are kept,
as many as the rotated log files; they hold prompts and tool output, stay on
this machine and are never written to the ledger.

The record is the newest version of each attachment and the item's children.
Before a run on this machine (and on a remote node, from its own ledger)
satelle writes it to a read-only folder under `.satelle/runs/` (gitignored),
names every file in the prompt, and removes it after the run. A folder left by
a run whose process exited before removing it is removed when the next run
writes its folder; a folder whose run is still in progress is kept. Small bodies are
also inlined, up to 16 KiB each and 64 KiB in all, newest first, each cut
marked with the bytes shown and the file to read. A judge's prompt names the
files only: no attachment body is inlined, and the judge reads each file from
the folder. A detached run gets the record inline only. The session reads any version itself with
`satelle story attachment <id> <name> [--sha S] --session <session>`.

To see a gate's input and verdict before presenting, dry-run it:
`satelle gate run <workflow>/<gate> --item <id> --session <session>` runs that
one gate against the item as its transition would. A check gets the same env,
stdin and directory, and a judge gets the same prompt (naming the record files,
not their bodies) and the same record folder,
including a draft plan already attached. A part workflow is named
`<part>/<workflow>`, so its gate is `<part>/<workflow>/<gate>`. The command prints the result, each
panel member's verdict and the full notes. It writes nothing to the ledger, so
it adds no gate.run and no hold round. Every script the gate starts gets exactly
the env a transition gives it. While the gate runs, the dry run leaves a marker
under the ledger, and a satelle that the gate started (a process descended from
the dry run) opens the ledger read-only. A check that attaches a file is
refused, so the dry run records nothing, and every other session writes as
usual. `--from` defaults to the item's state,
and `--to` to the one transition from it that runs the gate. A judged gate
really dispatches its judges and logs them as above. `--show-input` prints the
check's env and stdin, or the judge's prompt, and starts nothing. A gate with a
long timeout runs as a background command, as `story set --status` does.

To compare judges, `satelle gate report --session <session>` folds every judged
gate.run on the ledger into one row per gate and model: runs, accepts, rejects,
errors, confirmed catches, overturned rejects, the runs measured, tokens in and
out, and the median duration. A run counts under its recorded `model_id`, the
normalised identifier recorded beside the harness's own `model` spelling (see
`[models]` in `satelle help configuration --session <session>`), so one model reported under
several spellings totals as one row. A run recorded before `model_id` existed
counts under its recorded `model`, unchanged. A panel member counts under its
own model; a run recorded without a model counts under `unknown`, never a model
read from `agents.toml`. A reject is a confirmed catch when the next accept of the same
gate on the same item judged a different change (another coverage), and an
overturned reject when it judged the same one; a panel member's reject in a run
the gate accepted is overturned. The report counts recorded results, so a
single judge's reject that an after check gave counts as that judge's. A
panel's gate.run records each member's `tokens_in`, `tokens_out` and
`duration_ms` (its dispatch alone; a single judge's duration is the whole
gate's), and `measured` counts the runs behind the tokens and the median: an
older panel run without them counts in runs and verdicts only. `--since` and
`--until` bound the window by the gate.run's time, each an RFC 3339 time, a
`YYYY-MM-DD` date or a duration back from now; `--json` prints the same rows
as one document. The command only reads the ledger.

To watch judge usage, `satelle gate usage --session <session>` folds the judged
gate.run events of a window into one row per harness, model and gate: runs,
accepts, rejects, errors, fall-backs and the total duration (`HARNESS MODEL
GATE RUNS ACCEPT REJECT ERROR FALLBACK DURATION`). A run is one judge's
verdict, as in `gate report`: a single-judge gate.run counts once and each
panel member once under its own harness and model; check gates, skipped and
carried runs are not counted. The harness is the base name of the recorded
`command` (`agy`, `cursor-agent`), and a run recorded without a command or a
model counts under `unknown`. A run that fell back counts under the harness and
model that judged it, and `FALLBACK` counts the row's runs that carry
`fallback_from`, so the cursor-agent row shows how many of its runs stood in
for agy. The duration sums the recorded `duration_ms`: the whole gate for a
single judge, the member's own dispatch for a panel member. `--since` defaults
to `24h`, the last 24 hours; `--since` and `--until` take the same values as
for `gate report` (since inclusive, until exclusive), and `--json` prints the
same rows as one document. The command only reads the ledger.

To inspect one item's outcome, `satelle gate report --item <id> --session <session>`
lists its workflow, current status (marked `terminal` when its workflow
declares the state terminal), each performed state with its command and model
from `performer.run` records, and each judged gate's rounds with its judge's
model and verdict (expanding panel members; check gates, skipped and carried
runs are omitted), each by its `model_id` when recorded, else its recorded
`model`. A run recorded without a model shows `unknown`, never the model
`agents.toml` names today. `--json` prints the same outcome and rows as
one document; `--since` and `--until` do not apply with `--item`.

## Agents

Bindings and adapters: satelle help agents.
