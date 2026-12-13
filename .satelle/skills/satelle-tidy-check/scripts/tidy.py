import json
import os
import re
import subprocess
import sys

ID = re.compile(r"\b(?:sto|tas|exe)_[0-9a-f]{8}\b")
KIND = {"sto": "story", "tas": "task", "exe": "execution"}
FINISHED = ("done", "cancelled")


def git(cwd, *args):
    return subprocess.run(["git", "-C", cwd, *args], capture_output=True, text=True)


def out(cwd, *args):
    p = git(cwd, *args)
    return p.stdout.strip() if p.returncode == 0 else ""


def worktrees(main):
    found, path, branch = [], None, ""
    for line in out(main, "worktree", "list", "--porcelain").splitlines() + [""]:
        if line.startswith("worktree "):
            path, branch = line[len("worktree "):], ""
        elif line.startswith("branch refs/heads/"):
            branch = line[len("branch refs/heads/"):]
        elif not line and path:
            found.append((path, branch))
            path = None
    return found


def item_ids(wt, branch):
    return set(ID.findall(branch)) | set(ID.findall(os.path.basename(wt)))


def held(control, wt, ids):
    for i in sorted(ids):
        p = subprocess.run(["satelle", "-C", control, KIND[i[:3]], "get", i, "--json"], capture_output=True, text=True)
        try:
            item = json.loads(p.stdout) if p.returncode == 0 else None
        except json.JSONDecodeError:
            item = None
        if not item:
            return f"satelle could not read {i}"
        if any((s or {}).get("location") == f"local:{wt}" for s in item.get("seats") or []):
            return f"{i} is seated there"
        status = item.get("status") or "of unknown status"
        if status not in FINISHED:
            return f"{i} is {status}, not done or cancelled"
    return None


def landed(main, wt, ids):
    if git(main, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/main^{commit}").returncode:
        return False, "origin/main names no commit here"
    ahead = git(wt, "rev-list", "-1", "--no-merges", "origin/main..HEAD")
    if ahead.returncode:
        return False, "git could not compare it with origin/main"
    if not ahead.stdout.strip():
        return True, "no commits off origin/main"
    cherry = git(wt, "cherry", "origin/main", "HEAD")
    if cherry.returncode:
        return False, "git could not compare it with origin/main"
    if not any(l.startswith("+") for l in cherry.stdout.splitlines()):
        return True, "its commits are on origin/main"
    history = git(main, "log", "--format=%s", "origin/main")
    if history.returncode:
        return False, "git could not read the history of origin/main"
    if ids and ids <= set(ID.findall(history.stdout)):
        return True, f"{', '.join(sorted(ids))} merged on origin/main"
    return False, "it has commits not on origin/main"


def main():
    item = os.environ.get("SATELLE_ITEM", "")
    here = out(os.environ.get("SATELLE_WORKTREE") or ".", "rev-parse", "--show-toplevel")
    if not item or not here:
        print("no item or no git work tree: nothing tidied")
        return 0
    control = os.environ.get("SATELLE_PROJECT_DIR") or here
    trees = worktrees(here)
    if not trees:
        print(f"{item}: no worktrees listed: nothing tidied")
        return 0
    main_wt = trees[0][0]
    notes = []
    if git(main_wt, "-c", "fetch.prune=false", "fetch", "-q", "origin").returncode:
        notes.append("could not fetch origin; judged against the origin/main last fetched")
    for wt, branch in trees[1:]:
        if not os.path.isdir(wt):
            continue
        ids = item_ids(wt, branch)
        if os.path.realpath(wt) == os.path.realpath(here):
            continue
        if not ids:
            continue
        if item in ids:
            notes.append(f"kept {wt}: it is this move's own item")
            continue
        why = held(control, wt, ids)
        if why:
            notes.append(f"kept {wt}: {why}")
            continue
        if out(wt, "status", "--porcelain"):
            notes.append(f"kept {wt}: its items are finished, but it has local changes")
            continue
        ok, evidence = landed(main_wt, wt, ids)
        if not ok:
            notes.append(f"kept {wt}: its items are finished, but {evidence}")
            continue
        if git(main_wt, "worktree", "remove", wt).returncode:
            notes.append(f"kept {wt}: git could not remove it")
            continue
        note = f"removed {wt} ({evidence})"
        if branch:
            note += "; deleted branch " + branch if git(main_wt, "branch", "-q", "-D", branch).returncode == 0 else "; could not delete branch " + branch
        notes.append(note)
    git(main_wt, "worktree", "prune")
    print(f"{item}: " + ("; ".join(notes) if notes else "no finished worktree to tidy"))
    return 0


if __name__ == "__main__":
    sys.exit(main())
