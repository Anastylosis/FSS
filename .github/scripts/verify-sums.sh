#!/usr/bin/env bash
# Usage: verify-sums.sh SUMS_FILE FILE...
# Fails unless SUMS_FILE exists and lists every FILE (by base name) exactly
# once with a matching SHA-256.
set -euo pipefail

if [ "$#" -lt 2 ]; then
  echo "usage: $0 SUMS_FILE FILE..." >&2
  exit 2
fi

sums=$1
shift

if [ ! -s "$sums" ]; then
  echo "::error::checksum file $sums is missing or empty"
  exit 1
fi

# macOS runners have no sha256sum. Read from stdin: sha256sum prefixes the hash
# with "\" when the path contains a backslash, as Windows runner paths do.
sha256() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum < "$1" | cut -d' ' -f1
  else
    shasum -a 256 < "$1" | cut -d' ' -f1
  fi
}

for file in "$@"; do
  if [ ! -f "$file" ]; then
    echo "::error::$file does not exist"
    exit 1
  fi
  name=$(basename -- "$file")
  # "hash  name" or "hash *name"; the name is matched literally.
  want=$(awk -v n="$name" '{ f = $2; sub(/^\*/, "", f); if (f == n) print tolower($1) }' "$sums")
  if [ -z "$want" ]; then
    echo "::error::$name has no entry in $(basename -- "$sums")"
    exit 1
  fi
  if [ "$(printf '%s\n' "$want" | wc -l)" -ne 1 ]; then
    echo "::error::$name is listed more than once in $(basename -- "$sums")"
    exit 1
  fi
  got=$(sha256 "$file")
  if [ "$got" != "$want" ]; then
    echo "::error::checksum mismatch for $name: expected $want, got $got"
    exit 1
  fi
  echo "ok: $name $got"
done
