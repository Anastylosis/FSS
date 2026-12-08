#!/usr/bin/env bash
# Usage: check-stamp.sh BINARY VERSION
# Fails unless VERSION is stored as a string of its own in BINARY, which is how
# the linker keeps a -X value. A plain substring search would match dependency
# version strings, so printable runs (like strings(1)) are compared whole.
set -euo pipefail

[ "$#" -eq 2 ] || { echo "usage: $0 BINARY VERSION" >&2; exit 2; }

# No -q on the last grep: an early exit would SIGPIPE the first one.
if ! LC_ALL=C grep -aoE '[[:print:]]{3,}' -- "$1" | grep -xF -- "$2" >/dev/null; then
  echo "::error::$1 does not carry the version $2"
  exit 1
fi
echo "ok: $1 carries $2"
