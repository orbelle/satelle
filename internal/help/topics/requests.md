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
    accept = ["person", "relayed", "independent"]  # optional: answer kinds, or [accept] per risk
    blocks = true                 # optional: an open request holds its item

    [roles]                       # optional
    ops = ["ada@example.com", "bob@example.com"]

    [act]                         # optional
    script = "scripts/pr-vote.sh"
    params = ["pr", "vote"]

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
- `[act]` names a script the answering surface runs as the person answering,
  for an act that needs their own login (a pull request vote with their Azure
  login, a break-glass script with their Entra login):
  - `script` is a path relative to `.satelle`, tracked and reviewed like any
    code. It must resolve inside `.satelle`, symlinks included, and be an
    executable file; `satelle validate --session <session>` refuses a class
    whose script does not exist under `.satelle` or resolves outside it,
    naming the class, and every answer checks it again before it runs.
  - `params` names the parameters the script takes (lower-case letters,
    digits, dashes and underscores, each once). A request body supplies their
    values in its `act` object, never code.
  - It runs on the answering machine, in the answerer's environment and login
    without satelle's own tokens (`SATELLE_TOKEN`, `SATELLE_NODE_TOKEN`), from
    the repository root, with no arguments. Its stdin is one JSON object:
    `request`, `item`, `class`, `option`, `text` and `params` (the body's
    declared act parameters). It prints `identity: <who it acted as>` and
    `result: <one line>` on stdout, each at most 200 characters with no
    control character, and exits 0.
  - satelle knows nothing of the external system: the script is the class's
    declaration. Actions that need no person's identity stay with the worker,
    which reads the answer from the ledger.
- `blocks = true` makes the class blocking: while a request of it is open,
  its item is held where it stands. `story set --status` and `story perform`
  on the item are refused, naming the request and its addressee, and the
  session stop hook lets the turn end (the request is the declared wait, on
  its addressee). Answering or withdrawing the request releases the item; a
  note does not. `request.opened` stamps the value, so a later change to the
  class file does not change whether an opened request holds, and a
  `request.opened` with no stamp does not hold. With no `blocks` key a class
  does not block.
- A transition's request. A workflow transition may name a class and an
  addressee, `request = { class = "<class>", role = "<role>" }` or
  `request = { class = "<class>", to = ["<identity>"] }` (see
  `satelle help workflows --session <session>`, A transition's request).
  `satelle story set --status` then opens the request itself, as
  `satelle request open` does (the class's `[review]` and `[assess]` run),
  with a body satelle writes: a question asking whether the item may move to
  the target state, the item's title as the summary, the item id, the
  transition and the class in `details`, and one option, `approve` (reject
  all is added as for every request). Its `request.opened` stamps
  `transition` (`from`, `to`) and `blocks = true` whatever the class's
  `blocks` key, so it holds its item until answered or withdrawn. Any answer
  but reject all (`approve`, or text under a text class) accepts the move;
  reject all refuses it. It cannot be amended, since satelle wrote it. The
  presenting session marks it actioned (`request.actioned`) when the move
  completes or is refused, so the next presentation opens a new request.
- `accept` lists the kinds of answer the class accepts, from three:
  - `person`: the person's own answer, recorded outside an agent session with
    `satelle request answer`, its proof `terminal` or `unverified` as above
    (a terminal and the herdr Approvals tab are not separate kinds).
  - `relayed`: an agent session passes on the person's choice, given where
    they work (a chat, the MCP, Slack), with `satelle request relay`, naming
    its source.
  - `independent`: an agent session records an independent agent's answer
    with `satelle request independent`, naming a reasoning attachment on the
    item.

  With no `accept` key a class accepts person and relayed: the person's own
  answer, or an agent session's relay of it. `independent` is never a
  default; a class opts in by naming it. A class that declares `accept` (a
  list or a per-risk table) is used as written. A kind outside the three, an
  empty list or a repeated kind fails configuration loading, naming the file
  and the kinds. `request.opened` stamps the class's accepted kinds (`person,
  relayed` when it declares none), and every answer is judged against that
  stamp. A `request.opened` with no stamp (opened before stamping existed)
  is still judged as person only. An answer of a kind outside the stamp is
  refused, naming the class and the kinds it accepts, and nothing is
  appended; so the herdr Approvals tab, which runs `satelle request answer`,
  is refused on a class that does not accept person.

  Open requests keep their stamp: a later change to the class file, the
  person-and-relayed default included, does not change what an opened
  request accepts. A request opened before its class accepted a kind is
  refused that kind, and the refusal adds that the class now accepts it and
  that the request is withdrawn (`satelle request withdraw`) and re-opened
  (`satelle request open`) for the class's accept to apply. When the class
  file does not accept the kind either, the refusal is unchanged.

  The policy, not detection, is what keeps an agent from answering a class
  that needs the person: no record on the machine can prove the person typed
  an answer an agent passes on. A class that must have the person's own hand
  declares `accept = ["person"]`. A class with no key accepts a relayed
  answer, recorded with proof `relayed` and its `--source`; a class that
  tolerates an independent answer says so, and has it recorded as such.

  `accept` may instead be a table, `[accept]`, naming the kinds per risk:

      [accept]
      low = ["person", "relayed", "independent"]
      medium = ["person", "relayed"]
      high = ["person"]

  All three keys, `low`, `medium` and `high`, are required, and no other key
  is allowed. Each list gets the list form's checks (not empty, known kinds,
  no repeat), and high's kinds must be a subset of medium's, and medium's a
  subset of low's, so a higher risk never accepts more. A table that breaks
  any of these fails configuration loading, naming the file and the risks.
  `request.opened` of such a class stamps `accept` as high's kinds and
  `accept_by_risk` as each risk's kinds, as the class file says at open; the
  file is not read for them again (see Risk, below).
- `[assess]` names an assessment gate for a class with a per-risk
  `[accept]` (it is refused on any other class). It takes the keys a
  workflow gate takes for a judge: `skill` (a judge skill, not a check, the
  repository's substrate), `agent` or `panel` (agents in the agents
  catalog), `combine` for a panel, and `timeout` (a positive duration such as
  `"5m"`), checked at load as any judge gate is:

      [assess]
      skill = "assess-risk"
      agent = "cold-reviewer"
      timeout = "5m"

  When a request of the class opens, satelle runs that gate on the request's
  item as it runs any judge gate, with the request's id, class, opening
  session and body in the prompt. The judge accepts and names the risk in its
  verdict's `class` (`low`, `medium` or `high`), and satelle appends
  `request.assessed` by gate with that risk, the verdict's notes as the
  reason, and the run's binding, skill and model. A panel's risk is the
  highest that its accepting members name. The fail-to-high rule: a reject,
  an error, a timeout or a `class` that is not a risk appends nothing, the
  request opens, and it stays high; `satelle request open` says why on
  stderr. Opening never fails because the `[assess]` gate did. The binary
  records what the gate returns and never rates a request itself.
- `[review]` names a review gate, on any class. It takes the same keys as
  `[assess]`, checked at load the same way, and `checks` (below). Its
  `skill`, required unless `checks` is given, is a judge skill
  from the repository's substrate, `.satelle/skills`: satelle ships no
  review policy, and the skill says what a request may and may not ask.

      [review]
      skill = "review-request"
      agent = "cold-reviewer"
      timeout = "5m"

  When a request of the class opens, satelle runs that gate on the item
  before request.opened is appended, with the would-be request's class,
  item, session, addressee and body in the prompt. When the gate rejects,
  satelle refuses the open: it prints the gate's notes and appends nothing.
  When the gate could not be run (its judge and fallback unavailable, a
  timeout, no dispatcher), satelle also refuses the open, naming the gate,
  so no request reaches a person unreviewed. When the gate accepts, the
  request opens as without it, and the `[assess]` gate, if any, runs after
  it. The same gate also reviews each `request amend` (the new body) and each
  `request note` an agent writes (its text) before they are appended, with
  the same refusals, so the content an agent shows a person is reviewed for
  the life of the request: the gate judges an agent note, an open and an
  amend, and not a note the person writes. The person addressed writes their
  own note with `satelle request note`, giving the request, `--body` and
  `--person`, from their own terminal with no session named, or from the
  herdr Approvals tab, which passes `--person`; it is not content an agent shows them, so no judge
  delays it (Noting a request, below). The cheap refusals (an answered or
  withdrawn request, an empty note, a body that lacks a question or options)
  come first, for every note, and cost no judge call.

  `[review]` also takes `checks`, a list of check skills from the
  repository's substrate, for a precondition satelle can decide from the
  record without a judge:

      [review]
      checks = ["needs-resolution"]
      skill = "review-request"
      agent = "cold-reviewer"

  On an agent session's `request open` and `request amend`, satelle runs
  each listed check in order before the judge, as it runs a workflow check
  gate: the request's item is the item (`SATELLE_ITEM` and the stdin
  JSON's `id`), and the stdin JSON's `request` object carries the request's
  `id` (empty on an open), `class`, `addressee` and `body` (the new body on
  an amend). A check that exits non-zero, 75 included, refuses the open or
  amend: satelle prints the check's name and output, appends nothing and
  does not dispatch the judge; later checks do not run. When every check
  exits zero, the judge runs as before. The checks do not run for
  `request note`, for a person's own commands (no session named), or for a
  request satelle writes for a workflow transition; the judge still reviews
  those as above. A class with no `checks` behaves as before. A `checks`
  entry that names no skill, or a skill that is not a check, fails
  configuration loading, naming the class file and the entry, and
  `satelle validate` reports it. `skill` is optional when `checks` is
  given: checks without skill is allowed, and the class then has a
  deterministic gate and no judge, so no judge is dispatched for its open,
  amend or note. `checks` is a `[review]` key only; `[assess]` refuses it.

## Opening a request

Before opening, run the check in `satelle help request-writing --session <session>`:
does the choice need raising at all, and can the operator choose from the
question, summary, option labels and costs alone?

    satelle request open <id> --class <class> --file <file> --to <identity> --session <session>
    satelle request open <id> --class <class> --file <file> --role <role> --session <session>

`--to` repeats for several identities; `--file -` reads the body from stdin.
A class that declares `answer = "option"` needs a JSON body with a string
`question` and at least one option (the contract under Answering a request);
any other body is refused, naming each missing field, and nothing is
appended. Such a body whose question, summary, or an option label or cost
carries a backtick, a path or an item or request id is opened, with a warning
naming each such field. Any other class (no `answer` key, or `answer = "text"`) stores its
body as given. Only a class that declares `[act]` checks the body's act
input, its top-level `act` object: a field that is not one of the class's
`params`, a value that is not a string, number or boolean, or an `act` that
is not an object is refused, naming the field, and nothing is appended. A
class that declares no act stores its body as given, `act` included. The command appends `request.opened` to the item's
chain, with a new request id (`req_...`), the class, the body, the addressee
and the item's state, and prints the id. The event also carries `class_title`
(the class's title), `answer` (its answer kind, `option` or `text`) and, on a
role request, `role_members` (the role's members as the class file writes
them). These are stamped once at open as work state of the request, for
surfaces such as satelle.dev that do not read the class files:
`request.amended` never carries them, and a later change to the class file
does not change them. A class the repository does not
declare is refused, naming the declared classes; so is a role the class does
not declare. A request may be opened in any state.

## Amending a request

    satelle request amend <request> --file <file> --session <session>

Rewords an open request that nobody has answered, under the same id. `--file -`
reads the body from stdin. The command appends `request.amended` to the chain
of the request's item, with the request id, the new body and its body version,
and prints `amended <id>: version <n>`. The body given at open is version 0,
and each amendment adds one, so the current version equals the number of
amendments. Refused, appending nothing: an id that names no request, a request
that is not open (naming its status, `answered`, `actioned` or `withdrawn`, and
when), and, under a class that declares `answer = "option"`, a body that lacks a question
or options, with the same refusal open gives; under a class that declares
`[act]`, act input that open would refuse.

## Writing a request

The body is one JSON object, written to the file given to `--file`. A body
that is not JSON keeps the answer contract unchanged (a non-JSON body still
takes only ack or reject): in the herdr Approvals tab a markdown body with an
Options list of `id: label (cost: ...)` lines shows in the decision card
layout with display-only option blocks, any other non-JSON body shows as plain
muted text, an open non-JSON request keeps ack and reject all, and a settled
one shows neither; so do not send one. Every body carries:

- `question`: one sentence that ends in `?`.
- `summary`: why it is asked, in plain words.
- `details`: the evidence (what was checked, file:line, run ids). The
  Approvals tab folds it.

Then exactly one of two shapes:

- **Options**, when a person's choice is the whole answer. `options` is a list
  of objects, each with an `id` (short, lower case, unique), a `label` and a
  `cost`; `recommended` names one option `id`. Reject all is added by satelle
  (`--option reject`), so it is never listed. This is the shape for a class
  that declares `answer = "option"`, which refuses any other body at open
  (Opening a request, above).
- **A link, with no options**, when the act happens outside satelle (a pull
  request vote, a run on another machine). Leave out the `options` key
  entirely and give a top-level `link`: one absolute URL (`https://...`).
  `details` then says exactly what to do there. The herdr Approvals tab
  shows such a request with an ack button and reject all. This is the shape
  for a class with no `answer` key, which stores any body. A request that
  lists no options is answered `--option ack` when the person has performed
  it, or `--option reject`.

Either shape may carry the optional string field `command`: the command the
person runs (a break-glass script, a local command), which a surface may offer
to copy (the herdr Approvals tab shows it on its own row with a copy command
button). It is a convention for surfaces only: the kernel stores the body as
given and does not read `command`.

Under a class that declares `[act]`, the body carries the act's parameters
as a top-level `act` object of the class's `params`, each a string, number
or boolean, such as `"act": {"pr": "3392", "vote": "approve"}`. Only the
class's script runs; the body supplies its parameters, never code.

A choice a select cannot act on, such as an Azure DevOps vote, is a link
request, not options, unless its class declares `[act]`. How the tab renders each field is in
`satelle help agents --session <session>`.

A choice, with options:

    {
      "question": "Which store should the session cache use?",
      "summary": "The cache needs a store before the login story can ship; each choice changes what we run.",
      "details": "Checked internal/session/cache.go:40, which reads one store. Run run_81 timed out on the file store under load.",
      "options": [
        {"id": "redis", "label": "Use Redis", "cost": "one more service to run and back up"},
        {"id": "file", "label": "Keep the file store", "cost": "requests time out under load"}
      ],
      "recommended": "redis"
    }

    satelle request open <id> --class decision --file body.json --role <role> --session <session>

An act outside satelle, with a link:

    {
      "question": "Will you vote Approve on pull request 7?",
      "summary": "The release waits on a reviewer's vote, which only Azure DevOps records.",
      "details": "Vote Approve on PR 7 in Azure DevOps at the link. The build passed (run 4512) and the diff touches only docs/.",
      "link": "https://dev.azure.com/example/project/_git/repo/pullrequest/7"
    }

    satelle request open <id> --class approval --file body.json --role <role> --session <session>

### Lifecycle

- **One open request per question.** Before opening, run
  `satelle request list --open --session <session>`, and do not open a second
  request for a question that already has one. To reword an unanswered
  request, amend it (`satelle request amend`), which keeps its id; to ask a
  different question, withdraw it and open a new one.
- **Answered or acted on elsewhere.** When the answer arrives outside satelle
  (the vote is cast, the run finishes, the person replies in chat), note the
  request with the answer, then withdraw it:
  `satelle request note <request> --body "answered elsewhere: <the answer, where>" --session <session>`,
  then `satelle request withdraw <request> --session <session>`. The order
  matters: a withdrawn request refuses notes.
- **Never record an answer that was not received.** An agent does not run
  `satelle request answer` (the edit gate refuses it), and does not note or
  act on a guessed answer. If a select fails or the answer is unclear, the
  request stays open, or a note asks again. An answer the person did give
  elsewhere (a chat, the MCP, Slack) is passed on with
  `satelle request relay`, and only where the request's class accepts a
  relayed answer.
- **Resume on the answer.** `satelle <kind> wait <item> --for request:<request>
  --since <opened_event> --session <session>` returns when the request is
  answered, withdrawn or noted, printing `request=<request>` and the outcome
  (`answered=<option>`, `withdrawn` or `noted`).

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

The person addressed writes their own note with the same command and
`--person`, from their own terminal with no session named. `--person`
marks the note as the addressed person's own: the class's
`[review]` gate does not judge it. It is refused, appending nothing, under a
named session (`SATELLE_SESSION` set or `--session`), without a satelle
login, and from an identity the request is not addressed to (by identity, or
by membership of the addressed role). The edit gate refuses `--person` in
every agent session (`satelle help edit-gate --session <session>`), so an
agent's note is always reviewed; a person who leaves the flag off is
reviewed too. The herdr Approvals tab's note box passes `--person`.

## Answering a request

Run `satelle request answer` with the request id and `--option <option id>`,
or `--text <text>` under a text class, optionally `--comment <text>` and
`--version <n>`, and no `--session`.

An answer is a person's word, given from their own terminal with no session
named (SATELLE_SESSION unset, no `--session`), or from the herdr Approvals
tab, which runs this command. The command appends `request.answered` to the
chain of the request's item and prints `answered <id>: <option> (<proof>)`.
The latest answer before `request.actioned` holds: until an agent marks the
request actioned (Marking a request actioned), the person may change their
answer by answering again, with every check below, and the list shows the
latest answer; earlier answers stay on the ledger. An answer that repeats
the standing answer of its request (same option, body, comment, answerer and
proof, and no act), such as a second press of the same option in the herdr
Approvals tab, is appended but does not supersede: the standing answer stays
the latest counted answer, and a `request.actioned` naming it still counts.
A class that declares
`[act]` keeps its first answer: a further answer, relay or independent is
refused naming the class's act, before any script runs, and nothing is
appended, so a changed answer never runs an act.

- Options come from the body's JSON: an object with a string `question` and an
  `options` list, each entry an id string or an object with an `id`; these are
  the ids the herdr Approvals tab shows. Reject all is `--option reject` and is
  always valid, whatever the request's options and class. The full body shape
  is under Writing a request.
- A request whose body lists no options (not JSON, no `question`, or no
  `options`) is answered `--option ack` (the person performed it) or
  `--option reject`; the answer is stored as the option `ack`. `ack` is
  refused when the body lists options that do not include it. The herdr
  Approvals tab never offers a markdown option as an answer.
- `--comment <text>` records why with the answer, whether an option, ack,
  reject or text, so the agent that reads it can act on it or re-raise on the
  corrected basis. `request.answered` records it as `comment`; `satelle
  request get` prints it under the answer, and the row shows it as
  `answer_comment`. It is optional and stored as given; a blank comment
  records none. A changed answer replaces it. It is not act input, and it
  never changes which answers are valid.
- A class with `answer = "text"` takes `--text` (not empty); an option class
  takes `--option` only. A text class refuses `--option ack`, as it refuses
  every option but reject.
- Refused, appending nothing: a withdrawn request, an actioned request
  (naming the actioned event), a further answer under a class that declares
  `[act]` (naming the act and the first answer), an identity outside the
  addressee (naming it, and a role's members), a named session, no satelle
  login, an option the body does not list, and, under the `terminal` proof, a
  missing terminal or a wrong retype.
- `--version <n>` names the body version the person saw (`body_version` on
  the row, or the `body version:` line of `satelle request get`). An older
  version than the current one is refused, naming the newer amendment's
  version and time; nothing is appended and the request stays open. A version
  above the current one is refused too. Omitted, the answer is recorded with
  the current version. `request.answered` records the version either way.
- The answer is checked and written on the same chain tail: an amendment that
  lands while the answer is being made is refused like a stale version.
- The herdr Approvals tab passes `--version` with the `body_version` of the
  row it showed, so an amendment after the tab read the row refuses the
  answer.
- An answered request can no longer be withdrawn, noted or amended, nor an
  actioned one (naming the actioned event).
- Under a class that declares `[act]`, every answer but `--option reject`
  (an option, `ack`, or `--text`) runs the act script first, after the
  checks above and the terminal retype, and once only. So `ack` under such a
  class means the person ran the act through the surface. On exit 0 with
  both lines, `request.answered` records `act_identity` and `act_result`
  and the command prints `· acted as <identity>: <result>` after the answer.
  A non-zero exit, a timeout (5 minutes) or a missing or invalid line refuses
  with the script's output (its last 2 KiB): nothing is appended and the
  request stays open. Act input that no longer fits the class as declared
  now (opened before the class declared `[act]` or narrowed its `params`)
  is refused before anything runs, until the request is amended. An act
  that ran when the append then failed is named in the refusal.
- The act is tracking, not proof: `answered_proof` stays `terminal` or
  `unverified`. A relayed answer runs no act and records no act fields.
- A changed answer replaces the whole answer on the row: proof, source, link,
  reasoning, option or text, version and act fields are the latest answer's.

The edit gate refuses `satelle request answer` in agent sessions; it
does not refuse `satelle request actioned` or `satelle request relay`, which
are agent verbs. It is a best-effort guard, at parity with its scan for `satelle story record`; it is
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

### Answering through satelled

satelled's gRPC answer call (`satelle.local.v1.AnswerService/AnswerRequest`,
on satelled's web port, loopback only) writes `request.answered` with the
proof, origin and refusals of `satelle request answer`, for a project whose
chain is held on this machine (listed in `[projects]` with its `.satelle`
checkout here). The answer is the signed-in person's own `unverified` answer
with no session, exactly as `satelle request answer` records it outside a
terminal; an answer `satelle request answer` refuses is refused with its
reason unchanged (`FAILED_PRECONDITION`, reason `ANSWER_REFUSED`), and
nothing is appended.

- It needs this machine's answer key: `answer-key` in the satelle home
  (mode 0600, created by satelled at its first start), sent as the
  `x-satelle-answer-key` metadata. A call without it is refused
  (`PERMISSION_DENIED`) before anything is read. Delete the file and restart
  satelled to rotate it.
- It refuses a request whose class declares `[act]`, `[review]` or the
  terminal proof, a project whose chain is not held on this machine (one
  satelled shows only from its read mirror) and a request not on this
  machine's ledger (`FAILED_PRECONDITION`, reason `NEEDS_CLI`), naming
  `satelle request answer` on a machine holding the chain as the path, and
  appends nothing.
- It never pushes: `satelle ledger follow --session <session>` and the sync timer push the
  appended event to satelle.dev.
- The edit gate refuses any agent session's line that names the call, with
  every spelling it refuses for `satelle request answer`, judging each inline
  program as the text its interpreter receives. The same known limits hold as
  for the verb, with bytes that encode the name as one more. The answer key
  keeps out other OS users; an agent session runs as the person's OS user and
  can read it, as it can read the satelle.dev login in `credentials.toml`, so
  that read is bounded at level 0 (see
  `satelle help edit-gate --session <session>`).

## Relaying and recording an independent answer

    satelle request relay <request> --option <option id> --source <label> --link <url> --comment <text> --session <session>
    satelle request independent <request> --option <option id> --reasoning <attachment> --comment <text> --session <session>

These are agent verbs, run from a named session; `satelle request answer`
stays the person's verb. Each takes `--option` or `--text`, `--comment` and
`--version` as `satelle request answer` does, appends `request.answered` to the chain of the
request's item, records `answered_by` as the identity signed in with satelle
login and names the session on the event. As for `satelle request answer`,
the latest answer before `request.actioned` holds, so a relayed or
independent answer may change an answered request's answer, and a class that
declares `[act]` keeps its first answer.

- `satelle request relay` records proof `relayed`, passing on the choice the
  person made elsewhere. `--source` is required: a free label naming where
  (chat, mcp or slack, for example), not a closed list; `--link` is optional.
  Both are stored as given, with no provider-specific rule. It prints
  `relayed <id>: <option> (relayed <source>)`.
- `satelle request independent` records proof `independent`, an answer from
  an agent that is not the requester. `--reasoning` names an attachment
  already on the request's item (`satelle story attach`) holding its
  reasoning. It prints `answered <id>: <option> (independent <attachment>)`.
- Accepted only where the request's stamped kinds include `relayed` or
  `independent` respectively (see `accept` under Classes).
- The addressee check of `satelle request answer` does not apply: the agent
  records on the person's behalf or on its own reading, and the class's
  policy, not the identity, is the safeguard.
- Refused, appending nothing: a kind the request does not accept (naming the
  class and its kinds, and, when the class file now accepts the kind, that
  the request is withdrawn and re-opened for it to apply), a withdrawn or
  actioned request, a further answer under a class that declares `[act]`, a
  stale body version, an
  option the body does not list, no named session (no `--session` and no
  SATELLE_SESSION), no satelle login, for relay an empty `--source`, and for
  independent a `--reasoning` attachment that is not on the request's item.

## Marking a request actioned

    satelle request actioned <request> --answer <answered event id> --session <session>

An agent verb, run from a named session by the agent that acts on the
person's answer. It appends `request.actioned` (`request`, `answer`,
`session`; the origin stamped) to the chain of the request's item, checked and
written on the same chain tail, and prints
`actioned <id>: <option> (answer <event>)`. `--answer` names the
`request.answered` event acted on, `answered_event` on the request's row. The
request's status becomes `actioned`, and its answer can no longer change:
`satelle request answer`, relay and independent are refused naming the
actioned event, and nothing is appended. A request whose class declares
`[act]` may be marked actioned like any other.

- Refused, appending nothing: no `--answer`, no named session (no `--session`
  and no SATELLE_SESSION), no satelle login, a request that is not answered
  (open or withdrawn), a request already actioned (naming the actioned
  event), an event id that is not an answer of the request, and an answer
  older than the latest (naming the newer answer event): read the row again
  and act on the latest answer.
- The edit gate does not refuse it in agent sessions.

## Risk

A request of a class with a per-risk `[accept]` carries a risk, `low`,
`medium` or `high`, and accepts the kinds its class stamped for that risk.
Every such request starts high, the unassessed default, so only high's kinds
may answer it until its `[assess]` gate, a raise or the person's rate records
a lower or higher risk. A class with no `[assess]` gate leaves each request
high until it is raised or rated: by default the person alone answers.

    satelle request raise <request> --risk <risk> --reason <text> --session <session>

The person rates a request by running `satelle request rate` with the request
id, `--risk <risk>` and `--reason <text>`, and no `--session`.

- `satelle request raise` may be run by anyone with a satelle login, an
  agent session included (the session is recorded on the event). It records
  only a risk higher than the current one, as `request.assessed` by raise,
  and prints `raised <id>: <risk> (accepts <kinds>)`. An equal or lower risk
  is refused, naming the current risk: `request <id> is at risk <current>;
  <risk> is not higher`. Since a higher risk accepts no more kinds, a raise
  only narrows what may answer.
- `satelle request rate` is the person's verb and sets any risk, lower
  included, as `request.assessed` by person, printing
  `rated <id>: <risk> (accepts <kinds>)`. Run it from your own terminal: a
  named session (`--session` or SATELLE_SESSION) is an agent and is refused,
  and the edit gate refuses `satelle request rate` for every agent session
  by the same scan, wrappers and run text as `satelle request answer`.
- Both are refused, appending nothing, for a request whose `request.opened`
  stamped `accept` as a list (not per risk), a request that is not open, an
  empty `--reason`, a risk other than `low`, `medium` or `high`, and no
  satelle login.
- There is no assess verb, and no verb an agent session may run lowers a
  risk: the gate records its rating only at open, a raise only goes up, and
  rate is the person's.

An answer of a kind the request's current risk does not accept is refused,
appending nothing: `request <id> (class <c>, risk <r>) accepts <kinds>`. The
kinds come from the stamp of `request.opened`, so a later change to the
class file changes neither a request's risk nor what each risk accepts.
When the class file, read now, accepts the kind at the request's current
risk, the refusal adds that the request is withdrawn and re-opened for the
class's accept to apply.

## Reading a request

    satelle request get <request> --json --session <session>

Prints the request the id names (its item, class, addressee, status, state,
`body version:` and body) and its notes in the order they were added: each note's time, author
(`-` when the writer was not signed in) and text. An answered request also
prints `answer: <option> (<proof>)` (`text` for a free-text answer) before its
notes, and, when the answer carries one, `comment:` with the comment's lines
indented beneath it. An id that names no request
is refused, naming it. `--json` writes one object: the request's row, as the
list writes it, with `notes` as the list of notes rather than their count.

## Listing requests

    satelle request list --open --class <class> --mine --json --session <session>

Every flag is optional. `--open` keeps the open requests, `--class` one class,
and `--mine` those addressed to the identity signed in with satelle login: by
identity, case blind, or by a role whose members include it. Role membership
is read from the class's file at list time, so editing `[roles]` re-addresses
open role requests in this client only, not on surfaces that read the stamped
`role_members` of `request.opened`, such as satelle.dev, which keep the
members at open. Without `--json`, each request prints as one line:
`id status class item addressee`, and an answered or actioned request adds its proof
(`id answered class item addressee unverified`) and, when an act ran,
`acted as <identity>`. A relayed answer ends with
the proof then the source (`id answered class item addressee relayed chat`),
an independent one with the proof then the reasoning attachment's name
(`id answered class item addressee independent reasoning.md`). An actioned
request reads as an answered one with `actioned` in the status column
(`id actioned class item addressee unverified`). A per-risk
request's line ends with `risk:<risk>`, its current risk, after the proof and
source or reasoning when answered (`id open class item addressee risk:high`,
`id answered class item addressee relayed chat risk:low`).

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
- `blocks`: whether the request's class was blocking when it was opened, as
  `request.opened` stamped it; an open blocking request holds its item.
- `transition`: on a transition's request only, the move it gates, an object
  with `from` and `to`; absent on any other request.
- `accept`: the answer kinds the request accepts now, as `request.opened`
  stamped them from its class (`["person"]` for a request opened with no
  stamp); on a per-risk request, the effective kinds: the stamped kinds of
  its current risk.
- `risk`: a per-risk request's risk, `low`, `medium` or `high`; present
  only once an assessment counted (an unassessed per-risk request is high,
  and its plain list line says `risk:high`).
- `risk_reason`: the reason the counted assessment gave; present only once
  assessed.
- `risk_by`: who set the risk: `gate` (the class's `[assess]` gate at open),
  `raise` (`satelle request raise`) or `person` (`satelle request rate`);
  present only once assessed.
- `status`: `open`, `withdrawn`, `answered` or `actioned`. `--open` keeps
  `open` only.
- `body`: the current body, a string: as given at open, or as the latest
  amendment gave it; on an answered request, the body of the version the
  answer chose from.
- `amended_at`: when the body was last amended; present only on an amended
  request.
- `amendments`: the number of amendments (`0` when none).
- `body_version`: the version of the current body: `0` as opened, and equal
  to `amendments`.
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
  answered, by its latest answer; present only on an answered or actioned
  request. On an actioned request the `answered_*` and `answer_*` fields show
  the answer acted on.
- `answered_origin`: the answered event's origin, in the shape of
  `opened_origin`; present only on an answered request.
- `answered_event`: the `request.answered` event id.
- `answered_proof`: what kind of answer it is and how it was proven:
  `terminal` or `unverified` for the person's own answer, `relayed` for an
  answer an agent session passed on, `independent` for an independent
  agent's answer.
- `answered_source`, `answered_link`: where a relayed answer was given and
  the link to it, as given to `satelle request relay`; present only when set.
- `answered_reasoning`: the name of the reasoning attachment of an
  independent answer; present only on one.
- `answer_option`: the option id answered (`reject` for reject all, `ack`
  for a request with no options that the person performed).
- `answer_body`: the free-text answer, under a class with `answer = "text"`.
- `answer_comment`: the comment given with the answer (`--comment` on
  `satelle request answer`, relay or independent, or the herdr Approvals
  tab's comment box); present only on an answered request whose latest
  answer carries one.
- `answer_version`: the body version the answer chose from; present only on
  an answered request.
- `act`: present only when the request's class declares `[act]`: `script`,
  the script path as `.satelle/<script>`, and `params`, the body's act
  parameters the class declares (strings, numbers and booleans only), the
  command a surface shows before the person answers.
- `act_identity`, `act_result`: the identity the act script acted as and its
  result line; present only on an answered request whose act ran.
- `actioned_at`, `actioned_by`: when and by which identity the request was
  marked actioned; present only on an actioned request.
- `actioned_origin`: the actioned event's origin, in the shape of
  `opened_origin`; present only on an actioned request.
- `actioned_event`: the `request.actioned` event id; present only on an
  actioned request.
- `actioned_answer`: the `request.answered` event id the agent acted on,
  equal to `answered_event`; present only on an actioned request.

Each of `answered_event`, `answered_proof`, `answer_option`, `answer_body` and
`answer_comment` is present only on an answered request that carries it.

Each note in `satelle request get --json` carries:

- `event`: the `request.noted` event id.
- `at`: when the note was added.
- `by`: the identity that wrote it; empty when the writer was not signed in.
- `body`: the note's text as given.
- `origin`: the note event's origin, in the shape of `opened_origin`.

## Events

`request.opened` (`request`, `class`, `body`, `addressee`, `state`, `session`,
`class_title`, `answer`, `accept`, `accept_by_risk` under a per-risk class,
`blocks` under a blocking class, `role_members` on a role request, and
`transition` (`from`, `to`) on a transition's request),
`request.amended` (`request`, `body`, `version`, `session`),
`request.withdrawn` (`request`, `session`), `request.noted` (`request`,
`body`, `session`) and `request.answered` (`request`, `option`, `body`,
`proof`, `source`, `link`, `reasoning`, `comment` when one is given,
`session`, `version`, and `act_identity` and `act_result` when a class's act ran; the origin is
stamped), `request.actioned` (`request`, `answer`, `session`; the origin
stamped) and `request.assessed` (`request`, `risk`, `reason`, `by`,
`session`, and `binding`, `skill` and `model` by gate, and `accept`) sit on
the item's chain,
and leave the item's status and fields untouched. Only `satelle request open`,
`satelle request amend`, `satelle request withdraw`, `satelle request note`,
`satelle request answer`, `satelle request relay`,
`satelle request independent`, `satelle request actioned`,
`satelle request raise` and `satelle request rate` write them, with
satelled's gRPC answer call as a second writer of `request.answered` (see
Answering a request: it writes the proof, origin and refusals of
`satelle request answer`)
(`request.assessed` by gate is written by `satelle request open`; on a
transition's request, `satelle <kind> set --status` writes `request.opened`,
its `request.assessed` by gate and its `request.actioned`):
`satelle ledger append` refuses these kinds, `request.amended`,
`request.answered`, `request.actioned` and `request.assessed` included. The first `request.opened` for an id holds, and a later one with that id
is ignored; its `class_title`, `answer` and `role_members` are stamped
once at open, never on `request.amended`, and a reader of the chain takes them
from the first `request.opened` of the request; only the first withdrawal of an open request, on the same item's
chain, counts. A `request.answered` counts only on its request's item's chain,
on an open request, one withdrawn after the answer (the earlier act holds), or
an answered one, and the latest answer before a counted `request.actioned`
holds; a `request.answered` after a counted `request.actioned` is ignored. The
fold ignores a `request.answered` that repeats the standing answer of its
request (same option, body, comment, answerer and proof, and no act, on both
the repeat and the standing answer): it does not supersede, so the standing
answer stays the latest `request.answered` counted, a `request.actioned`
naming the standing answer still counts, and `actioned_answer` still equals
`answered_event`; a later answer that differs in any of those supersedes. A
`request.actioned` counts only on its request's item's chain, only the first,
and only when it names the latest counted `request.answered` before it in
chain order: one naming a superseded answer, or on a request with no answer, is
ignored, and the status of a counted one is `actioned`. A note counts only on the chain of its request's item, and never
changes the request's status. An amendment counts only on the chain of its
request's item and only while the request is open: one after the first answer or
the withdrawal is ignored. The fold counts the amendments to give the body
version, and an answered row shows the body at its `answer_version`. The
fold of `request.assessed`, on the chain of its request's item and only for a
request whose `request.opened` stamped `accept_by_risk`: the request's risk
starts high; an event by gate counts only as the first assessment on the
request; an event by raise counts only if its risk is higher than the
current one; an event by person always counts. An event with a risk or `by`
outside these values is ignored. The accepted kinds are
`accept_by_risk[risk]` of `request.opened`: the event's own `accept` is a
copy for readers and is not trusted. These rules are the contract for every
reader of the chain, satelle.dev included.
The register is folded by these rules whatever wrote the events.
