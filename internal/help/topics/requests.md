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

    proof = "unverified"          # optional: terminal or unverified
    answer = "option"             # optional: option or text

    [roles]                       # optional
    ops = ["ada@example.com", "bob@example.com"]

- The class name is the file's name (lower-case letters, digits, dashes).
- `title` is required. `[roles]` maps a role name to its member identities;
  a role has at least one member, and no name or member is empty.
- The file is decoded strictly: an unknown key fails configuration loading.
  `satelle validate --session <session>` lists every problem.
- A request's addressee is one or more identities, or exactly one role named
  in its class's `[roles]`.
- `proof` sets how the person answering is proven:
  - `unverified`, the default: any answer the edit gate lets through. It is
    marked `unverified` on the ledger (the event's `proof`) and in the list
    (`answered_proof`).
  - `terminal`: the person retypes the request id on the controlling
    terminal, as `satelle story record` does. With no terminal the answer is
    refused.
- `answer` sets what an answer carries: `option` (the default), an option id
  from the body, or `text`, free text. A class whose requests are a choice
  declares `answer = "option"` to get the refusal at open (below); a class
  with no `answer` key is answered by option but stores any body, as the
  requests of approval and action classes, acted on outside satelle, carry no
  options.

## Opening a request

    satelle request open <id> --class <class> --file <file> --to <identity> --session <session>
    satelle request open <id> --class <class> --file <file> --role <role> --session <session>

`--to` repeats for several identities; `--file -` reads the body from stdin.
A class that declares `answer = "option"` needs a JSON body with a string
`question` and at least one option (the contract under Answering a request);
any other body is refused, naming each missing field, and nothing is
appended. Any other class (no `answer` key, or `answer = "text"`) stores its
body as given. The command appends `request.opened` to the item's
chain, with a new request id (`req_...`), the class, the body, the addressee
and the item's state, and prints the id. A class the repository does not
declare is refused, naming the declared classes; so is a role the class does
not declare. A request may be opened in any state.

## Withdrawing a request

    satelle request withdraw <request> --session <session>

The command appends `request.withdrawn` to the chain of the request's item. Any
session may withdraw; the event's origin records who did. A request already
withdrawn is refused, naming when.

## Noting a request

    satelle request note <request> --body <text> --session <session>

A note clarifies a request without answering or withdrawing it. The command
appends `request.noted` to the chain of the request's item, with the request id
and the text as given; the event's origin records the writer's identity, so
either party (the person addressed or the agent that opened it) may add one.
The request stays open. A withdrawn request, an unknown id and an empty body
are refused.

## Answering a request

Run `satelle request answer` with the request id and `--option <option id>`,
or `--text <text>` under a text class, and no `--session`.

An answer is a person's word, given from their own terminal with no session
named (SATELLE_SESSION unset, no `--session`), or from the herdr Approvals
tab, which runs this command. The command appends `request.answered` to the
chain of the request's item and prints `answered <id>: <option> (<proof>)`.
The first answer holds.

- Options come from the body's JSON: an object with a string `question` and an
  `options` list, each entry an id string or an object with an `id`; these are
  the ids the herdr Approvals tab shows. Reject all is `--option reject` and is
  always valid, whatever the request's options and class.
- A class with `answer = "text"` takes `--text` (not empty); an option class
  takes `--option` only.
- Refused, appending nothing: a request that is not open (withdrawn, or
  already answered, naming the first answer), an identity outside the
  addressee (naming it, and a role's members), a named session, no satelle
  login, an option the body does not list, and, under the `terminal` proof, a
  missing terminal or a wrong retype.
- An answered request can no longer be withdrawn or noted.

The edit gate refuses `satelle request answer` in agent sessions as a
best-effort guard, at parity with its scan for `satelle story record`; it is
not complete. Known forms it does not follow: a value-taking flag directly
before the noun or verb (`satelle --json request answer`), an expansion
yielding the words at run time (`${IFS}`, `$X`, a substitution such as
`` `echo answer` ``), a here-string target with whitespace (`<<<"x y"`), a
command name built at run time (`eval`), a script written then run, text run
later by a data command, and a harness without satelle's hooks. See
`satelle help edit-gate --session <session>`. So a local answer outside the
`terminal` proof is marked unverified; a verified answer outside a terminal
comes only from sto_d055f1f8, answering on satelle.dev under the person's
login.

## Reading a request

    satelle request get <request> --json --session <session>

Prints the request the id names (its item, class, addressee, status, state and
body) and its notes in the order they were added: each note's time, author
(`-` when the writer was not signed in) and text. An id that names no request
is refused, naming it. `--json` writes one object: the request's row, as the
list writes it, with `notes` as the list of notes rather than their count.

## Listing requests

    satelle request list --open --class <class> --mine --json --session <session>

Every flag is optional. `--open` keeps the open requests, `--class` one class,
and `--mine` those addressed to the identity signed in with satelle login: by
identity, case blind, or by a role whose members include it. Role membership
is read from the class's file at list time, so editing `[roles]` re-addresses
open role requests. Without `--json`, each request prints as one line:
`id status class item addressee`, and an answered request adds its proof
(`id answered class item addressee unverified`).

## JSON fields

`--json` writes a list (`[]` when empty) of rows. The names are a contract read
by other surfaces: fields are added, never renamed.

- `id`: the request id.
- `item`: the id of the item the request is on.
- `item_title`: the item's title.
- `class`: the request's class.
- `class_title`: the title the request's class declares in
  `.satelle/requests/<class>.toml`, read from the configuration satelle loads
  (the control's, for a mapped target); empty when the class is no longer
  declared.
- `addressee`: a list of identities, or a string naming the role as given.
- `state`: the item's state when the request was opened.
- `status`: `open`, `withdrawn` or `answered`.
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
- `notes`: on a list row, the number of notes on the request (`0` when none);
  on `satelle request get --json`, the list of notes in the order they were
  added.
- `last_note_by`, `last_note_at`: the identity that wrote the latest note
  (empty when the writer was not signed in) and when; present only when the
  request has notes.
- `answered_at`, `answered_by`: when and by which identity the request was
  answered; present only on an answered request.
- `answered_origin`: the answered event's origin, in the shape of
  `opened_origin`; present only on an answered request.
- `answered_event`: the `request.answered` event id.
- `answered_proof`: how the person answering was proven, `terminal` or
  `unverified`.
- `answer_option`: the option id answered (`reject` for reject all).
- `answer_body`: the free-text answer, under a class with `answer = "text"`.

Each of `answered_event`, `answered_proof`, `answer_option` and `answer_body`
is present only on an answered request that carries it.

Each note in `satelle request get --json` carries:

- `event`: the `request.noted` event id.
- `at`: when the note was added.
- `by`: the identity that wrote it; empty when the writer was not signed in.
- `body`: the note's text as given.
- `origin`: the note event's origin, in the shape of `opened_origin`.

## Events

`request.opened` (`request`, `class`, `body`, `addressee`, `state`, `session`),
`request.withdrawn` (`request`, `session`), `request.noted` (`request`,
`body`, `session`) and `request.answered` (`request`, `option`, `body`,
`proof`, `session`; the origin is stamped) sit on the item's chain, and leave
the item's status and fields untouched. Only `satelle request open`,
`satelle request withdraw`, `satelle request note` and `satelle request
answer` write them: `satelle ledger append` refuses these kinds,
`request.answered` included. The first `request.opened` for an id holds, and a later one with that id
is ignored; only the first withdrawal of an open request, on the same item's
chain, counts. The first `request.answered` for a request on its item's chain
holds, on an open request or one withdrawn after the answer (the earlier act
holds). A note counts only on the chain of its request's item, and never
changes the request's status. The register is folded by these rules whatever
wrote the events.
