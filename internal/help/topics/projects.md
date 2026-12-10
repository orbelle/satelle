# Projects and workspaces

A **project** is a repo or directory. This machine's projects are listed in
`~/.satelle/config.toml` `[projects] paths` and managed with
`satelle project add|remove|list --session <session>`; satelled shows them on its Projects page. A
project is bound to at most one satelle.dev project
(`satelle project bind|create|show --session <session>`), recorded on this machine only.

`satelle project bind` (and `satelle project create --bind`) records the binding
and adds the repo to this machine's projects; it makes no sync of its own.
`satelle ledger follow --session <session>` (`satelle-follow.service`) owns sync and syncs the bound
repo within seconds; the sync timer (`satelle-sync.timer`, see
`satelle help ledger-store --session <session>`) is the fallback, and skips the
store work of a project follow is connected for, or whose server follow
records in backoff until that backoff period ends.

Bind, and each sync pass, also record in the binding
(`~/.satelle/<repo-key>/project.toml`) the satelle.dev workspace the project
is in, that workspace's kind (personal or team), and the signed-in identity
that confirmed them. A failed or unmatched lookup keeps what was recorded, so
a recorded team kind is never lowered by satelle.dev being unreachable, and a
bind or pass with nobody signed in keeps the recorded identity. A team kind
turns on the story owner rule (see `satelle help edit-gate --session
<session>`), and an agent session cannot rebind a team-bound repo: a person
runs `satelle project bind --session <session>` from their own terminal.

A **workspace** is a collection of projects on satelle.dev, personal or team.
`satelle workspace list --session <session>` lists yours; `satelle project create --workspace <id> --session <session>`
creates a project in one.

A satelle.dev project can be bound to GitHub repositories by installing the
satelle GitHub app on them (on satelle.dev). `satelle github review --pr N --sha
S --event E [--body-file F|-] [--item ID] --session <session>` then publishes a pull-request review as
the app on the repository satelle.dev resolves for the item among the
project's bound repositories, never one the command names; the event and body
are passed through unchanged. `satelle github status --sha S --context C
--state S [--description D] [--target-url U] [--item ID] --session <session>` publishes a commit status
as the app, the same way: every value is passed through, and a dry run
(`satelle gate run --session <session>`) publishes none. The item defaults to `SATELLE_ITEM`,
which a gate sets for every check; with neither the command refuses. A project
with no binding is refused (FAILED_PRECONDITION).

A workspace admin moves a repository between projects with `satelle github bind
<owner/name> --project P --session <session>` and frees it with `satelle github unbind <owner/name> --session <session>`;
each prints the repository, the project it is bound to and the project it left.
satelle.dev refuses a caller who is not a workspace admin (PERMISSION_DENIED)
and a repository held by a project of another workspace (FAILED_PRECONDITION,
naming it), and the command prints the refusal as satelle.dev states it. These
are not `satelle project bind --session <session>`, which binds this local repo to a project.

The app that reviews this repo's pull requests is the satelle GitHub app (app
5379260, satelle[bot]). The approval check matches that account, satelle[bot]
(id 344745317); reviews by orbelle-reviewer, an internal app, never count.

satelled's Projects page lists this machine's projects: one row per
`[projects] paths` entry, with its counts once the project has pushed.

A repo pushes its partition to satelled when a satelle command there writes
its ledger, when `satelle project add --session <session>` seeds it, and when the automatic
sync pass confirms an added project; a command that writes nothing pushes
nothing. A repo under the temp dir (the system temp dir and `/tmp`) pushes
nothing, added or not.

satelled keeps a partition of a repo that is not one of this machine's
projects, and does not list it. `satelle project partitions --session <session>` lists every
partition and marks those `not-added`; `satelle project prune <repo_key> --session <session>` drops
one. The automatic sync pass removes a project whose path no longer exists
from `[projects] paths` and drops its satelled partition; `satelle project
add <path> --session <session>` registers it again. `satelle status --session <session>` in a repo
that is bound to a satelle.dev project but is not one of this machine's
projects says so and names `satelle project add --session <session>`.
