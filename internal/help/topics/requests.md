# Requests

A request is a condition on an item that waits on people: an agent opens it
when it needs a person, and withdraws it when it no longer does. A request is
not a state: the item keeps its status, and several requests may be open on one
item at once. What waits on people is one register, read from the ledger, so
every surface that lists it (this CLI, satelle.dev) reads the same record.

## Classes

A request has a class, which the repository declares in a tracked file,
`.satelle/requests/<class>.toml`. The kernel names no class: a repository
declares the ones it uses, such as decision, approval or action.

    title = "Decision: a choice only a person makes"

    [roles]                       # optional
    ops = ["ada@example.com", "bob@example.com"]

- The class name is the file's name (lower-case letters, digits, dashes).
- `title` is required. `[roles]` maps a role name to its member identities;
  a role has at least one member, and no name or member is empty.
- The file is decoded strictly: an unknown key fails configuration loading.
  `satelle validate --session <session>` lists every problem.
- A request's addressee is one or more identities, or exactly one role named
  in its class's `[roles]`.

## Opening a request

    satelle request open <id> --class <class> --file <file> --to <identity> --session <session>
    satelle request open <id> --class <class> --file <file> --role <role> --session <session>

`--to` repeats for several identities; `--file -` reads the body from stdin.
The body is stored as given. The command appends `request.opened` to the item's
chain, with a new request id (`req_...`), the class, the body, the addressee
and the item's state, and prints the id. A class the repository does not
declare is refused, naming the declared classes; so is a role the class does
not declare. A request may be opened in any state.

## Withdrawing a request

    satelle request withdraw <request> --session <session>

The command appends `request.withdrawn` to the chain of the request's item. Any
session may withdraw; the event's origin records who did. A request already
withdrawn is refused, naming when.

## Listing requests

    satelle request list --open --class <class> --mine --json --session <session>

Every flag is optional. `--open` keeps the open requests, `--class` one class,
and `--mine` those addressed to the identity signed in with satelle login: by
identity, case blind, or by a role whose members include it. Role membership
is read from the class's file at list time, so editing `[roles]` re-addresses
open role requests. Without `--json`, each request prints as one line:
`id status class item addressee`.

## JSON fields

`--json` writes a list (`[]` when empty) of rows. The names are a contract read
by other surfaces: fields are added, never renamed.

- `id`: the request id.
- `item`: the id of the item the request is on.
- `item_title`: the item's title.
- `class`: the request's class.
- `addressee`: a list of identities, or a string naming the role as given.
- `state`: the item's state when the request was opened.
- `status`: `open` or `withdrawn`.
- `body`: the body as given, a string.
- `opened_at`: when the request was opened.
- `opened_by`: the identity that opened it; empty when the writer was not
  signed in.
- `opened_origin`: the opened event's origin: `machine`, `role`, `harness`,
  `worktree`, `identity`, `principal`, and the `session` that opened it, so a
  reader can tell an agent from a person.
- `opened_event`: the `request.opened` event id, an anchor for
  `satelle story wait --since` and a panel.
- `withdrawn_at`, `withdrawn_by`: when and by which identity the request was
  withdrawn; present only on a withdrawn request.
- `seat`: the item's most recently bound live seat, `machine`, `location` and
  `session`; `null` when the item is unseated.

## Events

`request.opened` (`request`, `class`, `body`, `addressee`, `state`, `session`)
and `request.withdrawn` (`request`, `session`) sit on the item's chain, and
leave the item's status and fields untouched. Only `satelle request open` and
`satelle request withdraw` write them: `satelle ledger append` refuses both
kinds. The first `request.opened` for an id holds, and a later one with that id
is ignored; only the first withdrawal of an open request, on the same item's
chain, counts. The register is folded by these rules whatever wrote the events.
