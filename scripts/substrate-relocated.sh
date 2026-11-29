#!/bin/bash
set -euo pipefail

mode=${1:-}
case "$mode" in
set | unset) ;;
*)
	echo "usage: scripts/substrate-relocated.sh set|unset" >&2
	exit 2
	;;
esac

root=$(cd "$(dirname "$0")/.." && pwd)
if [ -n "$(git -C "$root" status --porcelain)" ]; then
	echo "substrate-relocated: $root has uncommitted changes; commit them first, the run tests the committed tree" >&2
	exit 2
fi

tmp=$(mktemp -d "${TMPDIR:-/tmp}/substrate-relocated.XXXXXX")
trap 'chmod -R u+w "$tmp" 2>/dev/null; rm -rf "$tmp"' EXIT

git clone -q --no-local "$root" "$tmp/tree"
mkdir -p "$tmp/part"
cp -a "$tmp/tree/.satelle" "$tmp/part/satelle"
git -C "$tmp/tree" -c user.name=t -c user.email=t rm -rq .satelle
git -C "$tmp/tree" -c user.name=t -c user.email=t commit -qm "remove the substrate"
echo "substrate-relocated: tree $tmp/tree at $(git -C "$tmp/tree" rev-parse HEAD) without .satelle; substrate copy at $tmp/part/satelle"

cd "$tmp/tree"
if [ "$mode" = set ]; then
	export SATELLE_SUBSTRATE="$tmp/part/satelle"
	echo "substrate-relocated: SATELLE_SUBSTRATE=$SATELLE_SUBSTRATE make test"
	make test
	echo "substrate-relocated: SATELLE_SUBSTRATE=$SATELLE_SUBSTRATE go test ./... under credguard and hermetic"
	sh scripts/credguard.sh -- sh scripts/hermetic.sh -- go test ./...
	echo "substrate-relocated: set: make test and go test ./... passed against the relocated substrate"
	exit 0
fi

echo "substrate-relocated: make test with SATELLE_SUBSTRATE unset"
status=0
env -u SATELLE_SUBSTRATE make test TESTJSON="$tmp/test.json" || status=$?
if [ "$status" -ne 0 ]; then
	jq -r 'select(.Action == "fail" and .Test != null) | "FAIL " + .Package + " " + .Test' "$tmp/test.json" >&2 || true
	echo "substrate-relocated: unset: make test exited $status" >&2
	exit 1
fi
skipped=$(jq -rs '
	(map(select(.Action == "output" and .Test != null and (.Output | contains("SATELLE_SUBSTRATE")))) | map(.Package + " " + .Test) | unique) as $named
	| map(select(.Action == "skip" and .Test != null) | .Package + " " + .Test) | unique
	| map(select(. as $t | $named | index($t)))
	| .[]' "$tmp/test.json")
if [ -z "$skipped" ]; then
	echo "substrate-relocated: unset: no test skipped naming SATELLE_SUBSTRATE" >&2
	exit 1
fi
missing=$(jq -r 'select(.Action == "output" and .Output != null) | .Output' "$tmp/test.json" | grep '\.satelle' | grep 'no such file or directory' || true)
if [ -n "$missing" ]; then
	printf '%s\n' "$missing" >&2
	echo "substrate-relocated: unset: a test read a missing .satelle path instead of skipping" >&2
	exit 1
fi
printf '%s\n' "$skipped" | sed 's/^/skipped naming SATELLE_SUBSTRATE: /'
echo "substrate-relocated: unset: make test passed; $(printf '%s\n' "$skipped" | wc -l | tr -d ' ') substrate-reading tests skipped naming SATELLE_SUBSTRATE"
