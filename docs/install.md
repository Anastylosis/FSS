# Installing FSS

Pick one — Homebrew or a system package for auto-updates, a pre-built binary if you would rather not add a tap, Docker if you prefer containers, source if you want to hack on it.

Already installed? `fss version` reports the build and checks for a newer release; `fss version --update` installs it, or names the package-manager command to run when your copy is managed by one. See [usage.md](usage.md#fss-version).

## Homebrew (macOS and Linux)

```bash
brew install anastylosis/tap/fss
fss version
```

`brew upgrade` picks up new releases. The formula installs the same pre-built
binary as the archives below (macOS and Linux, arm64 and amd64), so it needs
no Go toolchain, and it installs bash/zsh/fish completions for you. Every
release re-renders the formula in
[`anastylosis/homebrew-tap`](https://github.com/Anastylosis/homebrew-tap),
where the tap's own CI runs `brew audit`, `brew install` and `brew test` on
both platforms before you ever see it.

## Pre-built binary

Download the archive for your platform from the [latest release](https://github.com/Anastylosis/FSS/releases/latest), extract, and put the binary on your `PATH`. All binaries are static (no runtime dependencies).

Asset naming: `fss-<version>-<os>-<arch>.tar.gz` (or `.zip` for Windows). Available platforms: `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`.

### Linux

```bash
# Resolves to the latest tag (e.g. v1.11.0) by following the GitHub redirect.
VERSION=$(curl -sIL -o /dev/null -w '%{url_effective}' https://github.com/Anastylosis/FSS/releases/latest | sed 's|.*/||')
ARCH=amd64    # or arm64 for Raspberry Pi 4/5, ARM cloud instances, etc.

curl -LO https://github.com/Anastylosis/FSS/releases/download/${VERSION}/fss-${VERSION}-linux-${ARCH}.tar.gz
tar xzf fss-${VERSION}-linux-${ARCH}.tar.gz
sudo install -m 0755 fss /usr/local/bin/fss
fss version
```

If you don't have sudo, drop `fss` into `~/.local/bin/` (already on your `PATH` on most distros) instead.

### macOS

```bash
VERSION=$(curl -sIL -o /dev/null -w '%{url_effective}' https://github.com/Anastylosis/FSS/releases/latest | sed 's|.*/||')
ARCH=arm64    # Apple Silicon (M1+); use amd64 for Intel Macs

curl -LO https://github.com/Anastylosis/FSS/releases/download/${VERSION}/fss-${VERSION}-darwin-${ARCH}.tar.gz
tar xzf fss-${VERSION}-darwin-${ARCH}.tar.gz
sudo install -m 0755 fss /usr/local/bin/fss

# Gatekeeper will block unsigned binaries the first time. Either:
xattr -d com.apple.quarantine /usr/local/bin/fss
# or: System Settings → Privacy & Security → "Open anyway" after the first failed run.

fss version
```

### Windows (PowerShell)

```powershell
$Version = (Invoke-RestMethod -Uri "https://api.github.com/repos/Anastylosis/FSS/releases/latest").tag_name

Invoke-WebRequest -Uri "https://github.com/Anastylosis/FSS/releases/download/$Version/fss-$Version-windows-amd64.zip" -OutFile fss.zip
Expand-Archive -Path fss.zip -DestinationPath .

# Move into a folder that's on your PATH, e.g.:
New-Item -ItemType Directory -Force -Path "$env:USERPROFILE\bin" | Out-Null
Move-Item -Force fss.exe "$env:USERPROFILE\bin\fss.exe"

# Add %USERPROFILE%\bin to your PATH (one-time):
[Environment]::SetEnvironmentVariable("Path", "$env:Path;$env:USERPROFILE\bin", "User")
# Restart your shell, then:
fss version
```

### Windows (Scoop)

A Scoop manifest template ships in the repository (`packaging/scoop/fss.json`), but no bucket
publishes it yet, so `scoop install fss` does not work today. Once the bucket exists the install
will be `scoop bucket add <bucket> <url>` then `scoop install fss`, and `scoop update fss` will
update it. `fss version --update` already recognises a Scoop install and prints that command
instead of replacing the binary.

## System package (.deb / .rpm / AUR)

Each release also publishes `.deb` and `.rpm` packages. Download them from the [latest release](https://github.com/Anastylosis/FSS/releases/latest).

```bash
TAG=$(curl -sIL -o /dev/null -w '%{url_effective}' https://github.com/Anastylosis/FSS/releases/latest | sed 's|.*/||')
VERSION=${TAG#v}    # asset filenames drop the leading "v"
ARCH=amd64          # or arm64

# Debian / Ubuntu
curl -LO "https://github.com/Anastylosis/FSS/releases/download/${TAG}/fss_${VERSION}_${ARCH}.deb"
sudo dpkg -i "fss_${VERSION}_${ARCH}.deb"

# Fedora / RHEL (rpm names the architecture differently)
RPM_ARCH=$([ "$ARCH" = arm64 ] && echo aarch64 || echo x86_64)
curl -LO "https://github.com/Anastylosis/FSS/releases/download/${TAG}/fss-${VERSION}-1.${RPM_ARCH}.rpm"
sudo rpm -i "fss-${VERSION}-1.${RPM_ARCH}.rpm"
```

### Arch Linux (AUR)

```bash
yay -S fss
```

## Docker (multi-arch image on GHCR)

```bash
docker pull ghcr.io/anastylosis/fss:latest
docker run --rm ghcr.io/anastylosis/fss:latest list-scrapers
```

See [docker.md](docker.md) for volume conventions, the bind-mount UID gotcha, and a `docker compose` example with Stash.

## Verifying a download

Each release publishes a `SHA256SUMS` file listing the SHA-256 hash of every archive and package. `fss version --update` already checks the download against it. You can check it yourself too:

```bash
# Linux
sha256sum --ignore-missing --check SHA256SUMS

# macOS
shasum -a 256 --ignore-missing -c SHA256SUMS
```

On Windows, compare `Get-FileHash fss-<tag>-windows-amd64.zip -Algorithm SHA256` with the matching line in `SHA256SUMS`.

A checksum shows that the file arrived intact. It does not show who built it. Each release artifact also carries a SLSA build provenance attestation that names the workflow run and commit that produced it. Check it with the [GitHub CLI](https://cli.github.com/):

```bash
gh attestation verify fss-<tag>-linux-amd64.tar.gz --owner Anastylosis
```

A successful check names the workflow and the commit it was built from. Use `--owner`, not `--repo`: the release workflow lives in a shared repository, so a check limited to `Anastylosis/FSS` fails.

**Not signed yet.** `SHA256SUMS` carries no signature, so anyone who can replace a release asset could also replace `SHA256SUMS`. The attestation is the only check on origin for now. The planned Ed25519 signature is described in [SECURITY.md](../SECURITY.md#release-signing).

## Build from source

Requires Go 1.26+ (the `go` directive in `go.mod`). Releases are built with the
newer Go named on `go.mod`'s `toolchain` line, and with Go's default
`GOTOOLCHAIN=auto` an older Go downloads that version to build fss; set
`GOTOOLCHAIN=local` to build with the Go you have.

```bash
git clone https://github.com/Anastylosis/FSS
cd FSS
go build -o fss .
./fss version
```

Or via `go install` (binary lands in `$GOBIN`, typically `~/go/bin/`):

```bash
go install github.com/Anastylosis/FSS@latest
```
