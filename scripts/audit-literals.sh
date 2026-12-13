#!/usr/bin/env bash
set -uo pipefail
cd "$(dirname "$0")/.."
if [ -n "${SATELLE_SUBSTRATE:-}" ]; then
  sub=$SATELLE_SUBSTRATE
  [ -d "$sub" ] || { echo "audit-literals: SATELLE_SUBSTRATE=$sub is not a directory" >&2; exit 2; }
elif [ -n "${SATELLE_SUBSTRATE_DIR:-}" ] && [ -d "$SATELLE_SUBSTRATE_DIR/repos/satelle" ]; then
  sub=$SATELLE_SUBSTRATE_DIR/repos/satelle
else
  echo "audit-literals: set SATELLE_SUBSTRATE to the directory holding satelle's substrate (satelle-factory's .satelle/repos/satelle), or run as a gate check with SATELLE_SUBSTRATE_DIR naming satelle-factory's .satelle" >&2
  exit 2
fi
shared=
if [ -f "$sub/../../repos.toml" ] && [ -f "$sub/../../satelle.toml" ]; then
  shared=$sub/../..
elif [ -n "${SATELLE_SUBSTRATE_DIR:-}" ] && [ -d "$SATELLE_SUBSTRATE_DIR" ]; then
  shared=$SATELLE_SUBSTRATE_DIR
fi
set -- "$sub"/workflows/*.toml
[ -e "$1" ] || { echo "audit-literals: $sub holds no workflows/*.toml to read names from" >&2; exit 2; }
skills() {
  for f in "$1"/skills/*.md; do
    [ -e "$f" ] || continue
    f=${f##*/}
    printf '%s\n' "${f%.md}"
  done
  for f in "$1"/skills/*/SKILL.md; do
    [ -e "$f" ] || continue
    f=${f%/SKILL.md}
    printf '%s\n' "${f##*/}"
  done
}
names=$( {
  grep -ho '^\[states\.[a-z_-]*\]' "$@" | sed 's/\[states\.\(.*\)\]/\1/'
  grep -ho '^\[gates\.[a-z_-]*\]' "$@" | sed 's/\[gates\.\(.*\)\]/\1/'
  grep -ho '^name = "[a-z_-]*"' "$@" | cut -d'"' -f2
  grep -ho 'skill = "[a-z0-9_-]*"' "$@" | cut -d'"' -f2
  if [ -f "$sub/agents.toml" ]; then grep -ho '^\[agents\.[a-z_-]*\]' "$sub/agents.toml" | sed 's/\[agents\.\(.*\)\]/\1/'; fi
  if [ -f "$sub/satelle.toml" ]; then grep -ho '^\(category\|tag\) = "[a-z_:-]*"' "$sub/satelle.toml" | cut -d'"' -f2; fi
  skills "$sub"
  if [ -n "$shared" ]; then skills "$shared"; fi
} | sort -u | grep -v '^README$')
pat=$(printf '%s\n' "$names" | sed -e 's/[[\.*^$(){?+|]/\\&/g' -e 's/.*/"&"/' | paste -sd'|' -)
allow='^internal/integration/pi/pi\.go:.*"cancelled": true|^internal/hook/bashscan\.go:.*"done": true|^internal/remotechan/channel\.go:.*msgDone += "done"'
allow="$allow"'|^internal/substrate/substrate\.go:[0-9]+:const Field = "substrate"$|^internal/cli/cmd_(item|request)\.go:.*BoolVar\(&onlyOpen, "open",|^internal/hosted/browser\.go:.*name, args = "open",|^internal/web/detail\.go:[0-9]+:(// drew\. Outcome is "moved", "refused" or "open"|	outcomeOpen += "open"$)'
allow="$allow"'|^internal/item/request\.go:[0-9]+:	RequestStatusOpen += "open"$'
allow="$allow"'|^internal/cli/doctor_resolve\.go:[0-9]+:	answerRelease += "release"'
allow="$allow"'|^internal/remotenode/substrate\.go:[0-9]+:const nodeSubstrateDir = "substrate"$'
allow="$allow"'|^internal/kernel/config\.go:[0-9]+:[[:space:]]+Substrate[[:space:]]+SubstrateSettings[[:space:]]+`toml:"substrate"`$'
hits=$(find internal cmd -name '*.go' ! -name '*_test.go' -print0 | xargs -0 grep -nE "$pat" | grep -vE "$allow" || true)
echo "names checked: $(echo "$names" | wc -l)"
if [ -n "$hits" ]; then echo "$hits"; exit 1; fi
echo "no Go string literal names this repo's workflow"
