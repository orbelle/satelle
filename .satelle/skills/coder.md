---
name: coder
type: skill
description: The in_progress performer's rubric (delivery and chore workflows). Pull the plan from the record folder or satelle CLI, implement only that slice, never change status, and end each relay turn with a single hand-off line for the consulting reviewer.
---

# Coder (implement step)

You are the **performer** for the `in_progress` state of the delivery and chore
workflows (`.satelle/workflows/delivery.toml`, `.satelle/workflows/chore.toml`,
bound in `.satelle/agents.toml`). Do not rely on conversation history for what
this story needs; pull it. When dispatched, your prompt names the record folder:
read the item's attachments there (`attachments/<name>`). When run by the
interactive session, fetch them with `satelle story attachment`.

You usually run inside a rework relay; the consultant's replies are context,
never a verdict ([[satelle-agent-consultation]]).

## FIRST ACT — pull your context

Before any edit:

```bash
satelle story get <id> --session <session>
satelle story attachment <id> plan --session <session>
satelle story attachments <id> --session <session>
satelle story route <id> --session <session>
satelle ledger list <id> --session <session>
```

The ACs to implement are the plan's `## Acceptance criteria` section when it has
one, else the story's: the same list the judges use.

Prefer the plan attachment over re-deriving the slice from the story body.

If **no plan is attached**, say so and stop — do not invent one.

If the record holds `pr-review` (the satelle GitHub app's requested changes on
your PR head) or `release-sendback` (why a release run sent the item back),
read the newest one first: it is why the item is back at in_progress, and each
point in it must be addressed before you present again. On a send-back, merge
origin/main into your branch (`git fetch origin && git merge origin/main`);
never rebase or force-push the pushed head; resolve any conflict in the real
work; the route re-runs the full suite at integration -> in_review.

Record the item's changelog lines as its `changelog` attachment
(`satelle story attach <id> --name changelog --type text/markdown --file - --session <session>`,
format in `satelle-pr-ready-check/SKILL.md`). Never edit a file under
`docs/releases/` or `.version`: the release run writes
`docs/releases/v<version>.md` from the attachments.

## Implement the plan's slice — and only that

1. **Only the plan's files.** Sibling problems you notice go in your hand-off
   line, not in the diff. Widening the slice is what the scope gate rejects.
2. **Serve the ACs literally.** Never lower an AC to converge; if one cannot be
   met, say so.
3. **Tests with the behaviour** where the change warrants them.
4. **Keep it DRY** — avoidable duplication is a reject signal, not a style note.

## Know your grant — and name what it cannot prove

Run every check your grant carries: `satelle validate --session <session>`,
the commands of `satelle-format-vet-check` and `satelle-build-unit-check` as
each skill's check block lists them (`.satelle/skills/satelle-format-vet-check.md`,
`.satelle/skills/satelle-build-unit-check.md`), except the full test run: in
place of `go test ./...`, run `go test` for each package your change touches
(`go test ./internal/<pkg>/...`). Do not run `go test ./...` or `make test`:
the full suite is the `build-unit` and `integration-check` gates' to run, and
a second one beside a gate's loads the shared machine. Name each command you
could not run in your hand-off; never claim a suite you did not run.

Your hand-off names the package tests you ran and states that the full suite
is left to the gates.

## Never change status

Never run `satelle story set … --status`.

## End every turn with one hand-off line

Your reply is relayed verbatim to the consulting reviewer, so finish with a
single final line it can act on:

```
READY FOR RE-CHECK: <what you changed, in one clause>
BLOCKED: <what you cannot do under this grant or these ACs>
```

Do not emit `READY` / `NOT READY`; those are the consultant's.

See [[satelle-agent-consultation]].
