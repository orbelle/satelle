# Configuration

Everything satelle runs lives in `.satelle/`, in git, owned by you. Process-control
files and tables (`workflows/*.toml`, `queues/*.toml`, `requests/*.toml` (see
`satelle help requests --session <session>`), `agents.toml`,
`agents.local.toml`, `repos.toml`, `repos.local.toml`, and `satelle.toml`'s `[workflows]`, `[gate]`, `[review]`, `[substrate]` and `[board]`
tables, as well as any top-level key or table `satelle.toml` does not read) are
decoded strictly and refuse an unknown key. Lenient files (`doctor.toml`,
`ui.toml`, `init.toml`, `volatile.toml`, `harness.toml`,
`skills/<name>/pack.toml`) and the known advisory
tables of `satelle.toml` (`[hook]`, `[items]`, `[service]`, `[sync]`, `[ledger]`)
load and ignore an unknown key, while `satelle validate --session <session>`
(under `unknown_keys`) and `satelle doctor --session <session>` (under
`unknown-keys`) report each one with its file, table and value; missing required
keys and refused values still fail configuration loading. `satelle validate --session <session>`
lists every problem.

## The substrate check

`satelle validate --session <session>` also checks the substrate against the running binary: every
`satelle` command, subcommand, flag and `satelle help --session <session>` topic named in code in
the files of `skills/`, `principles/`, `tasks/`, `workflows/` and `queues/`
(backtick spans and fenced or indented blocks of `.md` files, backtick spans of
`.toml` files, every line of `.sh` files; not under `testdata/`), and every
`[[name]]` link outside code, which must name `principles/<name>.md`,
`skills/<name>.md` or `skills/<name>/SKILL.md`. A mention whose next word is a placeholder (`<...>`,
`$...`) is not checked. Each miss is one line,
`<file>:<line>: <kind>: <subject> — <why>`, of kind command, flag, topic or
link; with `--json` they are the `substrate` list beside `problems`. Any miss
fails `satelle validate --session <session>` and is a `substrate` issue of `satelle doctor --session <session>`, but
the kernel still opens: only a configuration problem stops it.

A principle or skill keys itself to the commands it governs with a `commands`
line in its frontmatter: a comma-separated list of command paths, written
without the binary's name.

    commands: story create, story seat

The `--help` of a keyed command, and `satelle help --session <session>` for it, end
with each keyed file's name, description and path. When the command succeeds,
one `see <name>: <path>` line per file is written to stderr after its own
output, so stdout (a `--json` document, an attachment's body) is as it was.
A command that fails names no file. An entry keys exactly the command it
names, not its subcommands. Only the top-level `.md` files of `principles/`
and `skills/`, and `skills/<name>/SKILL.md`, are read, and satelle prints what
the frontmatter names: it knows no file by name. An entry that is not a command
of this binary is a substrate finding of kind command, on the file and line of
its `commands` key.

- `satelle.toml` — settings:

      [workflows]
      default = "default"
      [[workflows.rule]]          # first match wins
      workflow = "..."
      category = "..."            # and/or tag = "...", kind = "..." (e.g. kind = "queue")

      [gate]
      edit_exempt_paths = []      # globs always editable, except files the binary installs (help topic edit-gate)
      locked_paths = []           # globs never editable

      [hook]
      inject = [".satelle/skills/satelle-workflow-standard.md"]   # files the session needs once, printed at session start
      refresh = true              # false: update and the sync pass leave the harness hook files
      context_env = []            # environment variable names whose values the session-start and prompt context print as env NAME: value; no credential, GIT_* or SATELLE_* name
      data_commands = []          # further commands (for example hc) whose arguments the operator-verb scan reads as data when they are one line of plain prose; the operator verb itself stays refused

      [review]                    # optional: a gate's reviewers by the item's tier
      tier_tag = "risk"           # the tag key whose value is the item's tier (risk:low)
      [review.panels.code-ac]     # one table per gate name
      low = ["reviewer-a"]
      high = ["reviewer-a", "reviewer-b"]
      [review.select.code-review] # optional: one judge chosen from an ordered eligible set per tier
      high = ["reviewer-a", "reviewer-b"]

      [dispatch]
      target_env = []             # further variable names a target item's dispatched agent keeps; no credential, GIT_* or SATELLE_* name
      read_bound = []             # extra folders (~ expanded) a judge sees read-only inside the read bound; an entry that is or holds a home folder fails loading

      [repo]
      provision_exclude = []      # literal paths `satelle repo provision` leaves out of a target checkout (".satelle/", ".claude/"); none: a full checkout
      branch_prefixes = []        # prefixes the seatless worktree add and recreate accept before an item id ("feature/"); none: <id> only
      origin = ""                 # this factory's own origin; its gated moves are refused when remote.origin.url differs (read from main)

      [substrate]                 # optional budgets, see Substrate budgets below; a key left out is not enforced
      skill_bytes = <bytes>       # most bytes per skill (a directory skill: all its files)
      principle_bytes = <bytes>   # most bytes per principle
      gate_bytes = <bytes>        # most bytes one gate loads
      session_start_bytes = <bytes>   # most bytes session start prints, per harness in use
      [[substrate.exception]]     # a file or load already over its limit; it may only shrink
      subject = "<subject>"
      bytes = <bytes>

      [board]                     # optional: the board's phases, see Board phases below
      phases = []                 # phase names, left to right; a workflow state joins one with phase = "<name>"

      [items]
      prefix = { story = "sty" }  # id prefix per kind (default: its first three letters)

      [models]                    # optional: spellings the model_id transform cannot unify
      aliases = { "<reported spelling>" = "<identifier>" }

      [service]                   # satelled
      [sync]

      [ledger]                    # optional; see satelle help ledger-store
      store = { command = "...", args = ["..."] }   # or "satelle.dev" / "local"; unset: satelle.dev signed in, else local

  `[hook] refresh = false` opts the repo out of the harness hook refresh that
  `satelle update --session <session>` and the sync pass run (see `satelle help agents --session <session>`).
  `[hook]` is a lenient advisory table, so unknown keys inside it are ignored
  and reported by `satelle validate --session <session>` and `satelle doctor --session <session>`.

  `[hook] context_env` names environment variables the session-start and prompt
  context print, so the agent learns where it runs without satelle knowing the
  tool: with `context_env = ["MUX_PANE_ID"]` and the variable set, both hooks
  print `env NAME: value` for each named variable that is set and non-empty, in
  list order; an unset or empty one is skipped. The line reads
  `env NAME: (withheld)` when the value is longer than 128 characters, has any
  character other than letters, digits and `. _ : / @ -`, or looks like a URL
  with credentials (a `:` or `/` anywhere before its last `@`).
  `satelle validate --session <session>` refuses a name with a GIT_ or SATELLE_
  prefix in any letter case, or one containing TOKEN, SECRET, KEY, PASSWORD,
  CREDENTIAL or AUTH. A part's `satelle.toml` cannot set the key.

  `[hook] data_commands` lists further commands (for example `hc`) whose
  arguments the PreToolUse operator-verb scan reads as data, as it does for
  `echo`, `printf`, `grep`, `cat`, `head`, `tail`, `wc` and satelle; the
  compiled list is unchanged. When a listed command's arguments name satelle,
  they are read as data only as one line of plain prose: each argument is one
  whole quoted string or one whole bare word, never quotes glued to other text
  (`-c'…'`, `''-e`); no argument is an option (`-e`, `"-e"`, `--model`), quoted
  or not; the argument that names satelle is a quoted sentence of at least
  three words that starts with a letter, uses only letters, digits, `-` and `_`
  inside its words with at most one trailing `. , : ?`, and has satelle as a
  plain word after its second word; there are no shell characters
  (`; & | < > ( ) { } $`, backtick, backslash, `! =`), no runner words,
  versioned or not (shells and restricted shells, interpreters such as perl5 or
  python3.12, env, sudo, ssh, sed, awk, find -exec and the rest), and no
  sentence that starts with a program; and there is no heredoc, pipe,
  here-string, command substitution or background `&`. Anything else is
  refused as for any other command, and the way through is a file
  (`-F <file>`); the operator verb itself stays refused, and
  `satelle <kind> record` is refused for every session.
  `satelle validate --session <session>` refuses an entry that is not a plain
  command name (letters, digits and `. _ + -`, no path), that is satelle or a
  command already read as data (in any letter case), or that names a runner
  (with or without a version suffix) or a shell builtin. A part's
  `satelle.toml` cannot set the key.

  Board phases: a workflow state names the phase it belongs to with
  `phase = "<name>"` in its workflow file, and `[board] phases` orders the
  columns that `satelle story board --session <session>` prints and the groups of the grouped view
  in the stories panel of herdr's satelle look. Each listed phase is a column, in list order, kept
  when empty; a story goes in the column of its current state's phase. A story
  whose state declares no phase, or a phase not in the list, sits in a last
  column named `other`, shown only when it holds a story. An item whose
  workflow does not resolve sits in a last column named `unresolved`,
  whatever its status, in place of the column named by its status, and its
  row shows its workflow. With no
  `[board] phases` at all, the board shows one
  column per state, in workflow order: the start states first, then the
  states in the order each workflow declares them, a state shared by several
  workflows at its earliest position, and the terminal states last.
  `[board]` is decoded strictly; a blank entry, an entry listed twice and the
  entries `other` and `unresolved` are refused, as is a blank `phase` on a
  state: `[board] phases` refuses a phase named `unresolved`, as it refuses
  `other`. The stories
  panel on the right holds the story filter (id, title, status and tag, an epic
  id included), the active, open or all switch and a grouped or working switch,
  each kept per space: active hides a story in a terminal state, and a story in its
  workflow's start state unless its working list is non-empty; open hides a
  story in a terminal state; all shows every story. Active and open also leave
  out a story whose workflow does not resolve, which is listed only under all,
  in the unresolved group. Active and open run
  `satelle story list --session <session>` (or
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
  The start state is the state marked `start = true` and a terminal
  state one marked `terminal = true`, terminal being what
  `satelle story list --open --session <session>` leaves out; the working list is the `working`
  field of `satelle story board --json --session <session>`. The grouped view,
  the default, shows each phase as a group with the count of its stories after
  the filter and the switch, such as plan [2], a count above zero highlighted in
  the theme accent, and its stories under it newest updated first.
  The Show Empty toggle, off by default and kept per space, decides whether the
  grouped view lists a group with no story: off, a group shows only when it
  holds a story after the filter and the switch; on, every phase shows as a
  group, a group with no story with its zero count muted.
  The Group By Repo toggle, off by default and kept per space, makes
  each repository a top-level group with its stories beneath it, in their
  phase groups when grouped is on and newest updated first when working is on;
  a story with no repo sits under self, the control repository.
  `satelle story board --session <session>` itself still lists every column. In
  the grouped view a row whose
  state is not named as its phase shows its state. Selecting a group folds or unfolds it. The working
  view lists every story newest updated first with its phase and state. The mine switch, off by default and kept per space, adds `--mine` so
  the panel lists only the stories with an event written under the signed-in
  satelle account's principal, with active, open or all and grouped or working
  still applying; it needs a satelle login, and without one the panel shows
  satelle's refusal in place of the stories. Beside Stories, the panel's
  Approvals tab   lists satelle request list (waiting on you or everyone, with an active or all
  switch beside them; everyone shows settled lines only under all); its writes are
  satelle request answer and satelle request note, run as the signed-in person
  with `SATELLE_SESSION` unset; an answer may instead go through satelled's gRPC
  answer call, which refuses [act], [review], terminal-proof and not-held
  requests in favour of satelle request answer (`satelle help requests --session <session>`,
  `satelle help agents --session <session>`). The satelle look is the one look
  `satelle herdr install --session <session>` writes; it removes the retired satelle board top and
  satelle board bottom looks it wrote unchanged.

  `[repo] provision_exclude` lists the paths `satelle repo provision <name> --session <session>`
  leaves out of a registered target's checkout, through a non-cone sparse
  pattern (`/*`, then `!/<entry>` for each). Each entry is a literal relative
  path of letters, digits and `. _ / + @ -`, with no glob and no `.` or `..`
  segment; one ending in `/` is a directory. No list is compiled in: an absent
  or empty list gives a full checkout. `satelle doctor --session <session>` reports a registered
  target whose checkout is missing, or whose existing checkout holds a path
  this list names, and gives `satelle repo provision <name> --session <session>`
  as the fix. A listed path that is a directory holding only directories, to
  any depth, is not reported: git tracks no empty directory, so provision
  cannot remove one. A checkout whose `.satelle/` its default branch
  (`origin/<base>`, as last fetched) does not track is reported instead as
  leftover runtime that can be removed, whether or not it holds
  `satelle.toml` (doctor removes nothing); one its default branch tracks is
  reported as a target that must drop its `.satelle` through a change to
  that repository. `[repo]` is decoded strictly, and a bad
  entry is refused by its index. A refresh reads the checkout's own git
  configuration (`.git/config`, and `config.worktree` when
  `extensions.worktreeConfig` is on, never an included file) and refuses any
  key outside a fixed inert set: the core, index and extensions keys a clone
  and sparse checkout write, `user.name`, `user.email`, `remote.origin.url`,
  `remote.origin.fetch`, and `branch.<name>.remote` and `.merge`. Remove the
  key, or re-provision into a fresh path.

  `[repo] branch_prefixes` lists the prefixes a session with no seat may put
  before an item id in `git worktree add -b <prefix><id> <path> origin/main`.
  The prefixes also apply to the forms that recreate the missing worktree of
  an item past its start state, the existing-branch form `git worktree add
  <path> <prefix><id>` included. With none configured, only `<id>` is
  accepted, in every form.
  An unsafe prefix still loads; the edit gate refuses a branch under it and
  `satelle doctor --session <session>` reports it. See `satelle help edit-gate --session <session>`.

  `[repo] origin` declares the factory's own origin. Only a factory checks
  its origin, and it reads this key from the `.satelle/satelle.toml` committed
  on `main`, never from a branch or an uncommitted edit: a gated move on the
  factory's own items is refused, naming both, when `remote.origin.url`
  differs from it. Delivery items in a registered target consult no origin
  pin. With the key absent a move is never refused for it, and
  `satelle doctor --session <session>` shows the missing line as optional
  information, never an issue. A value with
  credentials, a query or a fragment is refused. A person overrides the
  declaration with the pin-origin subcommand of the project command. A
  satelle older than this key refuses it, since `[repo]` is decoded strictly:
  land it after every machine runs a satelle that knows it. See `satelle help
  workflows --session <session>`, "Gates come from the verified origin/main
  snapshot".

  `[review]` picks a gate's reviewers from the item's tier. The tier is the
  value of the item's tag whose key is `tier_tag`, set by whatever the repo
  uses to assess it; satelle only reads it. It reads the tier again before
  each gate after the first one in a transition, so a tier an earlier gate's
  after check records picks the panel of the later gates in the same move. If
  that read fails, the later gates run the workflow's own judges, and the
  gate.run carries a warning. A gate named under
  `[review.panels]` dispatches the panel listed for the item's tier, with its
  own skill, combine (`all` when it has only an agent), carry and after list,
  and its gate.run records the tier. An item with no tier tag, a tier with no
  panel and a gate not named run the workflow's own judges, so a missing
  assessment never lightens review. An item carrying two tiers is refused at a
  named gate. A carried accept is carried only for the same tier. `satelle
  validate --session <session>` refuses a panel agent missing from `agents.toml`, a gate no
  workflow has, a check gate, and a blank or `:`-holding `tier_tag`; panel
  agents get the same judge checks as a gate's own. A part's
  `.satelle/repos/X/satelle.toml` may set its own `[review]` panels for
  repository `X`'s stories (see `satelle help workflows --session <session>`). `[review]`, `[models]`,
  `[workflows]`, `[gate]` and unknown top-level keys or tables of
  `satelle.toml` are decoded strictly, so a misspelt key or table there fails
  configuration loading.

  `[review.select.<gate>]` is a single-judge slot, an opt-in separate from
  `[review.panels]`: a panel runs all its members and combines them, while a
  slot lists, per tier, an ordered set of eligible bindings of which exactly
  one judges the gate. Selection is not a panel vote. The gate keeps its own
  skill, carry, after list and timeout; only its judge is chosen. A driver
  may prefer one eligible binding for a move with `satelle story set <id>
  --status <state> --prefer-judge <gate>=<binding> --session <session>`,
  naming only a binding, never a model, level or grant. Without a preference the configured order
  applies: satelle walks the list and the first binding that can be asked
  judges; a binding passed over (out of quota or capacity, or a failed
  dispatch) is recorded with why, and a member's `fallback` is never inserted
  out of order. A real answer, a rejection included, is final and is never
  asked of another judge. When no eligible binding can be asked the gate is
  an error: it never passes and does not count as a rejected round. An item
  with no tier tag, or a tier the slot does not list, runs the workflow's own
  judges, as with panels. Its gate.run carries `selection` (`slot`, `tier`,
  `eligible`, `requested`, `chosen`, `harness`, `reason` and `tried`) beside
  the chosen binding's `binding`, `command`, `model` and `model_id`. A carried
  accept is carried only while the eligible set is unchanged and, when the
  move prefers a binding, only when that binding judged it. `satelle validate
  --session <session>` refuses a slot agent missing from `agents.toml`, one
  that cannot judge, a gate under both `panels` and `select`, a check gate,
  `select` without `tier_tag`, and a member whose `fallback` is outside the
  same tier's list (`satelle help agents --session <session>`). A part's
  `.satelle/repos/X/satelle.toml` may set its own `[review.select]` slots for
  repository `X`'s stories; a part gate replaces the shared gate's panel or
  slot, whichever kind it names.

  `[models]` maps model spellings to one identifier. Every gate.run (and each
  panel member) and performer.run records the harness's own spelling as
  `model` and a normalised `model_id` beside it: the spelling lowercased, each
  run of characters other than letters and digits made one `-`, the ends
  trimmed. Spellings that transform leaves apart (a word one harness inserts)
  are joined by an alias: a key and a value are compared after the same
  transform, the lookup is one step, and an alias whose key or value
  normalises to empty fails configuration loading. A session-performed run
  whose harness reported no model records no `model_id`.

- `session.md` — the session guidance: how to pass `--session`, the edit
  gate and the drive rule. The context hook (at session start), the prompt
  hook and a blocked stop's reason print it whole, read on every call, so an
  edit takes effect with no rebuild. A first `satelle init --session <session>` writes it and the
  repo edits it; a repo without it gets a line naming the missing file, and
  `satelle doctor --session <session>` reports it until a substrate story adds it (see init.toml below).
- `auto-mode.md` — the repo's prose auto-mode guidance, one entry per non-empty
  line. `satelle agents auto-mode <harness> --session <session>` formats it into
  the harness's auto-mode block on stdout and names where it belongs on stderr
  without writing any file. `agents install claude` and `agents refresh` write the committed
  `.satelle/auto-mode.md` lines followed by the lines `assess claude` derives
  from the workflows and skills committed on `origin/main`; `assess claude`
  prints those lines for review and writes no file.
  Both write `~/.claude/settings.json` (see `satelle help agents --session <session>`). A
  first `satelle init --session <session>` writes the starter copy and the repo
  edits it.
- `agy-permissions.json` — optional, and not written by `satelle init
  --session <session>`: a JSON object with string arrays `allow` and `deny` of agy permission rules (such
  as `command(go test *)` or `read_file(*)`; never `unsandboxed(...)` and never
  a `hooks` key). `satelle agents auto-mode agy --session <session>` prints it
  as `{"permissions":{"allow":[...],"deny":[...]}}`; `satelle agents install
  agy --session <session>` and `satelle agents refresh --session <session>`
  merge the copy committed on `origin/main` into `permissions.allow` and
  `permissions.deny` of `~/.gemini/antigravity-cli/settings.json`, keeping every
  other key and existing entry. `.satelle/repos/<part>/agy-permissions.json`
  is read too, only for parts registered in `repos.toml` (see `satelle help
  agents --session <session>`).
- `agents.toml` — the agents catalog (see `satelle help workflows --session <session>`).
- `agents.local.toml` — this machine's overrides of agents.toml, field by field; ignored by git (see `satelle help agents --session <session>`).
- `repos.toml` — optional: the target repositories this control repository
  onboards, one `[repos.<name>]` table each: `origin` (required; exactly one
  of `http(s)://HOST[:PORT]/OWNER/REPO` with no user,
  `ssh://[USER@]HOST[:PORT]/OWNER/REPO` or `[USER@]HOST:OWNER/REPO`, built
  from ASCII letters, digits and `. _ ~ -`, so it holds no credential,
  query, fragment or percent-encoding; IPv6 literals, upper-case schemes,
  `git://`, `file://`, local paths and single-segment repository paths are
  refused, so register such a repository through a plain alias such as an
  ssh config `Host`), `base`
  (the default base branch; none is `main`), `fetch` (the repository's own
  fetch command, stored and shown, never run by satelle) and `tier`
  (`standard` or `protected`; none is `standard`) and `tags` (a list of
  labels such as `backend`, `frontend` or `infra`, each lower-case letters,
  digits and dashes; `satelle story list --repo-tag <tag> --session <session>`
  and `satelle story board --repo-tag <tag> --session <session>` keep the
  stories whose repository carries it, and `satelle story create --repo-tag
  <tag> --session <session>` targets the one repository carrying it). `self`, the control
  repository itself, is always a target and is never declared; with no
  `repos.toml` it is the only one. A name is lower-case letters, digits, `.`,
  `_` and `-`. A registered part's `.satelle/repos/<part>/agy-permissions.json`
  adds to the repo's agy permissions; a directory under `.satelle/repos/` that
  repos.toml does not register is ignored. A story of a registered
  repository reads a skill from `.satelle/repos/<part>/skills/` and otherwise
  from the shared `skills/`; its check, trigger or after skill runs in the
  item's worktree when the skill is read from the part or its gate belongs to
  the part's own workflow, whichever file the skill resolved from, and a gate
  of a shared workflow that binds a shared skill runs in the control
  repository's work tree (see `satelle help workflows --session <session>`).
  Written by `satelle repo add --session <session>`, removed by
  `satelle repo remove <name> --session <session>`, listed by
  `satelle repo list --session <session>`. `repo remove` refuses while an open
  item targets the name, leaves the checkout on disk, and leaves the part
  directory `.satelle/repos/<name>/` for the story to remove. An item whose
  workflow does not resolve in the working tree is judged, in order, by the
  terminal mark its last move recorded, by that workflow at the seat's
  base commit, then by the last committed version of that workflow in the
  history from HEAD (a read-only `git rev-list` over the workflow directory),
  each workflow read with read-only object reads; an item none of them can
  judge is refused by name with each source it tried, and a configuration that
  fails to load is refused with its error. In a repo bound to a satelle.dev
  project, `satelle doctor --session <session>` reports each registered
  repository on github.com that the project is not bound to. satelle.dev binds
  GitHub repositories only, so the check applies to github.com origins only: a
  registered repository whose origin is on another host (such as
  dev.azure.com) is noted, not reported. With `--no-probe`, at session start,
  or when satelle.dev cannot be read, it notes that the check was not run
  instead.
- `repos.local.toml` — this machine's checkout of each registered repository,
  `[repos.<name>] path = "<absolute path>"`; ignored by git. Both files are
  read as regular files only (a symlink is refused), and no problem satelle
  reports about them quotes a value from them.
  In a linked worktree of the control repository, satelle reads, and
  `satelle repo add --session <session>` writes, the main working tree's
  `.satelle/repos.local.toml` (under the directory that holds git's common
  directory). The main checkout and every linked worktree therefore share one
  machine-local repo map. satelle finds it from the worktree's own `.git` file
  and the gitdir, commondir and back-link git keeps for it. It uses that map
  only when they name the same common directory git resolved for the command,
  and a main working tree whose `.git` registers this worktree.
  An entry whose name this checkout's `repos.toml` does not declare (another
  worktree's unmerged registration, or an old entry) is not used here. It never
  makes the configuration invalid; `satelle doctor --session <session>` and
  `satelle validate --session <session>` note it with its fix,
  `satelle repo remove <name> --session <session>`, which removes just that
  mapping, and `repo add` keeps it.
  A worktree's own `.satelle/repos.local.toml` is stale and never read.
  `satelle doctor --session <session>` names it with the `rm` command that
  removes it, and `repo add` refuses while that stale copy is a symlink.
  `repos.toml` and `.gitignore` stay written in the worktree. A repository that
  is not a linked worktree, and a worktree of a bare repository, keep their own
  file.
  The edit gate still refuses a direct edit of the main checkout's file from a
  seat at a linked worktree: un-map a name with `satelle repo remove`, map it
  with `satelle repo add`, or edit it in an editor without a seat.
  In a checkout a control repository maps there, or a linked worktree of it,
  when that control repository is one of this machine's projects and the
  checkout's `origin` matches its registration, `satelle status --session <session>` shows the
  control directory, the work tree and the target's name (`self` in the
  control repository itself), session context comes from the control
  repository, read-only, and `satelle doctor --session <session>` notes the mapping.
  `satelle <kind> list --session <session>`, `get`, `attachments` and `attachment` there read the
  control repository's ledger, read-only, and `satelle runtime path --session <session>` there
  prints the control repository's runtime dir. Every other command that opens the
  ledger is refused there, naming `satelle -C <control checkout> <command>`,
  and any other command still finds no `.satelle`: run it from the control
  repository (`satelle -C <control checkout> <command>`).
- `workflows/<name>.toml` — one workflow per file. A first
  `satelle init --session <session>` writes `workflows/default.toml`, the
  starter workflow: its backlog → done move runs the `satelle-tidy-check` check
  gate, which removes the linked worktrees of finished items and names each one
  it keeps. The repo edits or replaces it.
- `skills/<name>.md` or `skills/<name>/SKILL.md` — the skills performers, gates
  and checks follow. A skill may be a single file (`skills/<name>.md`) or a
  self-contained directory in the Agent Skills layout (`skills/<name>/SKILL.md`
  beside the `scripts/` and `assets/` it owns). Defining both `skills/<name>.md`
  and `skills/<name>/SKILL.md` is a configuration problem reported by
  `satelle validate --session <session>`. For a skill directory,
  `satelle validate --session <session>` checks that every `scripts/<file>` and
  `assets/<file>` path named in backticks or a fenced shell block exists under
  that skill's directory, and refuses paths under `.satelle/scripts/`, paths
  under another skill's directory (except prose backtick references to another
  skill's `SKILL.md`), and `../` escapes. A skill is named by a workflow (a
  performer skill, a gate skill, trigger or after), a doctor.toml check or a
  `[hook] inject` entry, is a pack's entry skill or a member its
  `skills/<name>/pack.toml` lists, is named by a request class `[assess]` or
  `[review]` gate (`requests/<name>.toml`), is shipped by
  `satelle init --session <session>`, or
  is reached by its `skills/<name>.md` or `skills/<name>/SKILL.md` path in the
  body of a skill so named. `satelle validate --session <session>` lists every
  other skill under `skill_warnings` without failing the check. A `README.md`
  in `skills/` and subdirectories without `SKILL.md` (including `testdata/`)
  are not skills.
- `skills/<name>/pack.toml` — optional: defines a skill pack in its entry
  skill's directory (`skills/<name>/SKILL.md` is the wiring guide) (below).
- `packs.toml` — written by `satelle pack install`, `satelle pack update` and
  `satelle pack remove`:
  each installed pack's ref, version, digest, skills and each file's sha256 as
  published (below, under pack.toml).
- `pack-merge/` — written by `satelle pack update`: the installed-version and
  new-version copies of each locally edited pack file, for the agent to merge
  and then remove (below, under pack.toml).
- `skills/satelle-pack.md` — written by `satelle init --session <session>`:
  the agent's instructions for installing a pack with `satelle pack install`,
  reading its entry skill's guide, wiring its gates into the repo's own
  workflow with the user, and saying when the landing route has no security
  reviewer.
- `skills/satelle-workflow-standard.md` — written by `satelle init --session <session>`:
  the agent's instructions for creating, changing or checking a workflow
  against the repo's workflow standard. The repo edits its `Standard:` line to
  name where the standard is. The template `satelle.toml` injects it at
  session start; an existing repo adds the path to `[hook] inject`.
- `principles/satelle-reference-not-restate.md` — written by
  `satelle init --session <session>`: the principle that a page names the
  command, file or link answering a changing fact rather than writing the
  fact down. The template `satelle.toml` injects it at session start; an
  existing repo adds the path to `[hook] inject`. Its frontmatter has
  `framing: true`, so its description opens the session-start context: the
  description of each `[hook] inject` file with `type: principle` and
  `framing: true` is printed first, in inject order, read from the file. A
  repo with its own copy of the principle adds `framing: true` to get the
  line.
- A registered repository's part may set its own `[hook] inject` in
  `.satelle/repos/<repo>/satelle.toml`, naming only `constitution.md` and
  `principles/<name>.md`, relative to the part
  (the allowed entry forms are unchanged; a refused entry's message names
  the part-relative form to write, so a copied `.satelle/` path is fixed
  from the message). Each entry is
  read from the part first and then from the shared `.satelle/`, so a part
  names a shared principle or constitution without copying it, and the
  part's own file wins when both hold it. An entry held in neither place,
  any other entry, a repeated entry or another key under `[hook]` is a
  problem that refuses the repository's stories. A session whose seats all
  target that repository is given those files, at session start, in place of the whole shared
  `[hook] inject` list, with a line saying so. A session with seats on
  several repositories, or with no session id, is given the shared list; a
  session seated on a broken part, or whose seats cannot be read, is given
  none, with a line naming why.
- `doctor.toml` — the repo's own checks and open-item lists
  `satelle doctor --session <session>` runs beside its kernel checks, and the
  `[resolve]` fix item; `satelle init --session <session>` writes it (below).
- `init.toml` — what init and doctor report about the files this release
  ships that the repo lacks (below).
- `volatile.toml` — optional: the volatile-literal patterns `satelle validate --session <session>`
  and `satelle doctor --session <session>` apply to the substrate (below).
- `ui.toml` — optional: the colours satelled gives tag chips (below).
- `harness.toml` — optional: each harness's session-start limit, over which
  `satelle hook context` lists the `[hook] inject` files instead of printing
  them (below).

## Substrate budgets

`satelle.toml`'s `[substrate]` table sets byte budgets on the substrate's
size. satelle compiles in no number: each key is the repo's own, and a key
left out is not enforced. With no key set, nothing is measured and
`satelle validate --session <session>` and `satelle doctor --session <session>`
behave as without the table.

- `skill_bytes`: the most bytes of one skill, a directory skill counting every
  file in its directory; subject: its path, as `.satelle/skills/<name>.md`,
  `.satelle/skills/<name>` or `.satelle/repos/<repo>/skills/<name>.md`.
- `principle_bytes`: the most bytes of one principle; subject: its path.
- `gate_bytes`: the most bytes one gate loads (its skill, its trigger skill
  and, for a judge, the constitution); subject: `gate <workflow> <gate>`.
- `session_start_bytes`: the most bytes session start prints for each harness
  in use; subject: `session-start <harness>`.

Every size is the one `satelle substrate report --session <session>` prints. The
budgets are read from the control repository's `satelle.toml` and cover the
parts' skills, principles and workflows too; a part's own `satelle.toml` has
no `[substrate]`.

A `[[substrate.exception]]` entry (`subject`, `bytes`) records a file or load
already over its limit. It is accepted at or below its recorded bytes and
refused above them, so an exception may only shrink. An entry whose subject is
now within its limit, whose kind has no budget, or that names nothing measured
is reported as removable. satelle never edits the entry: a story trims the file
or lowers or removes the entry.

`satelle validate --session <session>` refuses each subject over its limit with
no exception, and each above its exception, as `<subject>: <kind> is <n> bytes,
over its limit of <limit> bytes ([substrate] <key>)`, and lists removable
exceptions without failing; with `--json` every finding is under
`substrate_budget`, with its verdict (`over`, `above_exception`, `excepted`,
`removable`). A budget finding fails the check but never stops the kernel
opening; a limit that is not a positive number, an exception with no subject
or no positive `bytes`, a subject listed twice and an unknown key in the table
are configuration problems. `satelle doctor --session <session>` reports a
`substrate-budget` issue for each refused subject, and a note for each one
over its limit that its exception holds and for each removable exception.

`session_start_bytes` stands beside `.satelle/harness.toml`'s
`[<harness>] context_limit_bytes` (below) without changing it.
`context_limit_bytes` is a per-harness switch: over it, session start prints
the `[hook] inject` files as an index, and doctor's `context` check judges it.
`session_start_bytes` is a ceiling on the bytes session start prints in
whichever form that switch chose, enforced by validate and reported by doctor.
Each is set on its own.

## pack.toml

A pack is a set of skill directories under `.satelle/skills/` defined by
`.satelle/skills/<entry>/pack.toml` in its entry skill's directory (whose
`SKILL.md` is the wiring guide). A pack ships skills only, never workflows.

    name = "<pack-name>"            # required, unique across packs
    version = "<version>"           # required
    skills = ["<member-skill>"]     # required; each must exist as skills/<member>/SKILL.md

    [needs]                         # optional; declares what the pack needs
    scripts = ["<script>"]          # optional
    agents = ["<agent>"]            # optional
    network = ["<host>"]            # optional
    secrets = ["<secret>"]          # optional

`satelle validate --session <session>` refuses a `pack.toml` in a directory
without `SKILL.md`, a symlinked or non-regular `pack.toml`, a duplicate pack
`name`, a missing or blank `name`, `version` or `skills`, an invalid,
duplicate or missing member skill (every member must be a skill directory
`skills/<member>/SKILL.md`, not a single-file `skills/<member>.md`), or an
empty entry under `[needs]`. Because `pack.toml` defines no gate or
permission, it is decoded leniently: an unknown key is reported by
`satelle validate --session <session>` (under `unknown_keys`) and
`satelle doctor --session <session>` (under `unknown-keys`) without failing
validation. The kernel never refuses to load or run a skill for its content,
and loading or running edited pack member skills requires no
`.satelle/packs.toml`.

`satelle pack install <ref> --version <v> --session <session>` fetches a pack
version from the marketplace, verifies it as `satelle pack fetch` does, and
places it under `.satelle/skills/`. The published files are paths relative to
`.satelle/skills/`: one entry directory holding `SKILL.md` and `pack.toml`, and
the member skill directories its `skills` lists, as siblings; a file at the
bundle root, a second `pack.toml`, a directory that is neither entry nor
member, or a `pack.toml` validate would refuse is refused. Install needs a seat
at this worktree on a state whose performer may change the tree, whatever
`[gate] edit_exempt_paths` says, and `[gate] locked_paths` apply to every file
it writes. It refuses a `.satelle`, `skills` or `packs.toml` that resolves
outside the worktree, a skill directory (or single-file skill of the same
name) that already exists and is not recorded as that pack's, and the same pack
at another version; the same version and digest again writes nothing. The
current configuration need not be valid, for example when workflows already
name the pack's skills: install validates the whole configuration as it will
stand with the pack's skills written, and when that is invalid it writes
nothing and the error names each problem. When a
check, the verification or the read fails, nothing is written and
`.satelle/packs.toml` is unchanged. Installed skills are the repo's own to wire
and edit; install never merges or overwrites them. It records each pack in
`.satelle/packs.toml`, sorted by ref and path:

    [[pack]]
    ref = "<owner>/<name>"
    name = "<pack-name>"
    version = "<version>"
    digest = "<sha256 of the pack>"
    skills = ["<entry>", "<member-skill>"]   # the directories placed

      [[pack.file]]
      path = "<entry>/SKILL.md"            # relative to .satelle/skills/
      sha256 = "<sha256 as published>"

`satelle pack update <ref> --version <v> --session <session>` moves an
installed pack to another version, fetched and verified as install does; it
does not compare versions, and the installed version again writes nothing. A
file is edited when its sha256 differs from `.satelle/packs.toml` or it is
missing, and an unrecorded local file at a path the new version publishes is
edited too. Every unedited file is replaced by the new version's, removed when
the new version drops it (with any skill directory that leaves empty), and
each file the new version adds is placed. Each edited file is left exactly as
it is and named with its copies,
`.satelle/pack-merge/<ref>/<installed-version>/<path>` and
`.satelle/pack-merge/<ref>/<new-version>/<path>` (`(none)` for a version that
does not publish it); satelle merges nothing: the agent merges them into the
file and then removes `.satelle/pack-merge/<ref>`. The installed-version
copies are fetched from the marketplace and must match the recorded digest.
`.satelle/packs.toml` then records the new version and its published sha256s.
Update needs the same seat and honours the same `[gate] locked_paths` as
install. It refuses a pack that is not installed, a `packs.toml` entry whose
version, skills or file paths are not safe relative names (or whose files lie
outside its recorded skills), a version that is not a single safe name, a
symlinked skill directory or file, a new member directory that already exists
unrecorded, and merge copies an earlier update left at
`.satelle/pack-merge/<ref>`. Like install, it validates the whole
configuration as it will stand with the new version's skills written, so a
workflow may already name a skill only the new version provides; when that
configuration is invalid it writes nothing and the error names each problem.
When a check, the verification or a write fails, nothing is written and
`.satelle/packs.toml` is unchanged.

`satelle pack status [--json] --session <session>` lists each pack
`.satelle/packs.toml` records: its ref and version, each recorded file whose
sha256 differs (edited) or that is gone (missing), shown as
`.satelle/skills/<path>`, and the newest version the marketplace serves (the
pack's latest version; it does not compare versions). Local edits are
expected and never fail it. It needs no seat and writes nothing. It refuses a
symlinked `packs.toml`, skills directory, skill directory or file, a
`.satelle` that resolves outside the worktree, and a recorded ref or version
that is not a plain name (letters, digits and `. _ + @ / -`, not starting with
`-`). With no pack installed it never contacts the marketplace. When the
marketplace cannot be read, each pack's `newest_error` says so and it still
exits 0. `--json` prints `{"packs": [{"ref", "name", "version", "edited",
"missing", "newest", "newest_error"}]}`. The shipped doctor check
`satelle-pack-version-check` runs it and reports a newer version (below,
under doctor.toml).
`satelle pack remove <ref> [--force] --session <session>` deletes each file
`.satelle/packs.toml` records for an installed pack whose sha256 still matches,
prunes each skill directory that leaves empty, and drops the pack's entry from
`.satelle/packs.toml` (the file stays, empty when no pack is left). It contacts
no marketplace. A recorded file whose sha256 differs is locally edited: remove
refuses, names each edited file and removes nothing, unless `--force`, which
deletes the edited recorded files too. A recorded file already gone is
reported missing and does not block. A file the pack did not record is never
deleted, even with `--force`: it and its directory are kept and named.
`.satelle/pack-merge/` is left alone. Remove needs the same seat and honours
the same `[gate] locked_paths` as install, refuses a `packs.toml` entry that is
not safe as update does, a symlinked skill directory or file, and a pack that
is not installed; when a check or a write fails, nothing is written and
`.satelle/packs.toml` is unchanged. Remove never edits a workflow: a workflow
that still names a removed skill is reported by
`satelle validate --session <session>`.

`satelle pack publish <entry> --session <session>` publishes the pack defined
by `.satelle/skills/<entry>/pack.toml` for its owner on satelle.dev, named by
the owner's id (see `satelle pack publish --help --session <session>`), at
`pack.toml`'s `version`. It sends the entry and member skill directories as
the working tree holds them (untracked files included), with paths relative to
`.satelle/skills/`, each file's sha256 and the digest `satelle pack fetch`
verifies. The entry and every member must be a plain directory name; a
single-skill pack lists only its entry in `skills`. Publish refuses a symlink
or non-regular file anywhere in those directories, and any layout install
would refuse. Only the owner's admins may publish, and the same version with
different files is refused; in both cases nothing is published. Publish writes nothing locally.
Publish also needs the pack's `--visibility`, who on satelle.dev may see it,
as `satelle pack publish --help --session <session>` lists; it is required and
has no default. A shared pack names each owner it is shared with by
`--share-with <id>`, repeated, and `--share-with` is refused on any other
visibility. A missing or inconsistent visibility is refused before anything is
read or sent.

`satelle pack visibility <ref> --visibility <visibility> [--share-with <id>]... --session <session>`
changes who on satelle.dev may see a pack already published, named
`<owner id>/<name>`, without publishing a version; the visibilities are those
`satelle pack visibility --help --session <session>` lists. Only the owner's
admins may change it, and anyone who is not a member of the owner is told the
pack was not found; a refusal changes nothing. The flags are validated as
publish validates them, and a refused flag or ref sends nothing.
`--share-with` sends the whole shared list, so leaving an id out revokes that
owner's share. Visibility writes nothing locally and needs no seat.

## doctor.toml

`satelle doctor --session <session>` reports what is wrong here, each issue with the command that
fixes it, and changes nothing; the session-start hook runs the same checks
within 2 s. Besides its kernel checks (config, unknown-keys, substrate, volatile, substrate-dir, init, harness,
repos, versions, sync, seats) it
runs what `.satelle/doctor.toml` names:

    [[check]]
    skill = "<name>"            # a type: check skill under skills/
    fix = "<command or advice>" # shown with each issue the check raises

    [[items]]
    name = "<name>"             # unique; reported as open:<name>
    kind = "story"              # and/or tag, category, status (an item selection; one of kind, tag, category is required)
    tag = "<tag>"
    fix = "satelle story get {id}"  # {id} is replaced with the item's id

The substrate-dir check notes each skill, task or remote `[setup]` line whose
shell text reads a `.satelle/...` path relative to the working directory, with
its file, its line and the form to use: `"$SATELLE_POLICY_DIR/..."` (the
verified policy snapshot) for a line in a check skill's check block, since a
check reads trusted policy, and `"$SATELLE_SUBSTRATE_DIR/..."` for a task, any
other skill line, a skill script or a remote `[setup]` line. It changes nothing; the session-start hook skips it. A path that begins with a
variable or a command substitution is anchored and not noted, and neither is a
line inside a heredoc whose delimiter is quoted. A remote's `[connect]` argv
is not read, and the docker-local exception is in
`satelle help remotes --session <session>`.

A check skill runs in the working tree with no item: exit 0 raises no issue
and prints each non-empty line of its output as a note naming the check
(printing nothing adds no note), exit 1 is one issue per line it prints with
the check's fix, any other exit (or a timeout) is one "could not check" issue.
A doctor check must change nothing. An `[[items]]` entry reports each item it
selects that is not in a terminal state of its workflow.
`satelle init --session <session>` ships the check `satelle-pack-version-check`,
which runs pack status (above, under pack.toml) and raises an issue for each
installed pack with a newer version, naming its installed and newest version
and the `satelle pack update <ref> --version <newest> --session <session>`
command; an unreadable marketplace is a note, never an issue. Configure it to have doctor report newer pack versions:

    [[check]]
    skill = "satelle-pack-version-check"
    fix = "in a seat that may change the tree, run the update command the issue names, then merge each edited file it lists under .satelle/pack-merge"

`[repos] max_count` is the most target repositories `.satelle/repos.toml`
may declare before the `repos` check raises an issue; with no key there is no
threshold, and a value that is not a positive integer is a configuration
problem:

    [repos]
    max_count = 8               # optional; no default

`doctor.toml` is its own file, not a `satelle.toml` table, so an older satelle
that does not know it ignores it.

`satelle doctor --resolve --session <session>` fixes what doctor can prove (the service, seats
whose session has ended on this machine or whose item is in a terminal state)
and asks about other orphaned seats.
A file this release ships that the repo lacks it lists with the command that
raises the story for it, the user's decision, and opens no item for it.
The config, substrate, volatile and `[[check]]` findings it puts on one item, for the agent to
fix in one change through that item's workflow; it never edits or commits the
files itself, and opens no second item while that one is open. `[resolve]`
names the item; `satelle init --session <session>` writes `doctor.toml` with it set:

    [resolve]
    kind = "story"              # required: the fix item's kind
    tag = "substrate-fix"       # required: the tag that finds and marks it
    category = "<category>"     # optional; routes the item by [[workflows.rule]]

Kind and tag are required for `--resolve` to open the item, and satelle holds
no default for either: with one unset, `--resolve` opens no item and lists
each finding, naming the `[resolve]` key to set. An item's status is its
workflow's to set, so there is no `status`. While the configuration is invalid no item can be recorded:
`--resolve` then lists the findings with `satelle validate --session <session>` first.

## harness.toml

`.satelle/harness.toml` is optional. It holds one table per harness
(`claude`, `pi`, `agy`, `grok`, `cursor`) with that harness's session-start limit:

    [claude]
    context_limit_bytes = <bytes>

The limit is the size of hook output the harness shows its model inline;
satelle holds no default for it. `satelle hook context` measures what it
would write to stdout for the calling harness with every `[hook] inject`
file printed in full, the harness's envelope included. When that is over the
harness's limit, it prints the session id, the seats, the session guidance
and the doctor block as before, then one line per inject file, its
frontmatter `description` (else its first line) and its path, under a line
saying to read them in full before acting. No file's body is printed, and
nothing is ever cut: the list is printed whole even when it is itself over
the limit. The framing lines come first in both forms and count toward the
measured size. A harness with no table is printed in full, as is a repo with no
`harness.toml`. `satelle validate --session <session>` rejects a table that
is not a harness and a limit that is not a positive number.
`satelle doctor --session <session>` reports a harness in use whose context as
the index is over its limit, naming the limit and the index size; notes a
harness in use whose context with every file inline is over its limit and
whose index fits, naming the limit and the inline size; and notes a harness
in use with no table as unbudgeted, with its size. It is its own file for the reason `doctor.toml` is.

`satelle.toml`'s `[substrate] session_start_bytes` is a separate ceiling on the
bytes session start prints, in whichever form this limit chose; it does not
change this limit, and this limit does not change it (see Substrate budgets).

## The setup checklist

A factory may track a setup checklist under `.satelle/` that
`satelle setup check --session <session>` checks this machine against, and that
`satelle validate --session <session>` fails on when its front matter is
invalid. Its file, front matter and output are described in
`satelle setup check --help --session <session>`.

## init.toml

`.satelle/init.toml` is the repo's own file for the files this release ships.
`satelle init --session <session>` in a repo that already has a `satelle.toml` writes
nothing under `.satelle/`: it lists each shipped file the repo lacks, and
`satelle doctor --session <session>` reports each one. Adding them changes the substrate,
so it is a substrate story, and raising it is the user's decision. That story's
session writes each file itself, from `satelle init --print <path> --session <session>`,
which prints one shipped file exactly.

    category = "substrate"      # the printed story command's category
    removed = ["skills/satelle-workflow-standard.md"]

`category` is the category the printed story command carries
(`satelle story create --category <category> ... --session <session>`); a new
repo's file names one. A repo that names none gets no command:
doctor reports the key and the categories its workflow rules select, and
naming it is itself a substrate story. `removed` records shipped files the repo
removed on purpose (paths relative to `.satelle/`); init and doctor then do not
report them. An entry that is not a file this release ships, or that names
`satelle.toml` or `init.toml`, is a configuration problem. It is its own file,
not a `satelle.toml` table, so an older satelle still opens the repo.

## ui.toml

`.satelle/ui.toml` is optional. Its `[tag_colours]` table maps a tag, or a
tag key, to one of the palette colours `fail`, `warn`, `ok`, `accent`,
`muted` and `note`:

    [tag_colours]
    "priority:high" = "warn"
    surface = "note"
    "team:core" = "accent"

The first entry colours one tag, the second every tag with the key
`surface`, the third a tag satelle gives no colour of its own. An entry for
a whole tag wins over one for its key. An entry overrides the
default colour satelle gives a conventional tag (`satelle help satelle --session <session>`)
or colours any other tag; a workflow chip takes a colour from its name until
an entry names it. satelled reads the file from the repo's next full push.
`satelle validate --session <session>` rejects an empty key and any colour
outside the palette. With no `ui.toml` the conventional tags keep their
defaults. It is its own file for the reason `doctor.toml` is.

## volatile.toml

A volatile literal is text that goes stale on its own: a version string,
"currently", a model id, an item id presented as the current one.
`.satelle/volatile.toml` names the patterns that find them:

    paths   = ["<glob>"]        # extra files to read, of any extension
    exclude = ["<glob>"]        # files never read, whichever list found them
    exempt  = "<marker>"        # a line containing it is not reported; "" = no marker
    dated   = '<regexp>'        # a line it matches is not reported; "" = none exempt for a date

    [[pattern]]
    name  = "<name>"            # unique; named in each finding
    match = '<regexp>'          # Go regular expression (RE2), run on each line

    [[upstream]]
    files = ["<glob>"]          # files another repo or path owns
    owner = "<owner>"           # named in each of their findings
    fix   = "<command>"         # optional: brings the fixed files here

The files read are every `*.md` under `.satelle`, plus every regular file a
`paths` glob matches, minus every file an `exclude` glob matches; a file is
read once however many lists find it, and a symlink is never followed. Globs
are slash-separated and relative to the directory that holds `.satelle`; `**`
stands for any number of whole segments. A glob may not be empty or absolute
or hold an empty, `.` or `..` segment: that, a nameless or duplicate pattern,
or a `match` or `dated` that does not compile is a configuration problem. The shipped
`exclude` leaves out run records (`.satelle/runs`), testdata fixtures and
`.git`; the list is the repo's to change, and nothing else is left out.

A line is not reported when it matches `dated`, which the shipped file sets
to a YYYY-MM-DD date so dated history stays, or holds the `exempt` marker;
with `dated` unset no line is exempt for carrying a date. A satelle older than
the one that reads `dated` refuses the key. Also, and in a Markdown file no line of a fenced code block
(``` or ~~~, the fences too) is read: a script's variables are not prose. Each
other line gives one finding per pattern it
matches: `<file>:<line>: volatile: <pattern> — "<text>" matches <regexp>`.
`satelle validate --session <session>` lists them (the `volatile` list with `--json`) without
failing; `satelle doctor --session <session>` reports each as a `volatile` issue, and `--resolve`
puts them on the fix item. With no `volatile.toml`, or no
`[[pattern]]` in it, nothing is reported: satelle holds no patterns of its
own. `satelle init --session <session>` writes the default patterns when the file is absent, and
the repo edits its copy to change, add or remove them. The shipped file flags
version strings, the present-tense phrases "currently", "now is" and "at the
moment" (not bare "current" or "latest", which are mostly relational: "the
item's current state"), and item ids presented as current, and
holds a commented `model-id` pattern that a repo enables by uncommenting it
and listing the vendors whose models it uses: satelle ships no vendor list. It is its own file for
the reason `doctor.toml` is.

An `[[upstream]]` entry names files another repo or path owns, such as skills
vendored from a lane repo that must match it byte for byte. They are still
read, so a real hit is never dropped: each finding's text ends `owned by
<owner>`, and doctor's fix says to fix the line at the owner and bring the
file here (running `fix` when given), not to edit it in place. An entry with
no `files`, a bad glob or no `owner` is a configuration problem. A satelle that
predates `[[upstream]]` refuses the table, so add one only once every machine
runs a satelle that reads it.

When a first `satelle init --session <session>` writes `volatile.toml` it says so on one
line with the number of lines the check then flags, so a repo that gains the
check sees what it turned on.

Runtime state — the ledger, attachment blobs, the sqlite cache and logs — lives
under `~/.satelle/<repo-key>/` (`satelle runtime path --session <session>`), shared by every
worktree of the repository. `~/.satelle/config.toml` holds machine settings:
satelled's port and address, this machine's projects (`satelle help projects --session <session>`) and the hosted server.

`[service] supervisor` names who runs satelled and the sync on this machine:
`systemd`, `launchd` or `external` (another supervisor, such as a container's).
Unset, satelle detects systemd or launchd as before; `systemd` and `launchd`
name the manager doctor checks, as detection would. Under `external` doctor
reads no unit, launch agent or timer: versions checks that satelled answers on
`/healthz` at the `[service]` port, sync checks that the project's last
automatic sync pass is under 2 minutes old, and `doctor --resolve` installs and
restarts nothing, saying the supervisor runs satelled and the sync. Set it with
`satelle settings set service.supervisor external --session <session>`; any other value is refused.
