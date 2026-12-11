#!/usr/bin/env bash
set -uo pipefail

usage() {
  echo "usage: release-upload.sh <tag> <file>..." >&2
  exit 2
}

[ $# -ge 2 ] && [ -n "$1" ] || usage
tag=$1
shift
for f in "$@"; do
  [ -f "$f" ] || { echo "release-upload.sh: $f is not a file" >&2; exit 2; }
done

attempts=${RELEASE_UPLOAD_ATTEMPTS:-4}
delay=${RELEASE_UPLOAD_DELAY:-10}
[[ $attempts =~ ^[1-9][0-9]*$ ]] || { echo "RELEASE_UPLOAD_ATTEMPTS is not a positive whole number: $attempts" >&2; exit 2; }
[[ $delay =~ ^[0-9]+$ ]] || { echo "RELEASE_UPLOAD_DELAY is not a whole number of seconds: $delay" >&2; exit 2; }

tmp=$(mktemp -d) || exit 1
trap 'rm -rf "$tmp"' EXIT

sha() { sha256sum "$1" | awk '{ print $1 }'; }
bytes() { wc -c <"$1" | tr -d ' '; }

stored_size() {
  local listing
  listing=$(gh release view "$tag" --json assets --jq '.assets[] | "\(.name)\t\(.size)"') || return 2
  printf '%s\n' "$listing" | awk -F'\t' -v n="$1" '$1 == n { print $2; found = 1; exit } END { exit !found }'
}

upload() {
  local file=$1 name sum size rsize rsum n=0 st
  name=$(basename "$file")
  sum=$(sha "$file")
  size=$(bytes "$file")
  while [ "$n" -lt "$attempts" ]; do
    n=$((n + 1))
    rsize=$(stored_size "$name")
    st=$?
    if [ "$st" -eq 0 ]; then
      rm -rf "$tmp/dl" && mkdir "$tmp/dl" || exit 1
      if gh release download "$tag" --pattern "$name" --dir "$tmp/dl" --clobber && [ -f "$tmp/dl/$name" ]; then
        rsum=$(sha "$tmp/dl/$name")
        if [ "$rsum" = "$sum" ] && [ "$rsize" = "$size" ]; then
          echo "$name is already on $tag with size $size and sha256 $sum; counted uploaded"
          return 0
        fi
        echo "$name on $tag differs from the built asset: release asset sha256 $rsum size $rsize, built sha256 $sum size $size" >&2
        exit 1
      fi
    elif [ "$st" -eq 1 ]; then
      if gh release upload "$tag" "$file"; then
        echo "uploaded $name to $tag"
        return 0
      fi
    fi
    [ "$n" -lt "$attempts" ] && sleep "$delay"
  done
  echo "$name did not upload to $tag after $attempts attempts" >&2
  exit 1
}

for f in "$@"; do
  upload "$f"
done
