# The edit gate and blocks

Harness hooks (`satelle agents install claude|pi|grok|cursor|agy --session <session>`) send every edit
and shell command a session makes to `satelle hook gate`. The gate allows an edit only
when **the editing session holds a seat, at this worktree, on an item whose
current state's performer may change the tree** (a state with an agent
performer and `edits` unset or `edits = "tree"`, see
`satelle help workflows --session <session>`):

    satelle story seat <id> --session <session>    # location defaults to local:<worktree>
    satelle story release <id> --session <session>

The session id comes from the harness's hook payload, and the context hook
prints it at session start, also while the configuration is invalid (without
seats), so the session can seat once `satelle validate --session <session>` passes. A session passes it as `--session <session>` on
every satelle command, each run on its own as one simple command, with
`satelle -C <worktree> ... --session <session>` for another worktree.

A performer satelle dispatches here (`satelle <kind> perform`, or a drive) is
seated for its run as session `perform_<hex>` at `local:<worktree>`. It
receives the session as `SATELLE_SESSION` and the worktree as
`SATELLE_PROJECT_DIR`, and the seat is released when the run ends, also on
failure.

Every seat records the machine it was bound on (an id kept in
`~/.satelle/machine-id`, folded with the host's machine id), its host name and
the satelle user who bound it: the signed-in identity (the email `satelle
whoami --session <session>` names, else its display name), else `<OS user>@<host>`. The users
holding a seat are the item's assignees beside any set with `--assignee`:
`story get`, `story list --json` and satelled list them once each, marking
the seated ones working, and a released or gone seat drops its user.

A story's **owner** is the signed-in identity of whoever ran `satelle story
create --session <session>`; a story created with nobody signed in, or before owners existed, is
unowned. `story get`, `story list --json` and `story board --json` show it.
When this repo's project binding records that the project is a satelle.dev team's (see
`satelle help projects --session <session>`), a seat, perform, drive or remote
fire on another person's story is refused, naming the owner, and nothing is
recorded. The session is judged by its signed-in identity, or, with no login,
by the person the team binding records, so signing out does not lift the
rule. A remote node's run whose record holds a handover, an owned new item,
or a seat on an owned story the fire did not name is rejected with nothing
taken in: on import for a local node, and before push for a hosted one. An
unbound project, a personal project on satelle.dev, a binding with no recorded kind, and a
session with neither a login nor a recorded binding identity are never
refused. `satelle repo provision` leaves a seat the rule now refuses (its
story was handed over since) bound without a base and says so. The owner
hands a story over with `satelle story set <id> --owner <identity> --session <session>`, a
person's verb (below).
Whether its session still runs is known only on that machine, from
`~/.satelle/sessions/<session>.json`: the SessionStart hook records its hook
processes, each hook call (session start, prompt, seat command) settles the
session's owner from the process it shares with an earlier call (the
harness), hook calls record the session's harness and any model exposed by the
hook payload (for session `performer.run` attribution), and a dispatched run
records its own process. A live owner is kept
when SessionStart fires again in the same session. `satelle doctor --session <session>` and
satelled class each seat as **here** (this machine, owner running),
**elsewhere** (another machine, or a remote or cloud location), **gone** (this
machine, its settled owner exited) or **unverified** (no machine recorded, no
session record, no settled owner even when its hook processes have exited, or
no proof either way). satelled marks the story ◆ here for a seat here and
◇ here for an unverified one, with the reason on hover, and shows each seat
elsewhere on the row at its user and place.
A move into a terminal state releases every seat on the item as part of the
move. `satelle doctor --resolve --session <session>` releases a gone one, and a
seat still bound to an item in a terminal state (left by an earlier version, or
by a release that failed after the move) wherever its session ran, without
asking, and asks about a seat here whose session never settled an owner, never
releasing it unasked.
A gated move of an item whose current state's performer may not change the
tree (`edits = "attachments"`, or a state with no performer) releases each
other session's seat on it that satelle classes gone on this machine,
recording `seat.released` with reason `session-gone`, when another live seat
here still anchors the judged tree. The gone seat is released only by a gated
move whose gates passed on the live anchoring seat's tree with at least one
gate accepting it, just after the move is recorded and only while satelle
still classes it gone; a move with no gates, a move whose gates only skipped,
a move that fails to record, and a rejected, held or refused move keep it. A
gone seat that is the item's only seat is kept, so the gates still judge its
tree; if that worktree was removed the move is refused as checkout moved until
`satelle story seat` re-seats the item, which releases the vacated seat. A
gone seat on an item whose state's performer may change the tree is kept. A
seat on another machine is elsewhere, never gone, so it is released only from
a session on its machine.

Always and never:

- A file satelle installs is refused for every session, whatever its seat,
  before the temp, `[gate] edit_exempt_paths`, `[gate] locked_paths` and seat
  rules below: each harness's hook file
  (`satelle agents install <harness> --session <session>`), herdr's satelle mod
  and layout (`satelle herdr install --session <session>`) and satelle's machine
  directory (`SATELLE_HOME`, else `~/.satelle`). A directory holding one, below
  its work tree or herdr's home, is refused too, and so is an inline program
  run there. The refusal says such a change is a satelle story: change
  satelle's source, and satelle writes the file.
- `[gate] edit_exempt_paths` (globs relative to the worktree) are always allowed,
  except from an attachments-only seat (below) and for a file satelle installs.
- `[gate] locked_paths` are never allowed, whatever the seat; from an
  attachments-only seat they are refused with that seat's reason.
- A seat at this worktree on an item in a state that allows attachments only
  (`edits = "attachments"`, for example plan) refuses every path of the tree,
  exempt and locked paths included, also when the session holds another seat
  there on a state whose performer may change the tree: the refusal names the
  state and that its performer produces an attachment. Record that state's work
  with `satelle <kind> attach <id> --name <name> --file <file> --session <session>`
  (draft the file under a temp dir, or pass `--file -` for stdin); temp-dir
  writes and the attach command still work. To edit the tree, move the item on
  or release the seat (`satelle story release <id> --session <session>`). While
  the configuration is invalid, a seat's state is read leniently from its
  workflow file; a seat whose edit scope cannot be read counts as
  attachments-only, so repair the configuration from a session holding no seat
  at that worktree, or in the operator's own editor. The one exception is
  `git -C <worktree> merge --ff-only origin/main` in an idle seated linked
  worktree (Refreshing an idle seated story worktree, below), allowed at any
  state; every other tree write stays refused there.
- Temp directories are outside the gate. A path in no git working tree is
  outside it for a session that holds no seat. For a session that holds a seat
  (or whose seats cannot be read) it is refused by the seated-session rule,
  naming the path and the session's seats, unless it lies under the OS temp
  dir, `/tmp` or `/var/tmp`, or is a stream device (`/dev/null`, `/dev/zero`,
  `/dev/full`, `/dev/tty`, `/dev/stdin`, `/dev/stdout`, `/dev/stderr`,
  `/dev/fd/<n>`, `/dev/pts/<n>`, `/proc/self/fd/<n>` or `/proc/<pid>/fd/<n>`,
  where `<pid>` is a number and `<n>` a number or a link target that is not a
  path, such as `pipe:[<n>]`); an inline program
  run from such a path is refused the same way. A repository under `/var/tmp`
  is still another repository's tree. Shell writes include the sources of
  `mv`, a hard link's source (`ln` without `-s`, `cp -l`, `link`), a
  symbolic link's target (`ln -s`, `cp -s`), a destination with its backup
  suffix appended (`-S`, `--suffix`, `SIMPLE_BACKUP_SUFFIX`), every `rsync`
  operand and the value of every `rsync` `--opt=VALUE` and `-T` (so a seated
  session reads from outside with `cp`, not `rsync`), and a `<>` redirect:
  each is judged as a write. `cp`, `mv`, `ln`, `install` and `link` are read
  through a list of the options the gate models; an option it does not model,
  not only one it does not know (such as `cp --parents` or an abbreviated
  long option), makes every operand and option value judged, with each
  destination joined with each source and with each option value.
- Another repository's working tree is refused (the fence); a linked worktree of
  this repository is judged by the seat at that worktree. The one exception is
  the registered checkout of a repository that a seated item targets
  (`satelle story create --repo <name> --session <session>`): that checkout is
  editable while every seat on it allows tree edits; `[gate] locked_paths`
  apply there, `edit_exempt_paths` do not. A seat bound at `local:<W>`, where
  W is a linked worktree of that checkout
  (`satelle story seat <id> --location local:<W> --session <session>`), opens
  W instead of the checkout; from that seat the checkout and its other linked
  worktrees stay refused. A seat bound at `local:<checkout>` opens the
  checkout, and its linked worktrees stay refused from that seat. A seat whose worktree is gone, is replaced by a link,
  is no longer linked to the checkout, or is held by another item's seat
  refuses every edit until it is re-seated, and so does a seat on an item
  whose live seats are at different checkouts, until all but one are
  released: the tree a seat edits is always the tree its item's gates judge.
  A gated move for an item seated on another machine, at a linked worktree
  there, is refused on this machine before any gate runs, naming that seat's
  machine, host and worktree, and never reported as a moved checkout: present
  the move on that machine, or release that seat first. A move with no gates
  runs on any machine. Checks still always receive `SATELLE_WORKTREE` and
  `SATELLE_BASE` from the seated tree. An attachments-only seat at a
  worktree refuses this repository (`edit_exempt_paths` included) as well as
  the worktree. A tree-edit seat on an item that targets another repository does
  not open this repository, by hook or by `satelle pack`; an attachments-only
  seat refuses both. A seat whose target is not registered, has no checkout
  mapped in `.satelle/repos.local.toml`, or has a checkout whose origin does
  not match `.satelle/repos.toml` refuses every edit until the `repos` check of
  `satelle doctor --session <session>` is clear. With no seat on such an item
  the fence is as before. Shell writes (redirects, cp, mv, `git -C`) follow the
  same rule, except the worktree allowance below.
- `satelle repo provision <name> --session <session>` is satelle's one write in a registered
  checkout: it clones a missing checkout, or fetches and resets an idle one,
  with the `[repo] provision_exclude` sparse pattern. It is judged by the same
  gate in-process: it needs a tree-edit seat at this worktree on an item that
  targets that repository. A clone of a checkout that does not exist yet may
  also run from a seat at the start state of such an item, so the first story
  on a new target can provision its own checkout; a refresh of an existing
  checkout always needs a tree-edit seat, and the start-state seat still opens
  no path of the checkout to edits. It is refused while any of the session's
  seats has a registry problem (the one exception is that repository's own missing
  checkout, the one being created). The gate judges the checkout path before
  any clone, fetch or other git child runs, and every file it would write or
  remove is asked of `[gate] locked_paths` before git touches the working tree.
  It refuses a checkout shared by two registered names, inside another work
  tree, or enclosing the control repository or another registered checkout's
  mapped path. It refreshes only a checkout whose `.git` is its own directory,
  with every write's git directory pinned there, and never touches a checkout
  with uncommitted or unpushed work. A
  seat on an item whose registered, mapped checkout does not exist yet is
  accepted for this, without `--base`; the gate still reports that seat as a
  problem (no tree) until `satelle repo provision` creates the checkout, and
  gated moves on the item still need the checkout. The clone records the
  cloned commit (`origin/<base>`) as the base of every baseless seat on that
  checkout on this machine, so `satelle story diff` and the gates judge the
  item's later changes.
- While the configuration is invalid, only `.satelle/` itself may be edited.
- Pushes. A `git push` whose destination is an item's branch (its id, bare or
  under `refs/heads/`) is refused unless the session holds a seat on that item
  in a state whose performer may change the tree. `main`, `release/<exe>` and
  other branches that are not an item's id are not judged. Only a literal
  branch destination is read: `git push origin HEAD:refs/heads/<branch>`,
  `git push origin <branch>` or `git push origin --delete <branch>`. These
  pushes are refused with that form: no refspec, `HEAD` alone, a `*` pattern, a
  destination under `refs/` that is not `refs/heads/<name>`, `--all`,
  `--mirror` or `--tags`, and a git option before `push` other than `-C <dir>`
  and the globals that take no value. A push is read only on a line the gate
  reads (see the fail-closed rule below); any other line naming git is refused
  under that rule.
- Scope. The push rule catches an agent's mistake, not shell crafted to evade
  it. It does not judge git run by a program or script, git configuration
  (aliases, `remote.*.push`), files written and run later, or other indirect
  execution. Those are bounded at level 0: identity, credentials and sandbox.
- Syncing main without a seat. A session that holds no seat at all may run
  `git -C <dir> fetch origin main`, `git -C <dir> pull --ff-only`,
  `git -C <dir> pull --ff-only origin main` and
  `git -C <dir> merge --ff-only origin/main` when `<dir>` is in this
  repository's main checkout (not a linked worktree), on `main`, with `main`
  tracking `origin/main` and a clean tree (untracked files count). The merge is
  allowed only when `origin/main` names `refs/remotes/origin/main` at the commit
  origin's `main` holds now; the gate reads that with `git ls-remote`, so fetch
  first, and an unreachable origin refuses the merge. Any seat the session
  holds, in any state and an operator state included, turns this off, and so
  do an invalid configuration, a missing session id and unreadable seats. The
  form is read only on a plain line with `-C` as its only git global, each
  `-C` path a literal (no `$`, `~`, backslash or backtick, quoted or not),
  and the cd rule still applies. Any other form or state is judged as before.
  A session that holds no seat at all may also run
  `git -C <checkout> fetch origin main`, and only that form, when
  `<checkout>` is the root of the registered checkout of a repository this
  repository registers (not a linked worktree, not a subdirectory), so the
  worktree order below starts from a fresh `origin/main` there too. The
  checkout's branch and tree state are not checked for that fetch, since it
  writes only `refs/remotes/origin/main` and `FETCH_HEAD`. In a registered
  checkout `pull`, `merge`, a fetch of any other remote, refspec or path, and
  a fetch with any option (such as `--prune`, `--force` or a `+` refspec) are
  refused naming the reason, and any seat the session holds turns this off
  and the rules for a seated session apply.
- Refreshing an idle seated story worktree. A session seated on an item at a
  linked worktree may run `git -C <worktree> merge --ff-only origin/main` in
  any state of the item (attachments only, no performer, or an operator
  state), so a worktree created long ago starts from the current base before
  the planner or coder reads it. It is allowed only when all of these hold:
  the merge is alone on its line; `<worktree>` is the root (not a
  subdirectory) of a linked worktree of this repository, or of the registered
  checkout of the item's repository, where the session is seated; the
  worktree is on the item's branch (`<id>` or `<prefix><id>`); the branch
  holds no commit `origin/main` lacks; the tree is clean (untracked files
  count); every git read the gate makes there succeeds, and a read that fails
  refuses the merge; and `origin/main` names `refs/remotes/origin/main` at the
  commit origin's `main` holds now, read with `git ls-remote` as for the
  main-checkout merge above. A stale fetch is refused until a session that
  holds no seat runs `git -C <main checkout> fetch origin main`; the tracking
  ref is shared by every worktree of the checkout. `satelle <kind> seat`
  prints how far behind `origin/main` (as last fetched) the seated worktree
  is and, when it is idle, the merge command and the re-seat with
  `--base origin/main` that records the refreshed base. Every other tree
  write stays refused where it is today: `pull`, `fetch`, any other merge
  form, a merge of a worktree that holds work of its own, and file edits.
  Satelle makes no git write there; the seated session runs the merge. Like
  the main-checkout merge, the fast-forward brings in only commits origin's
  `main` holds and is not judged path by path against `[gate] locked_paths`.
- Creating an item's worktree without a seat. A session that holds no seat at
  all may run `git worktree add -b <id> <path> origin/main`, or
  `git worktree add --no-track -b <id> <path> origin/main`, which leaves no
  upstream tracking in the shared repository config, so a busy config lock
  cannot leave the branch created and the worktree not; either with or without
  `-C <checkout>`, in this repository's main checkout or in the registered
  checkout of the item's repository (not a linked worktree), when the item
  `<id>` is at its workflow's start state with no session seated on it, there
  is no branch `<id>`, `origin/main` names `refs/remotes/origin/main`, `-C`,
  `<id>` and `<path>` are single literal words with no whitespace and no `..`
  component (no `$`, `~`, backslash or backtick), `<id>` is an item id, and
  `<path>` does not exist and lies outside the control repository, every
  registered checkout and every git working tree, judged after following
  symlinks. The command must be the only one on its line, since the gate
  judges a line against the tree as it is before the line runs. Every other
  `git worktree` form there is refused naming the reason: a line that holds
  other commands beside it, another base or branch name, an existing branch
  or path, `-B`, `--track`,
  `--force`, `--detach`, `--no-checkout`, `--orphan`, `--no-track` without
  `-b`, any other option, and
  any other subcommand (`list`, `remove`, `prune`, `move`, `lock`). Any seat
  the session holds turns this off and the rules for a seated session apply.
  The branch may also be `<prefix><id>` for a prefix listed in
  `.satelle/satelle.toml` `[repo] branch_prefixes` (for example
  `["feature/", "hotfix/"]`), so the branch meets a forge's branch-name
  policy from its first commit: `git worktree add -b <prefix><id> <path>
  origin/main`, under every other condition above. The list lives only in
  the control repository's tracked configuration, so a change to it goes
  through a story and its gates. A prefix must be a safe ref fragment: letters,
  digits and `. _ / + @ -`, non-empty segments, no `..`, no whitespace, no
  segment starting with `.`, no leading `-`, and ending in `/`; a branch
  under an unsafe prefix is refused and `satelle doctor --session <session>`
  reports the prefix. With no prefixes configured only `-b <id>` is allowed.
  A prefix that is not configured, or a configured prefix followed by
  anything other than exactly the item id, is refused naming the reason. A
  push to `<prefix><id>` is guarded as a push to `<id>`.
  The order is:
  1. `git -C <checkout> fetch origin main` (the sync allowance above, in
     this repository's main checkout or the registered checkout);
  2. `git worktree add -b <id> <path> origin/main` (or with `--no-track`,
     or `-b <prefix><id>`);
  3. `satelle story seat <id> --location local:<path> --base origin/main --session <session>`.

  Recreating a missing worktree of an item past its start state. When an
  item has moved past its workflow's start state but its worktree is gone, a
  session that holds no seat may recreate it in the same checkout, under the
  same path, literal-word, checkout and line-alone rules:
  `git [-C <checkout>] worktree add <path> <item branch>` on the item's
  existing branch, or `git [-C <checkout>] worktree add [--no-track] -b
  <item branch> <path> origin/main` when no item branch exists. The item branch is `<id>`,
  or `<prefix><id>` for a prefix in `[repo] branch_prefixes`. Both forms need
  the item not to be in a terminal state, no live seat on it (a seat whose
  session `satelle doctor --session <session>` classes here, elsewhere or
  unverified is live; only gone is not), and no seat whose recorded `local:<dir>` still exists as
  a git work tree, read with git's environment variables cleared. A recorded
  location satelle cannot confirm is gone, such as a leftover directory with
  a broken `.git`, also refuses, naming it, until it is removed. An item with
  no seat at all qualifies. The gate refuses, naming the reason, `--force`,
  `--detach`, `-B`, a branch that is not an item branch, `-b` naming a branch
  that exists, `-b` while another item branch of the item exists, and the
  existing-branch form naming a branch that does not exist. The order is
  fetch, add, then `satelle story seat <id> --location local:<path> --session
  <session>`. Binding a seat releases other sessions' gone seats on the item
  whose recorded worktree no longer exists, so the recreated worktree is the
  item's one live checkout; it keeps, and reports, a gone seat whose recorded
  location it cannot confirm is gone. Edits in the recreated worktree then
  follow the item's current state, so a state with `edits = "attachments"`
  still refuses every path there.
- A seat on an item in an operator state (`performer = { operator = "<type>" }`)
  allows no edits but the idle fast-forward above, and the operator's record verb (`satelle <kind> record`) is
  refused for every session. Two more operator verbs, `satelle request answer`
  (a person's answer to a request) and `satelle request rate` (a person's
  rating of a request's risk; see `satelle help requests --session
  <session>`), are each a person's verb, refused for every agent session in
  any state, whatever its grant, by the same scan, behind the same wrappers
  and in the same run text, as a best-effort guard whose known limits are
  listed under *The operator-verb scan's limits*. So is the move of an item
  whose workflow does not resolve to a terminal state of its last committed
  workflow definition, `satelle <kind> set` with `--status <state>` and
  `--reason <text>` (see `satelle help workflows --session <session>`): a person moves
  an item whose workflow does not resolve, from their own terminal outside
  any agent session, and every agent session is refused, by this scan and by
  the kernel, which refuses the move whenever a session is named.
  The handover of a story, `satelle story set <id> --owner <identity> --session <session>`, is a
  person's verb too: refused for every agent session by this scan and by the
  kernel whenever a session is named, and accepted from the story's owner, or
  from anyone signed in on an unowned story, run from their own terminal.
  So is the person's own note on a request, `satelle request note` with
  `--person`, which the class's review gate does not judge
  (see `satelle help requests --session <session>`): refused for every agent
  session by this scan and by the kernel whenever a session is named, and
  accepted only from a signed-in identity the request is addressed to. An
  agent notes a request with `--session <session>` and without `--person`,
  and its note is reviewed.
  In a repo whose project binding records that the project is a satelle.dev team's,
  `satelle project bind` and `satelle project create --bind` are refused for
  every agent session, whatever the session variable says, since a rebind
  would change who may seat the repo's stories; a person rebinds it from
  their own terminal.
  Overriding the automatic origin pin, the pin-origin subcommand of the
  project command (with or without its `--replace` flag, which changes an
  existing pin), is a person's verb too, run from the person's own terminal
  with no session named: refused for every agent session by this scan and by
  the kernel whenever a session is named, since the pinned origin decides
  which commit's gates judge every gated move (see
  `satelle help workflows --session <session>`, "Gates come from the verified
  origin/main snapshot"). The project command's own help shows its usage.
  `satelle request answer` and `satelle request rate` stay refused for every
  session. So is satelled's answer call (`satelle.local.v1.AnswerService`),
  refused for every agent session by the same scan as `satelle request
  answer`, and refused even inside data commands, quoted prose and commit
  messages, after quote joins, string-literal joins (`"a" "b"`, `+`, `.`,
  `..`), backslashes, `$'…'`, brace and curl-glob expansion and
  percent-decoding; every inline program (`sh`/`bash -c`, `python3 -c`,
  `node -e`, `perl -e`, `ruby -e`, heredocs, and any quoted string, which
  is also judged as a shell would run it) is judged as the text its
  interpreter receives. `satelle request relay`, `satelle request independent` and
  `satelle request raise` are agent verbs the gate does not refuse, and whether such an answer is accepted is decided by the request's
  stamped kinds (its class's `accept`), not by the gate. Each verb is refused as a command word behind any
  wrapper, and in text a shell or interpreter runs: `-c` programs, heredocs and
  here-strings fed to one, `script -c`, a command substitution, and text piped
  into a command that is not data. Prose given as data to `echo`, `printf`,
  `grep`, `cat`/`head`/`tail`/`wc`, a git message or read command
  (`git commit`/`tag`/`log`), or satelle's own flags is not scanned.
  Commands a repository lists in `[hook] data_commands` (see
  `satelle help configuration --session <session>`) are read as data too, but
  when their arguments name satelle only as one line of plain prose: whole
  quoted or bare arguments, no option, no shell characters, no runner words,
  and a plain sentence that does not start with satelle, a program or a path.
  Anything else is refused, so pass it with `-F <file>`. The operator verb
  itself stays refused. Other commands' arguments are still scanned, so pass
  such prose with `-F <file>`. These checks run as
  the agent's own OS user: they stop an agent session, not a deliberate
  forgery of the runtime ledger.

A shell command is judged by the same rule, applied to every path it would
write (redirects, `tee`, `cp`/`mv`/`rm`/`sed -i` and similar, `git -C`) and to
the working directory of any interpreter running inline program text.
Every path, from a shell command or a file tool, is judged as written, as the
entry it names, and where it lands: symlinks in it are resolved the way the
kernel resolves them, `..` after a link included and a dangling link to the
path it would create, and a refusal names the path the link resolves to. A file
tool's path is taken literally, with no shell expansion.

The gate does not follow `cd`, `pushd` or `popd` for writes. A line that holds
one of them as a word, quoted or not, together with any write target (a
redirect, a path a command writes, a `-C` directory, an inline program, or a
git command that is not read-only) is refused under the cd rule: use an
absolute path or `git -C <dir>`. A line with cd and no write target
(`cd x && ls`, `cd x && git status`) is judged as before. `-C` values, a glued
`-C<dir>` included, are followed in order. The gate reads a line only
when every token is a plain literal word (letters, digits, `-_./,:+@^=%`, plain
single quotes, or double quotes without `$`, a backquote or `!`) or one of
`&&`, `||`, `;`, `|`. A segment's command may not be an assignment, or a
builtin or keyword other than `cd` (`echo`, `printf`, `true` and `pwd`
included), and a `cd` takes one literal path. A line holding anything else, a
redirection, a line continuation or `$(…)` included, is unread: under the
fail-closed rule it is refused when it holds the word git, whatever the git
subcommand and whatever the seat. Rewrite it in plain form (`git -C <dir>`, a
commit message with `-m '<text>'` or `-F <file>`, separate commands). The gate
does not read git run by another program (`xargs`, `env`, `bash -c`, a
script), or git options, configuration or environment that run programs: those
are level 0's concern, the operator's identity, credential and sandbox
controls.

## The operator-verb scan's limits

The scan of `satelle <kind> record`, `satelle request answer`,
`satelle request rate`, `satelle <kind> set … --reason`,
`satelle story set … --owner`, `satelle request note … --person`, and
`satelle project bind` or
`satelle project create … --bind` in a team-bound repo is a best-effort
guard. It reads a line's words and the
text a shell or interpreter would run; it is not a shell, and it is not
complete. Known forms it does not follow, for each verb:

1. A flag the scan reads as taking a value standing directly before the noun
   or the verb (`satelle --json request answer`, `satelle --json request
   rate`; for the record verb,
   `--json` between the kind and `record`): any `--flag` without `=`, and any two-letter `-x`.
2. An expansion that word-splits or yields the words at run time: `${IFS}`
   joins (`env${IFS:0:1}-u…`), `$X` or `$@` holding `request answer`, or a
   substitution whose output is the verb (``satelle request `echo answer` ``).
3. A here-string whose quoted target holds whitespace (`<<<"x y"`).
4. A command name built at run time (`S=satelle; $S …`, `eval`).
5. A script file written and then run.
6. Text handed to a data command and run later.
7. An agent harness without satelle's hooks installed.

For satelled's answer call the bar is the verb's: the call's scan catches
every spelling the verb's scan catches for `satelle request answer`, and a
test holds the two scans to that. What neither catches (a name computed at
run time, such as `chr` codes or a reversed or base64 string, or a script
written to a file and then run) is this scan's shared limit, which already
holds for the verb, because an agent can strip `SATELLE_SESSION` as herdr
does. Bytes that encode the name (a hand-built HTTP/2 frame) are one more
name built at run time.

The answer key (`answer-key` in the satelle home, mode 0600) keeps out other
OS users and any process that does not hold it. An agent session runs as the
person's OS user and can read it, as it can read the person's satelle.dev
login in `credentials.toml`, which grants more; that read is bounded at level
0 (identity, credentials and sandbox), as the scope above states. The scan
does not guard the file, so an agent that reads the key still needs a call
name the scan does not refuse.

Redirections and substitutions placed between or around the words are scanned
like any other word. Because the scan is best-effort, an answer it lets
through is not proven: a request class's `unverified` proof marks such an
answer unverified on the ledger and in the list, and the `terminal` proof adds
a retype of the request id on the controlling terminal. A verified answer
outside a terminal comes only from sto_d055f1f8: answering on satelle.dev
under the person's login.

The scan matches the verb words `answer` and `rate` only: `satelle request
relay` and `satelle request independent` are agent verbs the gate does not
refuse. What keeps an agent from answering a class that needs the person is
the request's stamped kinds, which accept person and relayed unless the
class's `accept` says otherwise (a class declaring `accept = ["person"]`
keeps the person alone); `satelle request answer` stays refused for every
session. `satelle request raise` is not refused either: a raise records only
a higher risk, and a higher risk accepts no more kinds, so a raise only
narrows what may answer; `satelle request rate`, which may lower a risk,
stays refused for every session.

The scan matches `satelle <kind> set` only when `--reason` (or
`--reason=<text>`) stands anywhere after `satelle` on the same command,
before or after `set`, since a flag before the subcommand still reaches it:
`--reason` exists only for the move of an item
whose workflow does not resolve, so an ordinary `satelle <kind> set <id>
--status <state> --session <session>` is not refused, and its transition's
gates run as before.
The kernel's refusal of a named session is the authoritative guard for that
move; the scan is best-effort like its siblings.

The scan matches `satelle story set` with `--owner` (or `--owner=<identity>`)
the same order-free way: both words anywhere after `satelle` on the same
command, so a global flag such as `--json` before the noun or the verb does
not hide it (unlike limit 1 above for the request verbs). The kernel's
refusal of a named session is the authoritative guard for the handover.

The scan matches `satelle request note` with `--person` (or
`--person=<value>`) the same order-free way, the words `note` and
`--person` anywhere after `satelle` on the same command. The kernel's
refusal of a named session is the authoritative guard for a session that
names itself; a note the scan misses without `--person` is reviewed.

The scan matches `satelle project bind` as the words `project` and `bind`
anywhere after `satelle`, and `satelle project create … --bind` as `project`,
`create` and `--bind`, also order-free, so `--json` before the noun does not
hide them. The match may also catch another `satelle project` command that
carries a bare `bind` word; it is refused only in a repo whose binding
records a satelle.dev team, where a person runs it from their own terminal.

## The stop check

A session drives each item it holds a seat on to a terminal state of its
workflow. The session-start context, and each prompt where the harness takes
context, states this rule, in the wording of the repo's `.satelle/session.md`
(see `satelle help configuration --session <session>`). A turn may end with a seated item short of a
terminal state only at a park state, at a state that declares what it waits
on (`waits = "<on what>"`, see `satelle help workflows --session <session>`),
at the operator's state, or while the item holds an open request of a blocking
class (the request is the declared wait, on its addressee; see
`satelle help requests --session <session>`). Otherwise `satelle hook stopcheck` blocks the
turn's end once, with one line per seated item naming the session's next move
as a command: the item's next transition, a queue fire
(`satelle queue fire <queue> --session <session>`) when the state enqueues
into a queue that can fire, or
the queue's open run to seat or drive. A run another session holds, or a
queue that cannot fire (terminal, no trigger, a base that names no commit),
names nothing. The stop straight after a blocked one is let through, so a
session is never trapped; a marker at `~/.satelle/sessions/<session>.stop`
records the block. The block's reason is the session line, the move lines
and the repo's `.satelle/session.md`; when that file is missing, a line
names it in its place. A dispatched run (its session comes from
`SATELLE_SESSION`) is never blocked, and every failure lets the stop through.
A stop let through for such a request gets the same answer as any other
let-through stop.

Each harness receives the block in its own envelope: claude, pi (its
extension sends the reason as a user message) and grok read
`{"decision":"block","reason":"<reason>"}`; cursor reads
`{"followup_message":"<reason>"}`; agy reads
`{"decision":"continue","reason":"<reason>"}`.

## grok sessions

Grok reads only a top-level `systemMessage` from a SessionStart hook, so
`satelle hook context --harness grok` answers `{"systemMessage":"<context>"}`
with the whole session context (the `[hook] inject` files, or their list
when they are over grok's limit in `.satelle/harness.toml`). Grok discards an allowing prompt hook's
output, so `satelle hook prompt --harness grok` prints nothing; the hook
still settles the session's owner. The stop check blocks with
`decision: block`, which grok feeds back to the model as a user message; a
Stop grok fires at session end (`reason` `channel_closed` or `shutdown`) is
let through and leaves the marker as it was.

## agy sessions

`satelle agents install agy --session <session>` writes satelle's entries under the top-level
`"satelle"` key of the repo's `.agents/hooks.json`, keeping every other key's
hooks; `satelle agents remove agy --session <session>` strips only satelle's,
and deletes the file when nothing else is left. agy (Antigravity CLI) runs:

- `PreToolUse` (matcher `write_file|edit_file|write_to_file|replace_file_content|multi_replace_file_content|sed_file|notebook_edit|run_command`)
  → `satelle hook gate --harness agy`. A refusal answers
  `{"decision":"deny","reason":"<reason>"}`; an allowed call prints nothing,
  so agy's own permission checks still run. agy runs a hook in the repo's
  `.agents/` directory and sends the repo's path in the payload, which the
  gate reads.
- `SessionStart` → `satelle hook context --harness agy`, answered as
  `{"injectSteps":[{"systemMessage":{"systemMessage":"<context>"}}]}`, with a
  doctor notice as a second step (the `[hook] inject` files, or their list
  when they are over agy's limit in `.satelle/harness.toml`).
- `PreInvocation` → `satelle hook prompt --harness agy`. agy fires it before
  every model call; the reminder is injected only at a user turn's start
  (`invocationNum` 0), and the calls within a turn answer `{}`. Every call
  settles the session's owner.
- `Stop` → `satelle hook stopcheck --harness agy`. Only a turn's normal end
  (`terminationReason` `NO_TOOL_CALL` with no continuation active) is
  blocked, once, with `{"decision":"continue","reason":"<reason>"}`; any
  other stop answers `{}`.

## cursor-agent sessions

`satelle agents install cursor --session <session>` writes satelle's entries into the repo's
`.cursor/hooks.json` (version 1), keeping every other entry; `satelle agents
remove cursor --session <session>` strips only satelle's. `cursor-agent` runs:

- `preToolUse` (matcher `Write|Delete|Shell`) → `satelle hook gate --harness
  cursor`. A refusal answers `permission: deny` with the same reason the claude
  gate gives, before the file is written or the command runs. The session's
  repo comes from `CLAUDE_PROJECT_DIR`, else `CURSOR_PROJECT_DIR` (Cursor sets
  both), else the payload's project root; the fence applies as above.
- `sessionStart` → `satelle hook context`: the session id (Cursor's
  `session_id`, the same as its `conversation_id`) after any framing
  principle's description, its seats, the repo's
  `.satelle/session.md`, the doctor block and the `[hook] inject` files (or
  their list by description and path, when printing them in full is over
  cursor's limit in `.satelle/harness.toml`), as `additional_context`.
- `beforeSubmitPrompt` → `satelle hook prompt`. It settles the session's owner
  and answers `{"continue":true}`. Cursor's prompt event has no context
  channel, so a cursor-agent session gets no per-prompt seat reminder; the
  seats are in its session-start context and in `satelle status --session <session>`.
- `stop` → `satelle hook stopcheck`. A block (see The stop check, above)
  answers `{"followup_message":"<reason>"}`, which Cursor submits as the next
  prompt; otherwise it answers `{}`, so Cursor ends the turn.

`cursor-agent -p` (print mode) fires sessionStart and preToolUse but not
beforeSubmitPrompt or stop.

Cursor also runs a repo's `.claude/settings.json` hooks. Once Cursor's own are
installed, a claude entry called by Cursor (its payload carries
`cursor_version`) answers nothing, so no edit is judged and no context injected
twice. The environment does not count: a claude session started from Cursor's
terminal keeps its gate.

## Cursor IDE sessions

Validated on the Cursor IDE 3.28.7 (its payloads carry `cursor_version`
3.28.7), in the agent pane's default agent mode, by
`scripts/cursor-ide-probe.sh` (sto_bf491f0d). The IDE's agent runs the same
`.cursor/hooks.json` entries as cursor-agent, above: sessionStart,
beforeSubmitPrompt, preToolUse and stop all fire, each with one id
(`session_id` equals `conversation_id`), which is the session satelle uses.
The IDE's payloads carry fields cursor-agent's do not (`transcript_path`,
`user_email`, and on sessionStart, beforeSubmitPrompt and stop `model_id`,
`model_params` and `composer_mode`), and its sessionStart `generation_id` is
empty where cursor-agent's equals the session id; satelle reads `model_id` as
a fallback for `model` and ignores the rest. Its file writes arrive as
tool `Write` and its shell commands as tool `Shell` on preToolUse, so the gate
judges both: an edit or a shell redirect with no seat is refused with the
gate's reason, and the same edit passes once the session is seated. Cursor's
prompt event has no context channel, so the seats are in the session-start
context and in `satelle status --session <session>`, as for cursor-agent.

Where an IDE session differs:

- The IDE sets both `CLAUDE_PROJECT_DIR` and `CURSOR_PROJECT_DIR` to the open
  folder, which is the repo the gate judges. Only a single-folder window was
  validated; a window holding several folders was not. An IDE started from a shell that
  exports `SATELLE_SESSION` or `SATELLE_PROJECT_DIR` is judged by those, so
  start it without them.
- The agent's shell runs in Cursor's sandbox by default, which cannot write
  satelle's runtime under `~/.satelle`: a `satelle story set` there fails with
  `attempt to write a readonly database`. Run satelle commands outside the
  sandbox (the agent offers to rerun them), or allow them in Cursor's settings.
- The IDE's hook processes exit after each event, so `satelle doctor --session <session>` reports
  the session's seat as unverified rather than engaged; release it with
  `satelle story release <id> --session <session>` when the chat is done.
- A user-level `~/.cursor/hooks.json` entry that answers `allow` on preToolUse
  or beforeShellExecution does not override satelle's deny: the refused write
  and the refused shell redirect were not made.
- Cloud and background agents (`is_background_agent`) were not validated.

A repo wired only for claude (`satelle agents install claude --session <session>`, no
`.cursor/hooks.json`) is gated in the Cursor IDE too: the IDE runs its
`.claude/settings.json` hooks (SessionStart, UserPromptSubmit, PreToolUse,
Stop) and honours their answers, so the agent gets the session-start context
and an unseated edit or shell redirect is refused. `satelle status --session <session>` still
shows cursor as not installed there; `satelle agents install cursor --session <session>` gives the
IDE its own entries.

A **block** is a deny with its reason: the harness shows it to the agent and
the tool call does not run. A rejected transition (`satelle story set --status`,
exit 2) is the other block: the item stays where it is, and the rejecting gates'
notes say what to change before presenting it again.
