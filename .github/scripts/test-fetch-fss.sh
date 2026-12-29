#!/usr/bin/env bash
# Self-test for verify-sums.sh and fetch-fss.sh, with a fake gh on PATH.
set -euo pipefail

here=$(cd -- "$(dirname -- "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin" "$work/rel"

tag=v1.2.3
arch="fss-$tag-linux-amd64.tar.gz"
printf 'binary' > "$work/fss"
tar czf "$work/rel/$arch" -C "$work" fss
(cd "$work/rel" && sha256sum "$arch" > SHA256SUMS)

# FAKE_ATTEST=ok|fail; every call is logged to $work/gh.log.
cat > "$work/bin/gh" <<'GH'
#!/usr/bin/env bash
echo "$*" >> "$FAKE_LOG"
case "$1 $2" in
  "release download")
    while [ "$#" -gt 0 ]; do
      case $1 in --dir) dir=$2 ;; --pattern) pat=$2 ;; esac
      shift
    done
    cp "$FAKE_REL/$pat" "$dir/$pat" ;;
  "attestation verify") [ "$FAKE_ATTEST" = ok ] ;;
  *) exit 99 ;;
esac
GH
chmod +x "$work/bin/gh"
export PATH="$work/bin:$PATH" FAKE_LOG="$work/gh.log" FAKE_REL="$work/rel" GITHUB_REPOSITORY=Anastylosis/FSS

fail() { echo "FAIL: $*" >&2; exit 1; }

# verify-sums
"$here/verify-sums.sh" "$work/rel/SHA256SUMS" "$work/rel/$arch" >/dev/null
# Windows runner paths contain backslashes.
mkdir "$work/back\\slash"
cp "$work/rel/$arch" "$work/back\\slash/"
"$here/verify-sums.sh" "$work/rel/SHA256SUMS" "$work/back\\slash/$arch" >/dev/null || fail "path with a backslash rejected"
cp "$work/rel/$arch" "$work/bad.tar.gz"
sed "s/$arch/bad.tar.gz/" "$work/rel/SHA256SUMS" > "$work/bad.sums"
printf x >> "$work/bad.tar.gz"
if "$here/verify-sums.sh" "$work/bad.sums" "$work/bad.tar.gz" >/dev/null; then fail "tampered file passed"; fi

# fetch-fss: attested
: > "$work/gh.log"
FAKE_ATTEST=ok "$here/fetch-fss.sh" "$tag" "$work/out" linux-amd64 >/dev/null
[ -f "$work/out/linux-amd64/fss" ] || fail "binary not extracted"
grep -q -- "attestation verify .*$arch --repo Anastylosis/FSS --signer-workflow Anastylosis/.github/.github/workflows/go-release.yml" "$work/gh.log" || fail "attestation not verified with the pinned signer"

# fetch-fss: attestation fails
rm -rf "$work/out2"
if FAKE_ATTEST=fail "$here/fetch-fss.sh" "$tag" "$work/out2" linux-amd64 >/dev/null 2>&1; then fail "unattested archive accepted"; fi
[ ! -e "$work/out2/linux-amd64/fss" ] || fail "binary extracted despite failed attestation"

# fetch-fss: checksum mismatch stops before attestation
printf x >> "$work/rel/$arch"
: > "$work/gh.log"
if FAKE_ATTEST=ok "$here/fetch-fss.sh" "$tag" "$work/out3" linux-amd64 >/dev/null 2>&1; then fail "bad checksum accepted"; fi
if grep -q attestation "$work/gh.log"; then fail "attestation ran after a checksum failure"; fi

echo "all tests passed"
