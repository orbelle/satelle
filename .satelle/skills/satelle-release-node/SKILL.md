---
name: satelle-release-node
type: check
description: The node's part of this repo's release on a fly.io sprite, and the check of the release-node workflow, which runs release-node.sh run in the node and exits with its code - the release-sprite remote's start and stop wrappers, the node's pinned tools, and release-node.sh, which tests the drift-checked candidate once as user release, decides the binary, bumps, runs release.yml from release/<run>, fast-forwards main, publishes any release still a draft, then brings back only its scanned result.
---

# The release's node part

The release task (`.satelle/skills/release/SKILL.md`) builds and drift-gates the
candidate here, then fires `.satelle/remotes/release-sprite` (`### Fire the
node's part`). The remote reaches a fly.io sprite through
`satelle-node-sprite`'s scripts in its `[connect]`; this skill's own start
and stop scripts call the sprite CLI themselves, so no script is shared.

- `scripts/start.sh <node>` starts the sprite and copies
  `$SATELLE_RELEASE_IN` (written by `### The node's input`) to `/release/in`.
  It refuses when the variable names no directory.
- `scripts/stop.sh <node>` copies `/release/back` and nothing else into
  `$SATELLE_RELEASE_OUT/<node>/back` when that variable is set: the archive is
  written to a file, listed and refused unless every member is a regular file
  or a directory under `back` with no absolute path and no `..`, extracted
  owner-less into a fresh temp dir and checked again. It always ends by
  destroying the sprite.
- `scripts/tools.sh` installs make, bubblewrap, curl, go and gh at the
  versions it pins (go at release.yml's `go-version`), and the user `release`,
  and makes `sh` bash: the suite has only ever passed where `sh` is bash, and
  some check skills it runs use bash syntax that Ubuntu's dash refuses. Each tarball's SHA-256 is pinned in the
  script and checked with `sha256sum -c` before it is extracted; a mismatch
  exits 1. Upgrading a tool edits its version and digest together.
- `scripts/release-node.sh run` is the node's entry, run by this skill as the
  check of the `release-node` workflow's `backlog → done` move, after
  `change-judged`. Its steps, each
  of which fails as `failed step <name>: <reason>`: `input`, `clone`, `fetch`,
  `test`, `decide`, `bump`, `guard`, `publish`, `push`, `release`, `secret-scan`. It
  takes `GH_TOKEN` at entry into an unexported variable and gives it only to
  root's `git clone|fetch|push` against `https://github.com/orbelle/satelle`
  (a helper scoped to `https://github.com`, after `credential.helper=`) and to
  `gh --repo orbelle/satelle`. `make test` runs once as user `release` from
  `env -i`, in a throwaway copy `/release/suite`, and `decide` runs
  the repository's scripts/release-binary.sh with the suite's `PATH`, so the go `tools.sh`
  installs derives the build set; when it cannot, the decision fails safe to
  changed and the result's `binary-reason` line names why. `/release/work` and
  `/release/out` stay root's. `release.yml` runs from `release/<run>` before main
  moves, so a failed step before `push` leaves main where it was; `release`,
  after `push`, publishes any release still a draft, so none is served before
  main holds its commit. Its stdout
  is only the compact `result`; `/release/out/log` never leaves the node,
  except that a step other than `test` that fails brings back the trailing
  lines it wrote there, capped in `scripts/release-node.sh`, as `step-log`,
  scanned for the token like every record.
  `publish` follows the first `workflow_dispatch` release.yml run on the bump
  sha created at or after its own dispatch, and never an earlier run at that
  sha, so a resumed publish does not read an earlier attempt's failed run.
  After `gh run watch`, `publish` reads the run until it has concluded, and
  fails naming a watch that returned early rather than reading an empty
  conclusion.
- `scripts/release-node.sh dry-input <dir> <sha> <base>` writes the input of a
  dry run (`.satelle/tasks/release-node.md`), which stops after `decide`.

## The check

```sh
bash "$SATELLE_SKILL_DIR/scripts/release-node.sh" run
```
