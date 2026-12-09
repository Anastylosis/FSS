#!/usr/bin/env bash
# Usage: fetch-fss.sh FSS_TAG DEST PLATFORM...
# Downloads fss-<FSS_TAG>-<PLATFORM> from this repository's release, verifies
# it against that release's SHA256SUMS and extracts the binary, untouched, to
# DEST/<PLATFORM>/fss (fss.exe for windows-*). Each archive must also carry a
# build-provenance attestation signed by the shared go-release workflow.
# Needs GH_TOKEN and GITHUB_REPOSITORY. PLATFORM is <goos>-<goarch>.
set -euo pipefail

if [ "$#" -lt 3 ]; then
  echo "usage: $0 FSS_TAG DEST PLATFORM..." >&2
  exit 2
fi

tag=$1
dest=$2
shift 2
here=$(cd -- "$(dirname -- "$0")" && pwd)

# Never a gui/v* tag, never a branch-like name.
if ! [[ $tag =~ ^v[0-9] ]] || [[ $tag == */* ]]; then
  echo "::error::$tag is not an fss release tag"
  exit 1
fi

mkdir -p "$dest/dl"
rm -f "$dest/dl/SHA256SUMS"
gh release download "$tag" --repo "$GITHUB_REPOSITORY" --dir "$dest/dl" --clobber --pattern SHA256SUMS
if [ ! -s "$dest/dl/SHA256SUMS" ]; then
  echo "::error::release $tag has no SHA256SUMS"
  exit 1
fi

for platform in "$@"; do
  case $platform in
    windows-*) ext=zip bin=fss.exe ;;
    *) ext=tar.gz bin=fss ;;
  esac
  archive="fss-${tag}-${platform}.${ext}"
  rm -f "$dest/dl/$archive"
  gh release download "$tag" --repo "$GITHUB_REPOSITORY" --dir "$dest/dl" --clobber --pattern "$archive"
  "$here/verify-sums.sh" "$dest/dl/SHA256SUMS" "$dest/dl/$archive"
  # The sums come from the same release, so only the attestation proves origin.
  if ! gh attestation verify "$dest/dl/$archive" --repo Anastylosis/FSS \
    --signer-workflow Anastylosis/.github/.github/workflows/go-release.yml; then
    echo "::error::attestation check failed for $archive"
    exit 1
  fi

  out="$dest/$platform"
  rm -rf "$out"
  mkdir -p "$out"
  if [ "$ext" = zip ]; then
    if command -v unzip >/dev/null 2>&1; then
      unzip -q "$dest/dl/$archive" "$bin" -d "$out"
    else
      7z x -y "-o$out" "$dest/dl/$archive" "$bin" >/dev/null
    fi
  else
    tar xzf "$dest/dl/$archive" -C "$out" "$bin"
  fi
  if [ ! -f "$out/$bin" ]; then
    echo "::error::$archive does not contain $bin"
    exit 1
  fi
  chmod 0755 "$out/$bin"
  echo "fss $tag $platform -> $out/$bin"
done
