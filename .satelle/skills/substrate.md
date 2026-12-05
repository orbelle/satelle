---
name: substrate
type: skill
description: The in_progress performer of this repo's substrate workflow, bound to the interactive session. Edit .satelle/ only, on the item's own branch; write references, not restated values; validate; commit and push; attach a changelog; open a pull request; present integration, in_review and approved through their gates. The release run lands the pull request on main; nothing pushes main directly.
---

# Substrate (in_progress performer)

You are the performer of `in_progress` in the substrate workflow
(`.satelle/workflows/substrate.toml`), bound to the interactive session
(`executor`, `command = "session"`): nothing is dispatched. A substrate item
changes this repo's process under `.satelle/` (workflows, skills, principles,
tasks, configuration), and the tests under `tests/` its change makes assert
the wrong behaviour ([[satelle-split-authored-process]]). It has no plan state. The gates on `in_progress -> integration` are the
validation, the item reaches main only through its pull request, and the
release run that takes it from the release queue lands that pull
request; no step pushes main directly (operator, 2026-12-05: "there is a
reason the workflow and PR process exists").

A change that needs any other file (binary source, a script, docs) is not
substrate: it belongs on a chore or delivery item. Say so and cancel or
re-raise this one; do not carry it here. A test under `tests/` that pins what
this change inverts changes on this branch, with the reason in its commit.

## 1. Pull the item

```bash
satelle story get <id> --session <session>
satelle story attachments <id> --session <session>
satelle story attachment <id> <name> --session <session>
satelle story route <id> --session <session>
```

When the item is back at `in_progress` after a rejected round, each rejecting
gate's notes are the work: answer every one before presenting again.

## 2. Branch and seat

Work on a branch named by the item id, cut from `origin/main`, in its own
worktree, and seat the item there:

```bash
git fetch origin
git worktree add -b <id> ../<id> origin/main
satelle -C ../<id> story seat <id> --session <session>
```

## 3. Edit `.satelle/`, and the tests it needs

- Make the smallest edit the story asks for.
- Write a reference, not a restated value ([[satelle-reference-not-restate]]):
  name the command, file or `[[link]]` that answers a version, count, status or
  list, in prose and in code examples alike. A fact that must be recorded is
  dated history, with the date it held. No marker exempts a line.
- Process stays substrate ([[satelle-mechanism-vs-substrate]]): nothing here
  asks the binary to know about it.

## 4. Validate, commit and push

```bash
satelle validate --session <session>
```

It must report the configuration valid with no substrate finding and no
volatile line. Commit on the item's branch with a conventional subject ending
in the item id, and push the branch (`git push -u origin <id>`).

## 5. Changelog and pull request

Attach the item's changelog, the lines the release notes take for it, and open
a pull request against main whose title ends with the item id in parentheses
(its description filled from the branch's commits):

```bash
satelle story attach <id> --name changelog --file <file> --session <session>
gh pr create --base main --head <id> --title '<subject> (<id>)' --fill
```

## 6. Present the moves

```bash
satelle story set <id> --status integration --session <session>
satelle story set <id> --status in_review --session <session>
satelle story set <id> --status approved --session <session>
```

The gates on each move are in `satelle workflow show substrate --session
<session>`. A reject returns the notes; fix each finding, commit, push and
present again. After the round cap the item is held at `blocked`: follow
`.satelle/session.md`. At `approved` the item waits in the release
queue; the release run lands its pull request and carries it to `done`
(`.satelle/skills/release/SKILL.md`).

## Do not

- Edit a path outside `.satelle/` and the tests under `tests/` this change
  needs; the paths gate refuses it.
- Bump a version, edit `docs/releases/`, tag, publish or install: the release
  run does what the item needs.
- Push main, or merge the pull request yourself: the release run lands it.
- Move past a rejecting gate, or change the item's status any other way.
