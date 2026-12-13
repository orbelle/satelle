---
name: satelle-tidy-check
type: check
description: Removes each linked worktree of the checkout whose items are all done or cancelled, unseated, clean and on origin/main, with its local branch, and names every finished one it keeps with the reason. Never removes the worktree the move runs from or one naming no item. Always accepts. Deterministic, no agent; reads git and satelle. Where it runs - satelle workflow show <workflow> --session <session>.
---

# Tidy

The cleanup runs as a check satelle runs, because the edit gate
(`satelle help edit-gate --session <session>`) refuses a session's worktree
removal once a done item's seat is released.

Each run sweeps every linked worktree of the checkout the move runs in, so a
worktree a finished item left behind goes at the next move that runs this
gate. A worktree belongs to the items its branch and directory name; one
naming none is never touched, nor the worktree the move runs from (satelle
still works there), nor the move's own item's. It removes one, with its local
branch, when each of its items is done or cancelled with no seat bound there
(each item read from the control directory, `$SATELLE_PROJECT_DIR`), git
status lists nothing in it, and its work is on origin/main: no commits off
origin/main, every commit on origin/main by patch, or each of its items named
in a commit on origin/main (a squash merge). Otherwise it keeps the worktree
and names it and why, as it does when origin/main names no commit here or git
cannot compare the worktree with it. It exits 0 whatever it finds: its notes
are the report.

```sh
set -u
command -v python3 >/dev/null 2>&1 || { echo "python3 is not installed: nothing tidied"; exit 0; }
python3 -I "$SATELLE_SKILL_DIR/scripts/tidy.py"
exit 0
```
