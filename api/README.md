# satelle wire

The contract between satelle (CLI, satelled, remote node) and satelle-server.
**Every call to satelle-server is gRPC**, defined by the protos here; the only
exceptions are OAuth's browser authorize, discovery and token endpoints
(below). satelle owns these protos; satelle-server copies them.

| proto | package | services |
|---|---|---|
| [`satelle/chain/v2/chain.proto`](satelle/chain/v2/chain.proto) | `satelle.chain.v2` | `Chain` (Append, Read, Heads, Subscribe) |
| [`satelle/v1/satelle.proto`](satelle/v1/satelle.proto) | `satelle.v1` | `AccountService`, `ProjectService`, `WorkspaceService`, `LocationService`, `ItemService`, `AttachmentService`, `RemoteService`, `NodeService`, `RelayService`, `GitHubService`, `AgentService` |

Generate the Go code with `buf generate` (from the repo root; `protoc-gen-go`
and `protoc-gen-go-grpc` on `PATH`). It lands in `internal/wire/chainpb` and
`internal/wire/satellepb`; the client is `internal/hosted`, and
`internal/wire/fakeserver` is an in-memory server for tests.

## Conventions

- **Transport.** `https://host[:port]` dials TLS on 443 unless a port is
  given; `http://host[:port]` and a bare loopback `host:port` dial without TLS
  (tests).
- **Authentication** is the gRPC metadata `authorization: Bearer <token>`: a
  user's OAuth access token, a session token (`SATELLE_TOKEN`) or a remote
  node's token.
- **Refresh.** On `UNAUTHENTICATED` the client refreshes a stored login once
  through the OAuth token endpoint (`grant_type=refresh_token`), persists the
  rotated pair and retries the call once. A session or node token is never
  refreshed. A message `unknown_subject: <text>` means the token is valid but
  its subject has no account; it is final.
- **Errors** are gRPC status codes: `UNAUTHENTICATED`, `PERMISSION_DENIED`,
  `NOT_FOUND`, `ALREADY_EXISTS` (project slug), `INVALID_ARGUMENT`,
  `FAILED_PRECONDITION` (a stale chain head, with a `StaleHead` detail).
- **Size.** Unary messages are capped at 64 MiB each way.

## The chain

Each work item is an append-only chain of events
`{id, item_id, kind, actor, at, payload, prev_hash, hash}`. The hash is the
canonical hash documented in `chain.proto` (Go reference: `internal/ledger`
`Canonical`/`HashOf`). `Append` is compare-and-append on `prev_hash`; a stale
head stores nothing and answers `FAILED_PRECONDITION` with a `StaleHead`
detail (the server's head and the events the client is missing). Pull walks
`Heads` and reads the items it is behind with `Read`.

Sync carries only items (their chains and `ItemService.PutItems` summaries) and
attachment bodies (`AttachmentService`, keyed by project, item and name, for
each `attachment.added` event). Configuration and documents are not synced.

## Projects

`GetProject` and `ListProjects` carry `Project.repositories`: one
`RepositoryBinding{repository, installation_id}` per repository the project is
bound to by the satelle GitHub app. `repository` is owner/name, as the
`GitHubService` responses name it; `installation_id` is the app installation
the repository is reached through. A project with no binding has an empty list.
`satelle project show` prints each binding.

## GitHub

`GitHubService` acts on a repository a project is bound to by the satelle
GitHub app; the publish requests name the project and the item, never the
repository, which the server resolves for the item among the project's bound
repositories. The server never parses a PR title or appends to a chain. It decides nothing: the
review's event and body are the client's, passed through.

- `PublishReview{project, item_id, pull_number, commit_sha, event, body}`
  publishes a review as the app and answers `{review_id, html_url,
  repository}`. The CLI is `satelle github review --pr N --sha S --event E
  [--body-file F|-] [--item ID] [--json]`; `satelle-pr-approve-from-review`
  (`.satelle/skills/satelle-pr-approve-from-review/SKILL.md`) publishes the approval
  from the accepted verdict of the gate its `verdict_gate=` line names
  (`code-ac` by default) this way and records what was published
  as a `github.review` event on the story.
- `PublishStatus{project, item_id, commit_sha, state, context, description,
  target_url}` publishes a commit status as the app and answers
  `{status_id, repository}`. The CLI is `satelle github status --sha S
  --context C --state S [--description D] [--target-url U] [--item ID]
  [--json]`;
  satelle's own pull-request gates post `satelle/<gate>` this way
  (`.satelle/skills/satelle-gate-status-publish/SKILL.md`).
- Both CLI commands take the item from `--item`, else from `SATELLE_ITEM`
  (which a gate sets for every check), and refuse with neither; neither takes
  a repository.
- `ListPullRequestEvents` has no CLI yet.
- `INVALID_ARGUMENT` when a `PublishReview` or `PublishStatus` request has an
  empty `item_id`.
- `FAILED_PRECONDITION` when the project has no GitHub binding.

`BindRepository` and `UnbindRepository` do name the repository (owner/name),
since they change which project holds it; a repository is held by at most one
project.

- `BindRepository{project, repository}` binds the repository to the project
  (id or slug), moving it from the project that held it. Admins of the target
  project's workspace only. The CLI is `satelle github bind <owner/name>
  --project P [--json]`.
- `UnbindRepository{repository}` binds it to no project. Admins of the holding
  project's workspace only. The CLI is `satelle github unbind <owner/name>
  [--json]`.
- Both answer `{repository, project, previous_project, installation_id}`:
  `project` is the project now bound (empty after an unbind), and
  `previous_project` the project it left (empty when none held it), named as
  the server names them.
- `PERMISSION_DENIED` when the caller is not an admin of the workspace.
- `FAILED_PRECONDITION` when the repository is held by a project of another
  workspace; the message names that workspace.
- `NOT_FOUND` for an unknown project, a repository the app is not installed
  on, or (unbind) a repository no project holds.
- The CLI makes no admin or workspace check of its own: it prints the server's
  refusal as the server states it.

## Agents

`AgentService` lets a satelle.dev workspace admin make an agent and trust a CI
workload identity for it, the same rules satelle.dev serves as the MCP tools
`create_agent` and `trust_agent`.

- `CreateAgent{workspace, name, projects, sync, story_list, read_only,
  ttl_days}` makes an agent in the workspace, granted `projects` (ids or
  slugs of that workspace). `read_only` is not with `sync` or `story_list`.
  `ttl_days` is 1 to 90; 0 takes the server's default (30). It answers
  `{agent, token}`: `agent` is `{id, workspace, name, projects, sync,
  story_list, read_only, expires_at, last_used_at}`, and `token` is the
  agent's token, returned this once. The CLI is `satelle agent create <name>
  --workspace W --project P [--read-only] [--sync] [--story-list]
  [--ttl-days N] [--show-token] [--json]`; it prints the token only with
  `--show-token` and never stores it.
- `TrustAgent{workspace, agent, issuer, subject, audience}` trusts a CI job's
  workload identity token for a read-only agent, named by id or by a name
  exactly one live agent holds. It answers the stored `AgentTrust{id,
  workspace, agent, issuer, subject, audience, created_at, last_used_at}`,
  `agent` being the agent's id. The CLI is `satelle agent trust <agent>
  --workspace W --issuer I --subject S --audience A [--json]`.
- `ListAgentTrusts{workspace}` answers the workspace's live trusts. It has no
  CLI yet.
- `PERMISSION_DENIED` when the caller is not an admin of the workspace.
- `NOT_FOUND` for an unknown project or agent.
- `INVALID_ARGUMENT` for a project of another workspace, `read_only` with
  `sync` or `story_list`, a `ttl_days` out of range, an issuer that is not
  https, or an empty subject or audience.
- `FAILED_PRECONDITION` for an agent name several live agents hold, or a trust
  for an agent that is not read-only.
- The CLI makes no admin check of its own: it prints the server's refusal as
  the server states it.

## OAuth (HTTP, exempt)

Discovery reads `/.well-known/oauth-protected-resource/api` on the server, then
the authorization server's `/.well-known/oauth-authorization-server` (or
`/.well-known/openid-configuration`). Login is OAuth 2.1 + PKCE S256 with a
loopback redirect.

#### `GET /oauth/authorize`

Browser redirect to initiate OAuth 2.1 + PKCE S256. No bearer token required.

**Query parameters:**

| Parameter              | Type   | Description                         |
|------------------------|--------|-------------------------------------|
| `response_type`        | string | Must be `code`                      |
| `client_id`            | string | Public client identifier             |
| `redirect_uri`         | string | Callback URI                        |
| `state`                | string | CSRF token (echoed back)             |
| `code_challenge`       | string | PKCE S256 challenge                 |
| `code_challenge_method`| string | Must be `S256`                      |

**Response 302:** Redirect to `redirect_uri` with `code` + `state` (approval)
or `error` + `error_description` (denial).

#### `POST /oauth/token`

Exchanges an authorization code or refreshes tokens. No bearer token required.

**Request:** `application/x-www-form-urlencoded`

| Parameter       | Type   | Description                           |
|-----------------|--------|---------------------------------------|
| `grant_type`    | string | `authorization_code` or `refresh_token` |
| `client_id`     | string | Public client identifier               |
| `code`          | string | Auth code (authorization_code grant)  |
| `redirect_uri`  | string | Redirect URI (authorization_code grant) |
| `code_verifier` | string | PKCE S256 verifier (authorization_code grant) |
| `refresh_token` | string | Refresh token (refresh_token grant)   |

**Response 200:** `TokenResponse`

| Field            | Type   | Description              |
|------------------|--------|--------------------------|
| `access_token`   | string | Bearer access token     |
| `refresh_token`  | string | Refresh token          |
| `token_type`     | string | e.g. `Bearer`           |
| `expires_in`     | int64  | Lifetime in seconds     |
| `scope`          | string | Granted scope(s)        |

**Response 400:** `OAuthError`

| Field                | Type   | Description                  |
|----------------------|--------|------------------------------|
| `error`              | string | OAuth error code             |
| `error_description`  | string | Human-readable detail        |

## satelled's local read service

[`satelle/local/v1/read.proto`](satelle/local/v1/read.proto) (`satelle.local.v1`,
generated into `internal/wire/localpb`) is not a satelle.dev call: it is
satelled's own gRPC `ReadService`, which the CLI and local tools call instead of
starting a satelle process.

- **Where.** Same address and port as satelled's web UI (`service.port`):
  satelled sends HTTP/2 requests with an `application/grpc` content type to it
  and everything else to the web UI. It answers **loopback clients only**;
  any other peer gets `PERMISSION_DENIED`.
- **What it holds.** satelled lists the signed-in user's projects
  (`ProjectService.ListProjects`) every 30 seconds and keeps one read-only
  `Chain.Subscribe` per project, whether or not the project has a checkout on
  this machine. It stores only events whose hash and prev link verify. It never
  appends, pushes or writes a local ledger.
- **Rows** are JSON bytes in the shapes the CLI prints with `--json`: a story is
  the mirror item row (`satelle story list --json`'s item fields), a request is
  `item.Request` (`GetRequest`: `item.RequestDetail`, with `notes`), an event is
  the mirror event row (`id, item, kind, at, actor, payload, prev, hash`), in
  chain order. `project` is a satelle.dev project id or slug; an unknown one is
  `NOT_FOUND`.
- **`Mirror`** is on every answer: `last_sync` is when the project last
  confirmed it matched satelle.dev (a heads pass, an applied event, or a
  liveness probe every 10 seconds); `may_be_stale` is set, with a `reason`
  (`satelle.dev unreachable: …`, `not signed in to <server>`, or not yet
  synced), whenever satelled is not connected to the project's chain. A read
  while satelle.dev is unreachable still answers from the mirror as it stands.
- **Watch** sends one `WatchResponse{project, mirror}` per burst of changes to
  a project: once no change has arrived for 200 ms, or 1 s after the burst's
  first change. A subscriber more than 16 notifications behind is ended with
  `RESOURCE_EXHAUSTED` and watches again.
- **Configuration is not on satelle.dev**, so two answers need a checkout on
  this machine: `class_title` and `act` stay empty on request rows, and
  `GetBoard` answers columns only when a checkout bound to the project
  (`satelle project bind`) pushed its board to satelled from a loopback peer,
  with no push from any other peer to that checkout's partition since.
  Otherwise it answers `available=false` with an `unavailable_reason`. The
  board's column names and story order are the checkout's; every story row is
  the read model's, and an id satelle.dev does not hold is dropped.
