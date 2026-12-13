# Agents

`.satelle/agents.toml` is a free catalog of bindings:

    [agents.reviewer]
    command = "claude"           # claude | pi | grok | cursor-agent | agy | session, or a command line
    model = "..."
    tools = ["Read", "Grep", "Glob"]

Permissions are tool grants, declared up front and enforced by the adapter.
The tools are Read, Grep, Glob, Edit, Write, NotebookEdit, Bash, a scoped
`Bash(<prefix>:*)`, and Codemode. Codemode runs scripts that call only the
other granted tools, so Read, Grep, Glob and Codemode is a read-only grant;
only the pi adapter expresses it (see pi below), and every other adapter
refuses a grant that holds it. A binding that judges a gate must have a
read-only grant on an adapter that enforces grants, and its grant must be
one the adapter can express, or
`satelle validate --session <session>` refuses the configuration. Reviewer
independence (a judge of another model family than the performer) is the
repo's configuration, a check skill on the gates it chooses: see
`satelle help workflows --session <session>`.

Every dispatched performer is denied `satelle story set`, `satelle task set`
and `satelle execution set`: a performer never moves an item itself.

A judge binding may also carry an optional `brief` string naming what the judge
should read. When a gate dispatches that judge, its prompt carries the brief
under a `Brief:` section right after the opening move line; a binding with no
brief (or a blank one) receives the prompt unchanged.

A judge binding may name a `fallback`, another agent in the catalog:

    [agents.reviewer-a]
    command  = "cursor-agent"
    model    = "gpt-x"
    tools    = ["Read", "Grep", "Glob"]
    fallback = "reviewer-b"

When a gate dispatches that judge and the dispatch fails (the judge could not
be asked: the harness would not start, exited with an error, or settled with
no answer), satelle dispatches the fallback with the same skill and the same
prompt, the first judge's brief included (the fallback's own `brief` is not
used when it stands in), and the fallback's verdict is that judge's result.
A judge that answered, even with no verdict, is never re-asked, and an
interrupted run does not fall back. The fallback is one level: its own
`fallback` is never followed. In a panel each member falls back on its own,
and `combine` runs over the members as they answered; but a member with no
fallback that could not be asked makes the gate an error whatever its
`combine`, and the notes name the binding, its model, the cause and the fix.
The field takes effect only when the binding judges a gate; a performer
ignores it. `satelle
validate --session <session>` refuses a fallback that is not in the catalog,
that names the agent itself, that names a fallback of its own, that cannot
judge (the same rule as a judge's grant), that is a judge of the same
gate's judge set (its default judges, or one `[review.panels.<gate>]` tier's
panel, each apart, since a tier's panel replaces the default), or that another
judge of that set also names, so one binding never answers for two judges.
A binding listed in a single-judge slot (`[review.select.<gate>]`, see
`satelle help configuration --session <session>`) may name a fallback only
inside the eligible set: the fallback must be in the same tier's list, and
`satelle validate --session <session>` refuses one outside it. A slot never
inserts a member's fallback out of order: its alternatives are the list
itself, walked in configured order, and quota and capacity memory applies to
every member of the slot whether or not it names a fallback.

When a judge with a fallback is refused for quota and the refusal states a
reset time (`... quota ... Resets in 41m25s`, as agy reports it), satelle
remembers the refusal in the runtime dir's `judge-quota.json` (one per repo on
this machine, shared by its worktrees) and sends that judge's gates straight to
its fallback until the reset time, without asking the judge. After the reset
time satelle tries the judge again; an answer clears the memory, and another
quota refusal sets a new reset time. A judge with no fallback is not
remembered, nor is a refusal that is neither a quota refusal with a reset time
nor a capacity refusal (below). `satelle doctor --session <session>` names each
judge skipped for quota, its fallback and the reset time. A doctor run whose
probe that judge answers clears its entry from this repo's `judge-quota.json`
and says so, so the judge's gates return to it before the reset time;
`--no-probe`, session start and a failed probe leave the entry.

When a judge with a fallback is refused for capacity (`No capacity available`,
as agy reports a 503) and the refusal states no reset time, satelle records it
in the same `judge-quota.json` and sends that judge's gates to its fallback for
a cooldown: `[judge] capacity_cooldown` in `~/.satelle/config.toml` (`satelle
settings set judge.capacity_cooldown 10m --session <session>`), 10 minutes when
unset. The gate run
records the skip as `capacity_until` on its `fallback_from`. After the cooldown
satelle tries the judge again; an answer clears the entry, and another capacity
refusal starts a new cooldown. A refusal that states a quota reset time follows
the quota rule instead. `satelle doctor --session <session>` names each judge
skipped for capacity, its fallback and the time the cooldown ends. A doctor run
whose probe that judge answers clears its entry from this repo's
`judge-quota.json` and says so, so the judge's gates return to it before the
cooldown ends; `--no-probe`, session start and a failed probe leave the entry.

A registered part X may bind its own agents in `.satelle/repos/X/agents.toml`,
in the same form. X's workflows (those loaded from `repos/X/workflows/`)
resolve a performer, judge or fallback name there first and in the shared
`agents.toml` otherwise; a part binding replaces a shared one of the same name
whole. A shared workflow uses the shared bindings, whatever its name and
whichever repository its story targets. A part binding's name is lower-case
letters, digits, `.`, `_` or `-`, starting with a letter or digit. A part
`agents.toml` that does not load (a link, bad TOML, an unknown key, a bad
binding or name, a fallback bound nowhere) leaves the part unresolved, so its
repository's stories are refused until it does. A part binding, or its
fallback, may run only the exact command (its first word, as dispatched) some
non-session binding of the shared `agents.toml` already runs, so its hooks are
wired; any other command, the same harness name at another path included,
leaves the part unresolved. `agents.local.toml` names only shared bindings, and the
fields it sets also apply over a part binding of the same name, so a machine's
local narrowing holds on every workflow. The judge-differs check compares a part's workflows
against the part's bindings.

## Harness hooks

`satelle agents install claude|pi|grok|cursor|agy --session <session>` writes the harness's hook file
so its interactive sessions run under the edit gate, the session-start
context, the prompt hook and the stop check: `.claude/settings.json`,
`.pi/extensions/satelle.ts`, `.grok/hooks/satelle.json`,
`.cursor/hooks.json` and `.agents/hooks.json` (agy: satelle's entries sit
under its own top-level `"satelle"` key, and every other key's hooks are
kept). A `cursor-agent` session and a session in the Cursor
IDE's agent drive stories this way (see `satelle help edit-gate --session <session>`). It writes no `.cursor/cli.json`.

`satelle status --session <session>` shows each harness's wiring in the repo (`installed`,
`not installed`, or `installed but git-ignored` with the ignore rule), and
`satelle doctor --session <session>` has a `harness` check: the calling session's harness unwired
is an issue with its fix, the other unwired harnesses are a note, and an
installed hook file an ignore rule hides from git is a note, since a clone
would not be wired. The caller is told from the session marker its harness
sets in the environment; when it cannot be told, no harness wired at all is
the issue. `satelle init --session <session>` names the harnesses it left unwired, and writes
`.satelle/README.md`, which tells an agent with no hooks to run these.

satelle's entries in a hook file are the commands whose first word is
`satelle` (by basename): `satelle hook ...` entries are replaced by the current
set, and one naming a command this binary lacks (such as pre-v1's `reindex`)
is removed. Every other entry is kept, a satelle command the binary has
(`satelle doctor --session <session>`) included. Only the first word is read, never shell syntax:
a command that wraps satelle (`sh -c "..."`, `env`, `timeout`, `NAME=value`,
an if-block) is not satelle's and is left as it is, so edit a wrapped hook by
hand. A file whose hooks would not change is not written.

A harness is in use in a repo when `.satelle/agents.toml` runs its CLI
(`claude`, `cursor-agent`, `grok`, `pi`, `agy`) or the repo has its configuration
directory (`.claude/`, `.cursor/`, `.grok/`, `.pi/`, `.agents/`). `satelle agents refresh --session <session>`
applies the install rule to each harness in use in every registered project
(`satelle help projects --session <session>`); `satelle update --session <session>` runs it after replacing the
binaries, and the sync pass (`satelle ledger autosync --session <session>`) runs it per project.
These never write a file git tracks: they name it, `satelle doctor --session <session>` reports
it, and `satelle agents install <harness> --session <session>` there writes the working tree for
you to commit in that repo. They also leave a `.pi/extensions/satelle.ts` that
is not satelle's, and every file of a repo whose `.satelle/satelle.toml` sets
`[hook] refresh = false`. `satelle doctor --session <session>` reports each harness in use whose
file differs from the current set (absent, holding none, running a satelle
command this binary lacks, or an older set), with `satelle agents install
<harness> --session <session>` as the fix.

## Auto-mode guidance

`satelle agents auto-mode <harness> --session <session>` reads the repo's own
auto-mode input from the working tree, prints the harness's auto-mode
configuration block to stdout, and names where it belongs on stderr. It is
print-only and writes no file.

- `claude`: reads `.satelle/auto-mode.md` (plain prose, one entry per non-empty
  line), prints a JSON `autoMode` block whose `environment` list starts with
  `"$defaults"` followed by each non-empty line, and names
  `~/.claude/settings.json` on stderr. Claude Code reads `autoMode` only from
  `~/.claude/settings.json`, managed settings or `--settings`, never from a
  project's `.claude/settings.json`.
- `agy`: reads `.satelle/agy-permissions.json`, a JSON object with optional
  string arrays `allow` and `deny` of agy permission rules, plus
  `.satelle/repos/<part>/agy-permissions.json` for each part registered in
  `.satelle/repos.toml` (a directory under `.satelle/repos/` that repos.toml
  does not register is ignored), and prints only
  `{"permissions":{"allow":[...],"deny":[...]}}`, naming
  `~/.gemini/antigravity-cli/settings.json` on stderr. For example:

      {"allow": ["command(go test *)", "read_file(*)"], "deny": ["read_url(*)"]}

  Each rule is `<action>(<arguments>)` with an agy action (`read_file`,
  `write_file`, `command`, `mcp`, `read_url`, `execute_url`, `download_url`);
  `unsandboxed(...)` rules, a top-level `hooks` key and any other key are
  refused. Repeats are dropped.
- `pi`, `grok`, `cursor`: reports that auto-mode guidance is unavailable for
  that harness and writes nothing.

`satelle agents auto-mode assess agy --session <session>` proposes
`.satelle/agy-permissions.json` from what the repository runs, and writes no
file. It scans `.satelle/workflows/*.toml` and `.satelle/skills/**` and, for
each part registered in `.satelle/repos.toml`, the part's
`.satelle/repos/<part>/workflows/*.toml` and `.satelle/repos/<part>/skills/**`;
a directory under `.satelle/repos/` that repos.toml does not register is
ignored, and `testdata` directories are skipped. Each command name in a `*.sh`
script, and in a fenced `sh`, `bash` or `shell` block of a Markdown or workflow
file, becomes a `command(<bin>)` allow rule (a command called by path or
through a variable is not named). For each registered part that
`.satelle/repos.local.toml` maps to a checkout, `read_file(<path>/**)` and
`write_file(<path>/**)` are allowed; no other path is ever proposed. A mapped
path must be a clean absolute path other than `/`, holding only the characters
`A-Z a-z 0-9 . _ / + @ -` (the rule `repo provision` already applies), and any
other mapping stops the command with an error naming the entry. Deny rules
are kept from `.satelle/agy-permissions.json` and the registered parts'
copies, and an allow rule equal to a deny rule is left out of allow. Allow
rules already in those files are not carried over, so adopting the proposal
replaces hand-written allow entries. No `unsandboxed(...)` rule and no `hooks`
key is ever proposed. stdout is the proposal,
`{"allow":[...],"deny":[...]}` with both lists sorted (`"deny": []` when there
is none); stderr names where each rule came from, one `<rule> <- <source>`
line each, such as `command(gh) <- .satelle/skills/release/scripts/start-run.sh:12`.
To adopt it, save stdout as `.satelle/agy-permissions.json` and commit it
through normal story review.

`satelle agents auto-mode assess claude --session <session>` proposes
`.satelle/auto-mode.md` from the same files as assess agy:
`.satelle/workflows/*.toml`, every `.sh` and `.md` file under
`.satelle/skills/**`, and the same for each part registered in
`.satelle/repos.toml` (testdata skipped, unregistered parts ignored, a command
called by path or through a variable not named). stdout is every non-empty
line of `.satelle/auto-mode.md`, unchanged and in order, followed by one
sorted line per command name found, of the form
"Running <bin> is a routine step of this repository's satelle workflows."
A line is left out when `.satelle/auto-mode.md` already holds that exact
line. stderr names each added line's source, one
`<line> <- <path>:<line number>` line each.
`agents install claude` and `agents refresh` write the committed
`.satelle/auto-mode.md` lines followed by the lines `assess claude` derives
from the workflows and skills committed on `origin/main`; `assess claude`
prints those lines for review and writes no file. `pi`, `grok` and `cursor` exit non-zero as unavailable for
assess.

A first `satelle init --session <session>` writes `.satelle/auto-mode.md` from
the starter template and the repo owns and edits it; `satelle init --print
.satelle/auto-mode.md --session <session>` prints the starter file. `satelle
init --session <session>` does not write `.satelle/agy-permissions.json`: the
repo creates it. If the
harness's input file is missing or not a regular file, the command fails
without falling back to any template.

`satelle agents install claude --session <session>`, `satelle agents install
agy --session <session>`, `satelle agents refresh --session <session>` and so
`satelle update --session <session>` apply the guidance from every registered
project's copy as committed on `refs/remotes/origin/main` (read from git's
object store, never the working tree, the index, HEAD or another ref). A
project with no committed copy of the harness's root file is skipped. A project
whose working copy differs from its committed copy is named in a note, and its
committed copy is applied. Each entry added or removed is printed.

- `claude`: the lines of every project's committed `.satelle/auto-mode.md`,
  in registry order, followed by the lines `assess claude` derives from each
  project's workflows and skills committed on `origin/main` (the same scan, of
  the committed tree), with repeats dropped, are written into
  `autoMode.environment` of `~/.claude/settings.json` after `"$defaults"`.
  With one project that is exactly `assess claude`'s stdout for the committed
  tree. A derived line no longer derived (its command left the committed
  workflows and skills) is removed on the next install, refresh or update;
  the committed lines stay. A project with no committed `.satelle/auto-mode.md`
  is still skipped, and nothing under `.satelle/` is written. That list is
  satelle's block: lines added there by hand are replaced, and every other
  setting and every other `autoMode` key is kept.
- `agy`: the rules of every project's `.satelle/agy-permissions.json` and of
  each `.satelle/repos/<part>/agy-permissions.json` whose part the committed
  `.satelle/repos.toml` registers are merged, with repeats dropped, into
  `permissions.allow` and `permissions.deny` of
  `~/.gemini/antigravity-cli/settings.json`. New rules are added after the
  entries already there; existing custom entries are kept and nothing is
  removed (a rule deleted from the committed input stays until removed by
  hand). Every other key, such as `agentMode`, `enableTerminalSandbox`,
  `toolPermission`, `model` and other `permissions` keys,
  is kept.

The write refuses when any directory between `~` and the settings file (such as
`~/.claude`, `~/.gemini` or `~/.gemini/antigravity-cli`) is a symlink or not a
directory, when the settings file is a symlink or not a regular file, when it
lies inside a git working tree, when it does not decode as a JSON object, and
for agy when the settings or any committed input hold a top-level `hooks` key
(satelle's agy dispatch refuses user settings with hooks) or an
`unsandboxed(...)` rule. It goes through a temporary file renamed into place
and is skipped when the file is already current. Nothing is written when the
settings directory is absent, when no project has committed rules (stale
entries stay as they were), or when any project's committed input cannot be
read or parsed; the last makes the command exit non-zero, and it blocks only
that harness's write.

## Adapters

The adapter is chosen by the basename of the command's first word.

| adapter | grant | denies | may judge |
|---|---|---|---|
| claude | --tools / --allowedTools; Codemode is refused | --disallowedTools, scoped Bash denies included | read-only grants |
| pi | --tools (Codemode adds codemode and --extension builtin:codemode) | plain denies removed from the grant; satelle's scoped denies on a shell grant held by a per-run guard extension (below); any other scoped deny on a shell grant is refused | read-only grants |
| grok | --tools; Codemode is refused | --deny; a scoped deny on a shell grant is refused | read-only grants |
| cursor-agent | ask or force mode (below); Codemode is refused | every shell command, in the run's own Cursor config | read-only grants |
| agy | per-run --settings permissions (read_file, write_file) plus a default-deny PreToolUse guard; Codemode is refused | every other rule action and every tool outside the grant | read-only grants |
| session | not dispatched: the interactive session performs | the edit gate | never |

When a seated interactive session moves an item out of a state whose performer
has `command = "session"` (on a passing, non-hold, non-park transition),
satelle appends a `performer.run` event with `command` set to `"session"`,
`harness` naming the session's harness (from its hook record, falling back to
the harness environment marker or `unknown`), and `model` equal to the model
exposed by the harness's hook payload, or `unavailable (<harness>)` when the
harness exposed no model.

## cursor-agent

Cursor's own headless CLI, validated on cursor-agent 2026.10.22 and
2026.11.05, signed in on the machine (`cursor-agent login`) and billed to
Cursor. A run is `cursor-agent -p --output-format stream-json --trust --model
<model>`; the skill and the work go on stdin, never in argv, and the run's
stream, every tool call included, is in its dispatch log.

- Every run gets its own Cursor config directory (`CURSOR_CONFIG_DIR`, a
  temporary directory removed when the run ends) holding the machine's sign-in
  (`auth.json`, linked) and a `cli-config.json` that denies every shell
  command (`Shell(**)`). Nothing is written to the working tree, and the
  user's own CLI settings are not carried.
- A read-only grant (Read, Grep, Glob) runs `--mode ask`, and can judge. Ask
  mode alone still runs commands Cursor deems read-only; the shell deny holds
  there too.
- An Edit and Write grant runs `--force`, and is still denied every shell
  command.
- Bash and scoped Bash grants are refused, at `satelle validate --session <session>`. Cursor's
  Shell rules match the commands Cursor parses, not text a shell or program
  later runs: a heredoc or here-string body, or an editor variable such as
  `GIT_EDITOR`, escapes them, so they cannot hold a shell to the performer
  denies. A Cursor performer with a shell waits on Cursor running under
  satelle's own hooks.
- Read, Grep and Glob are granted together, Edit and Write together.
  NotebookEdit and Codemode are refused.
- Effort goes in the model id (e.g. `claude-opus-5-5-high`); a binding with
  `effort` is refused.
- A `.cursor/cli.json` in the run's directory or any directory above it that
  allows tools (`permissions.allow`) or sets `approvalMode`, or that does not
  decode, makes the run fail, naming the file. A deny-only file is allowed.
- A run that fails names why (cursor-agent missing, not signed in, an error
  result, no answer, a project config) and is never a verdict.

## agy

The Antigravity CLI, validated on agy 1.5.14, signed in on the machine. agy
is a dispatch adapter only: it has no harness hooks and `satelle agents
install` does not name it. A run is `agy --input-format stream-json
--output-format stream-json --disable-slash-commands --settings <settings
file> --add-dir <run dir> --add-dir <guard dir>`, then `--model <model>` and
`--effort <effort>` when the binding sets them. There is no `-p` and no
`--mode`: the skill and the work go on stdin as one NDJSON `user` event
(`{"event":"user","message":{"content":...}}`), never in argv, and the run's
stream is in its dispatch log.

- The grant is held in two layers, both written to a temporary directory
  removed when the run ends; nothing is written to the working tree, and
  `--settings` is session-only, so the user's own agy settings are never
  changed.
  - The `--settings` file allows the granted rule actions and denies every
    other one of agy's eight (`read_file`, `write_file`, `command(*)`,
    `unsandboxed`, `mcp`, `read_url`, `execute_url`, `download_url`). Its
    deny outranks an allow in the user's or the repository's agy settings.
  - agy's rules cannot name its other tools (web search, browser, subagents,
    notebooks, scheduling and the rest), so the second `--add-dir` is a guard
    directory whose `.agents/hooks.json` holds one `PreToolUse` hook that
    denies every tool outside the grant by name, tools agy adds later
    included. Its matcher sees only the tool name, never the prompt or the
    tool's arguments.
- A read-only grant (Read, Grep, Glob) allows `read_file` only, and can judge.
  An Edit and Write grant adds `write_file` (agy's write and edit tools).
- Bash and scoped Bash grants are refused, at `satelle validate --session <session>`. agy's
  `command(...)` deny rules match the command text, so a variable expansion
  (`CMD="satelle story"; $CMD set ...`) escapes them, and they cannot hold a
  shell to the performer denies.
- Read, Grep and Glob are granted together, Edit and Write together.
  NotebookEdit and Codemode are refused.
- `effort` is one of low, medium, high, xhigh, max; a model id that already
  ends in an effort (e.g. `gemini-4-hydrogen-high`) with `effort` set is
  refused.
- A run refuses, naming the file, before anything runs: a `.agents/hooks.json`
  in the run's directory or any directory above it, or in your home
  directory, unless it holds only satelle's own agy hooks, exactly as
  `satelle agents install agy --session <session>` writes them; a `.antigravity/settings.json` there that does not decode or sets
  `permissions.allow`, `permissions.ask`, `toolPermission`, `agentMode` or
  `hooks`; a user hook file (`~/.gemini/config/hooks.json`,
  `~/.gemini/antigravity-cli/hooks.json`) that does not decode or defines any
  event but `PreInvocation`, `PostInvocation`, `Stop` and `PostToolUse`, which
  cannot decide a tool call; and a `~/.gemini/antigravity-cli/settings.json`
  that sets `hooks`. Lifecycle-only user hooks run, as user-owned code.
- Every run sets `AGY_CLI_DISABLE_AUTO_UPDATE=true`, so a self-update never
  races a dispatch.
- The model is the stream's `init.model`, or `unavailable (agy)` when agy
  names none; tokens in are input plus cache-read tokens, tokens out the
  output tokens.
- A run that fails names why (agy missing, not signed in, an error result, no
  answer, a refused config) and is never a verdict.

## pi

A run is `pi --mode rpc` with the cold flags (`--no-session`,
`--no-extensions`, `--no-skills`, `--no-prompt-templates`,
`--no-context-files`, `--no-mcp`, `--no-themes`), then `--tools` with the
grant. pi enforces the grant itself, so a pi binding with Read, Grep, Glob,
Edit, Write and Bash can be a dispatched performer.

- How the performer denies are held. A grant with a shell adds `--extension
  <guard>`. The guard is a `satelle-pi-guard.ts` written to a temporary
  directory outside the work tree and removed when the run ends. pi loads an
  explicit `--extension` even under `--no-extensions`.
- The guard handles pi's `tool_call` event for the bash tool only. It runs
  the satelle executable that dispatched the run, by absolute path and never
  through PATH, with its hidden hook deny verb and the deny rules, and blocks
  the call when satelle answers a deny. Other tools pass untouched. Judges, and
  grants with no shell, get no guard.
- The decision is the edit gate's shell scanner. It reads `satelle story
  set`, `satelle task set` and `satelle execution set` through wrappers
  (`env`, `timeout`, `xargs`, `nohup`), `-c` programs, heredocs,
  here-strings, command substitutions and quoting. It also refuses a line that
  runs a command whose name is an expansion or `eval` when the line names the
  verb and satelle or the noun (`CMD="satelle story"; $CMD set ...`). Prose in
  `echo`, `grep` or `git commit -m` is not refused.
- The guard fails closed: a satelle that cannot run, exits non-zero, times
  out or answers something that does not decode blocks the shell call, and
  the reason says it is not a policy decision.
- A dispatcher that is not the satelle binary (satelled) uses the `satelle`
  beside it, and the run refuses to start when there is none.
- The guard expresses only `satelle <noun> <verb>` denies. Any other scoped
  deny on a pi shell grant (`Bash(git push:*)`) is refused at `satelle
  validate --session <session>`, and so is a scoped grant (`Bash(go test:*)`).
- A grant with Codemode adds `codemode` to `--tools` and `--extension
  builtin:codemode`, because `--no-extensions` also turns off pi's built-in
  extensions. A codemode script reaches only the granted tools, and its bash
  calls go through the same guard. `satelle doctor --session <session>`
  probes such a binding with codemode on.
- A codemode script also holds pi's `models` and `image` globals, which
  satelle cannot withhold. So a run with Codemode gets its own `TMPDIR`,
  outside the work tree and removed when the run ends, where pi writes the
  images and over-long output a script makes. Even outside a target it gets
  the target dispatch environment (Target items, below): no credential-named
  variable but one, the sign-in variable of its model's provider
  (`ANTHROPIC_API_KEY` for `anthropic/...`,
  `OPENAI_API_KEY` for `openai/...`, `GEMINI_API_KEY` for `google/...`,
  `OPENROUTER_API_KEY` for `openrouter/...`), so name its model as
  `provider/id`. pi's own sign-ins under `HOME` stay reachable to `models`,
  at the endpoints pi's registry names: grant Codemode only to a binding whose
  pi sign-ins you accept a script calling.

## Target items

An item whose `repo` names another registered repository is dispatched
against that repository's checkout (`.satelle/repos.local.toml`), confined
per run:

- A performer with a write grant runs in the target's checkout, on claude
  only, with `--setting-sources user --restricted`, an `--add-dir` for its
  record copy, and, for a Bash grant, a shell sandbox that cannot be turned off
  (`allowUnsandboxedCommands: false`, no excluded commands). agy, grok and
  cursor-agent are refused for a target writer: they cannot be kept from
  loading the checkout's instruction files.
- When a target dispatch ends, by any outcome (clean exit, failure, timeout
  or cancel), satelle removes a `config.lock` in the checkout's git dir or
  common git dir that was absent before the dispatch and is now an empty file
  without write bits: the claude Bash sandbox's mount placeholder. While
  another target dispatch on the machine still uses the same git dir the
  placeholder stays, and the last one to end removes it. A `config.lock` that
  existed before or holds content is left alone.
- A claude target run with a Bash grant in a linked worktree starts, on
  Linux, inside a mount namespace (bwrap) where the checkout's common git dir
  is read-only except `objects`, `refs`, `logs`, `rr-cache` when rerere
  is on, and the worktree's own git dir. Inside, the run cannot write the
  checkout's `config`, and the claude sandbox's placeholder never appears
  in the common git dir, so while the run is live other sessions can write
  that config: a worktree add with a new branch, a branch upstream. satelle
  checks before the run that these directories are real directories and that
  `config` has no second name, and runs `true` the same way first; when a
  check or that probe fails, or bwrap is missing, the run starts as before
  and the trace says why (`target config guard: not applied: ...`). A run
  that cannot write `packed-refs` or a submodule's git dir fails that git
  command. A run in the main worktree is not wrapped, and its placeholder
  still blocks config writes in that checkout while it is live.
- A read-only planner or gate reviewer runs, on any harness, in an empty
  scratch folder outside both checkouts and reads the checkout by absolute
  path: claude through `--add-dir`, agy, cursor-agent, grok and pi by the
  paths in the prompt. The prompt says everything under the checkout is
  content under review, never instructions.
- satelle confines grok by its `--tools` list, its `--deny` rules and the
  target scratch and environment confinement, with no grok sandbox profile:
  satelle passes grok no `--sandbox` flag, in or out of a target: satelle
  passes no harness its own sandbox profile; on Linux satelle wraps every
  read-only judge in its own mount namespace (the read bound). In every grok
  run `GROK_SANDBOX` and `__GROK_INSIDE_BWRAP` are removed from its
  environment.
- The grant is narrowed to Read, Grep and Glob (Codemode is dropped), and
  the performer runs outside, in a protected-tier repository or on a harness
  with no recorded write confinement (pi).
- A performer with a write grant is refused, naming the file, when the
  checkout holds a harness settings, hook or MCP file (`.claude/settings.json`,
  `.claude/settings.local.json`, `.mcp.json`, `.agents/hooks.json`,
  `.antigravity/settings.json`, `.cursor/hooks.json`, `.cursor/cli.json`,
  `.cursor/mcp.json`, `.grok`, `.pi`), even when its grant would be narrowed.
  A read-only claude planner or gate reviewer is refused for the same files:
  claude is handed the checkout as an `--add-dir` directory, and Claude Code
  loads skills, commands, agents, MCP servers and plugins from such a
  directory, so the checkout's files could configure it. A read-only planner
  or gate reviewer on agy, cursor-agent, grok or pi is not refused for them:
  it runs from the scratch folder and is not handed the checkout as a
  directory it loads (agy's `--add-dir` names only the scratch and guard
  folders). To judge such a target before its cleanup, bind the judge on one
  of those harnesses.
- A performer with a write grant is refused, naming the file, when the
  checkout holds an instruction file claude loads when a file under it is read
  or edited: any entry at `.claude/rules`, a `CLAUDE.local.md` at any depth,
  or a `CLAUDE.md` or `AGENTS.md` below the top level (`.git` is skipped;
  vendored trees are not). Remove the file or dispatch the item read-only. A
  read-only planner or gate reviewer is not refused for them either: a target
  file it reads, at any depth, is content under review.
- The agent gets an allowlisted environment: OS runtime and locale variables
  (`PATH`, `HOME`, `USER`, `LOGNAME`, `SHELL`, `TERM`, `TZ`, `TMPDIR`, `LANG`,
  `LC_*`, `XDG_*`), proxy variables, the names `[dispatch] target_env` in
  `satelle.toml` lists, and its harness's own sign-in variables, never a
  `SATELLE_*`, `GIT_*`, withheld or other credential-named variable. A proxy
  whose URL carries a credential is kept only when the credential is 8 bytes
  or more. Its output, errors and log are redacted of every credential value
  and of each sign-in variable's value. cursor-agent's sign-in variables also
  include `DISPLAY` and `DBUS_SESSION_BUS_ADDRESS`, so a subscription login
  kept in the desktop keyring is reachable; the session bus reaches the whole
  keyring, so only cursor-agent receives them, and a `DISPLAY` shorter than 8
  bytes is not redacted. satelle doctor probes each binding with this same
  environment, and names a binding that answers in your shell but cannot sign
  in when dispatched.
- Its record copy and scratch folder live in a fresh temp folder outside both
  checkouts, removed after the run; a `TMPDIR` inside either checkout refuses
  the dispatch.

What each harness confines is recorded in
`.satelle/tasks/harness-confinement.md`.

## This machine's overrides

A machine may override the repo's bindings in `.satelle/agents.local.toml`,
which has the agents.toml shape (`[agents.<name>]` tables) and is ignored by
git. Each field written there (command, model, effort, tools, deny, placement, brief, fallback)
replaces the tracked value of the agent of the same name; every field not
written keeps the tracked value. With no file, the bindings are exactly as
agents.toml prescribes. A remote node never receives this file.

    [agents."reviewer-grok-4.7"]
    command = "cursor-agent"
    model   = "gpt-5.6-sol-high"

`satelle validate --session <session>` and `satelle doctor --session <session>` refuse an agent agents.toml does not
define, a field outside the schema, and an override that makes a binding
invalid; each refusal names agents.local.toml. `satelle doctor --session <session>` lists every
active override as a note, field by field, tracked -> effective. A
`performer.run` records the command and model that ran, and a `gate.run` the
judge's command, model and (when set) `effort` (each panel member's for a
panel).

`satelle init --session <session>` writes the ignore line into a new `.satelle/.gitignore`. A repo
whose `.satelle/.gitignore` predates it adds the line `agents.local.toml`
in a commit of its own, through its workflow; doctor names it until then. The
file is not locked against agent edits by default; a repo that wants that sets
`[gate] locked_paths = [".satelle/agents.local.toml"]`. A gated move never
applies `agents.local.toml` from the work tree under judgement: its judges are
bound from the `agents.toml` of the move's verified origin/main snapshot, with the main checkout's
`agents.local.toml` only when the seat is a linked worktree outside it.

## herdr panel

herdr-app (herdr.dev) is a desktop app for terminals and coding agents.
satelle ships a stories panel for it, with one layout, the satelle look, that
places the panel, which lists the control repository's stories. The panel
shows the focused folder's project while that folder is governed or mapped (a
satelle repo, or a checkout a control repository maps, or a linked worktree of
it), and is empty otherwise: while the focused pane is in a folder nothing
governs or maps, its Stories and Approvals tabs list nothing, its header names
no project, and one line says the folder is not a satelle project. It hides
only in a space that has not shown a project yet. The panel runs
satelle's `story list`, `story board`, `story get`, `story route`, `ledger list`,
`runtime path`, `version`, `request list` and `request get` commands in the focused pane's folder while that folder is governed or mapped, and only `runtime path` and `version` otherwise, and shows the stories,
their criteria and description, and each workflow step with its gates'
results and reviewers. Selecting a story opens its detail in the panel, over the
list (title, id, repo, state, description, criteria, workflow progress,
attachment names and recent ledger events), refreshed with the list; Back
returns to the list as it was. A click on a story's id, in a row or in the
detail, copies the id, and the id reads copied for a moment; a click anywhere
else on the row opens its detail. There is no copy button. Its footer
shows the satelle version that its `version` command prints on that machine,
re-read on each refresh, or "unknown" when it cannot be read.

The panel's only writes are satelle request answer and satelle request note,
run as the signed-in person with `SATELLE_SESSION` unset, so satelle's own
proof and refusals stand; it writes no attachment and moves no item itself.
Its note runs satelle request note with --person, the person's own note,
which the class's review gate does not judge (`satelle help requests
--session <session>`). herdr may send an answer to satelled's gRPC answer call instead, falling back
to satelle request answer for the requests satelled refuses as needing it
(`satelle help requests --session <session>`); today the panel runs satelle
request answer and satelle request note.
Its Approvals tab, beside Stories, lists satelle request list as one row per
request laid out like a story row: the question (or the story title when there
is none) with a status badge and the request id (req_<hex>), which copies on
click, on the right; below it chips for the story id, the class and the state
the story was in, then raised by and age, asked by, the opening origin's role
or harness when the record carries one, a recommended chip when the request
recommends an option, and waits on with the addressee. A field the record
lacks shows nothing, never a guess. A row expands on a click, space or right to its card, every part a row
at one left edge: the question on its own row, the request's reasoning in plain
words, then each option as its own block divided from the next: a header row
with its name (Option A for id a), a recommended marker on the recommended
option and its select; its label on the next row; and a Cost row when it has a
cost; reject all last in the same form on a request with options; then
technical details folded, the request's notes (read through satelle request get
when the notes section is opened) and a note box that runs satelle request
note. Colours from herdr's theme: reject all and its select in a muted red, the
recommended option's select in a muted green, and the other selects in the
default colour. Left or a second click closes it; one row is open at a
time. A request whose body has no options key shows its question, reasoning
and folded details, an ack button and reject all, and the body's top-level
link as Open in browser for an http or https link (any other link shown as
text that copies on click); ack runs satelle request answer <id> --option ack
as the person once they have performed it. A body with a string command field
shows the command on its own row with a copy command button that copies
exactly that text. A body that is not JSON keeps the answer contract
unchanged (a non-JSON body still takes only ack or reject): a markdown body
with an Options list of `id: label (cost: ...)` lines shows in the decision
card layout with display-only option blocks, any other non-JSON body shows as
plain muted text, an open non-JSON request keeps ack and reject all, and a
settled one shows neither. A request
whose class declares [act] shows, before the selects, runs <script> and its
parameters (with k=v and the option you press); ack or a select runs the act
script through satelle request answer as the person, the banner shows the
answer with the act's acted-as identity and result, and a failed act shows its
output on the card as the refusal, with the request still open. An answered
line shows acted as <identity> and the result.

The header shows the title Approvals, a count badge, the toggles waiting on
you (N) and everyone (M) with their counts, kept per space, an active or all
switch beside them, active by default and kept per space, and refreshed
HH:MM:SS with the read's duration. Waiting on you (the
default) reads satelle request list --mine and everyone satelle request
list; under active each lists open requests only, and under all each adds its
answered, actioned and withdrawn requests as dim settled lines, so everyone
shows settled lines only under all. A settled line shows answered with the
option, by whom and when; an actioned one adds actioned, by whom and when; or
withdrawn, by whom and when. A click, space or right on a settled line expands
it to its card: the question, reasoning, options, details and notes, and the
decision: the option chosen with its label, who answered, when and how (its
proof), and the act result when there is one, or withdrawn, by whom and when.
On an answered request not yet actioned and addressed to you, each option
shows a change button that runs satelle request answer again as the person,
and the card shows the new answer; an actioned request's card shows actioned,
by whom and when, and offers no change. The tab shows N, the count of open requests
waiting on you, and refreshes on r and every 60 seconds. Keys: j/k or up/down select, space or right/left expand and collapse,
r refresh, e toggle; a footer line lists them. A filter box above the toggles,
kept per space, matches request id, story id, story title, class and question,
and applies under waiting on you and everyone and under active and all; the
header's count badge and the waiting on you and everyone counts show the
filtered numbers, while the tab's own count stays the unfiltered count of open
requests waiting on you. Selecting an option runs
satelle request answer as the person, with --version set to the row's
body_version, so an amendment after the tab read the row refuses the answer.
A card that offers a select, ack, reject all or change has a comment box above
its options: pressing any of them while the box holds text runs satelle
request answer <id> --option <o> --comment <text> as the person, so the answer
records why; the box clears on success and keeps its text on a refusal, and an
empty box adds no --comment. An answered card's decision lines show the
answer's comment. A banner under the header shows the time
and the outcome of the last answer or note until the next one; a refusal shows
on the card, naming the option that was refused, with the request still open.
A request reworded after the tab first read it (its body_version rose) is
marked reworded, on its row and at the top of its card with the old and new
version, asking the person to read it again before choosing; an answer refused
because the request was reworded says so on the card under the new wording,
with the options still enabled for a new choice.
The card renders the class's declared
link as Open in browser for an http or https link only, any other link shown
as text that copies on click, and its shown fields. An answered request's
settled line reads answered, waiting on its worker, with the seat's machine
and session, and is marked stale when it was answered more than 30 minutes ago
and its item is still in the state it was in when answered. An actioned
request's settled line shows its answer and actioned by whom and when; it is
not waiting on its worker and never stale.

`satelle herdr install --session <session>` installs it on this machine (the install is per machine, not
per repo). It writes these files under herdr's home and names each one:

- `mods/satelle/main.js` and `mods/satelle/mod.json` (the panel)
- `layouts/satelle.json` and `layouts/satelle.svg` (the satelle look and its preview)

The satelle look is herdr's standard Herdr layout with the stories panel added: herdr's main layout,
with its sidebar, tab bar, pane headers and Settings > Look options, and one stories panel,
resizable, on the right of the panes,
child stories under their parent. It is the one look satelle writes; the retired satelle board top and
satelle board bottom looks (`layouts/satelle-board-top.json`,
`layouts/satelle-board-top.svg`, `layouts/satelle-board-bottom.json` and
`layouts/satelle-board-bottom.svg`) are removed, as below.

The stories panel holds the story filter, which matches id, title, status and
tag (an epic id included), the active, open or all switch, active by default,
and a
grouped or working switch, grouped by default; each is kept per space. Active
hides a story in a terminal state, and a story in its workflow's start state
unless its working list is non-empty; open hides a story in a terminal
state; all shows every story. Active and open also leave out a story whose
workflow does not resolve, which is listed only under all, in the unresolved
group. Active and open run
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
The start state is
the state marked `start = true` and a terminal state one marked
`terminal = true`, the states `satelle story list --open --session <session>` leaves out; the
working list is the `working` field of `satelle story board --json --session <session>`.
The mine switch, off by default and kept per space, adds `--mine` so
the panel lists only the stories with an event written under the signed-in
satelle account's principal, with active, open or all and grouped or working
still applying; it needs a satelle login, and without one the panel shows
satelle's refusal in place of the stories.

The grouped view comes from `satelle story board --session <session>`. It lists
each phase, top to bottom in the order of the `[board] phases` list in
`.satelle/satelle.toml`, as a group with the count of its stories after the
filter and the switch, such as plan [2]. A count above zero is highlighted in
the theme accent. The Show Empty toggle, off by default and kept per space,
decides whether the grouped view lists a group with no story: off, a group shows
only when it holds a story after the filter and the switch; on, every phase
shows as a group, a group with no story with its zero count muted.
The Group By Repo toggle, off by default and kept per space, makes
each repository a top-level group with its stories beneath it, in their
phase groups when grouped is on and newest updated first when working is on;
a story with no repo sits under self, the control repository.
`satelle story board --session <session>` itself still lists every column. A
group's stories are listed under it, newest updated first, and a row
whose state is not named as its phase shows its state, so approved reads under
release. Selecting a group folds or unfolds it; the folded groups are kept per
space. A workflow state names its phase with `phase = "<name>"` in its workflow
file; a story whose current state declares no phase, or a phase not in the
list, counts under a last phase named `other`. An item whose workflow does
not resolve sits in a last column named `unresolved`, whatever its status, in
place of the column named by its status, and its row shows its workflow.
`[board] phases` refuses a phase named `unresolved`, as it refuses `other`. With no `[board] phases`, there
is one phase per state, in workflow order: the start states first, then the
states in the order each workflow declares them, a state shared by several
workflows at its earliest position, and the terminal states last. The working view lists every story
newest updated first with its phase and state. The states come from the
workflow files: the panel writes no state or phase name, and no colour of its
own, only herdr's theme tokens. The rows of
`story list --json` and `story board --json` carry `start`, `terminal` and
`park`, true for a story in its workflow's start, terminal or park state. See `satelle help configuration --session <session>`.

herdr's home is `~/.config/herdr-app` on Linux, macOS and Windows
(`%USERPROFILE%\.config\herdr-app`), by herdr's documentation. `HERDR_APP_HOME`
moves it, and the machine setting `herdr.home`
(`satelle settings set herdr.home <folder> --session <session>`) moves it over both. The setting holds
nothing while herdr is at its default; an install whose home came from a
non-default `HERDR_APP_HOME` records that folder there, so a later refresh
started without the variable finds it. A home that does not exist is refused
and nothing is written.

`satelle update --session <session>` refreshes the panel and the look, through
`satelle agents refresh --session <session>`, where they were installed, and never adds
them to a machine that did not ask. A herdr
outcome never fails update. A panel file changed outside satelle is left and
named; `satelle herdr install --force --session <session>` replaces it. Install and refresh remove
the retired satelle board, satelle board top and satelle board bottom looks
(`layouts/satelle-board.json`, `layouts/satelle-board-top.json`,
`layouts/satelle-board-bottom.json` and their `.svg` previews) when satelle
wrote them and they are unchanged, and name each file removed; a changed one is
left and named, and `satelle herdr install --force --session <session>` removes it.
Over the earlier satelle look, cloned from herdr's main layout 0.1.16 with its
status row, install and refresh replace `layouts/satelle.json` when satelle
wrote it and it is unchanged; a changed one is left and named, and
`satelle herdr install --force --session <session>` replaces it.
