#!/bin/sh
set -eu
case "${1:-}" in
check | report) ;;
*)
	echo "usage: scripts/wallclock.sh check|report [root]" >&2
	exit 2
	;;
esac
root=$(cd "$(dirname "$0")/.." && pwd)
bin=$(mktemp -d)
trap 'rm -rf "$bin"' EXIT
(cd "$root" && go build -o "$bin/wallclock" ./scripts/wallclock)
cd "$root"
status=0
"$bin/wallclock" "$@" || status=$?
exit "$status"
