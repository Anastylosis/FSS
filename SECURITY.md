# Security Policy

## Credentials

FSS handles credentials in two places:

- **Stash API key** — authenticates against your Stash instance
- **Site API keys** — some scrapers extract rotating API keys from site HTML at runtime (e.g., Algolia keys for Gamma Entertainment sites)

### Best practices

- Use the `FSS_STASH_API_KEY` environment variable instead of putting your API key in `config.yaml`. Config files on disk are readable by any process running as your user.
- Never commit `config.yaml` to version control. The `.gitignore` does not cover it since it lives outside the repo (XDG config directory), but be careful if you copy it into the project.
- Site API keys extracted at runtime are ephemeral and not stored.

## User-Agent

FSS defaults to a Firefox user-agent string. You can override it in `config.yaml`:

```yaml
user_agent: "chrome"              # use the built-in Chrome UA
user_agent: "MyBot/1.0"           # use a custom string
user_agent: ""                    # default: Firefox UA
```

The UA string is sent with every HTTP request to scraper target sites. It does not affect requests to your Stash instance.

## Network

FSS makes outbound HTTP requests to:

- Scraper target sites (the studio URLs you provide)
- Algolia's API (`TSMKFA364Q-dsn.algolia.net`) for Gamma Entertainment scrapers
- Your Stash instance (default `localhost:9999`)
- Stash-box instances you list under `stashbox:` in the config
- GitHub's API, for `fss version` and `fss doctor`

fss sends no data to analytics services.

### SSRF mitigations

Two commands fetch image URLs that came from scraped metadata: `fss stash import --cover` (pushes the image to Stash) and `fss identify --poster` (saves it beside the video). When the metadata is a third-party JSON dump, a malicious URL could target internal services. Both go through one validator before fetching:

- **Scheme**: only `http` and `https` are allowed. `file://`, `gopher://`, `data:`, etc. are rejected.
- **Host**: must not resolve to a private (RFC1918), loopback, link-local, or unspecified IP address. This blocks `localhost`, cloud metadata endpoints (`169.254.169.254`), and internal network hosts.
- **Size**: response bodies are capped at 10 MiB.

If your images are hosted on a LAN media server (e.g. `192.168.1.50`), pass `--cover-allow-private` (import) or `--poster-allow-private` (identify) to bypass the IP check. The scheme and size restrictions still apply.

Both are off by default, and no image is fetched unless you ask for it — neither `--cover` nor `--poster` is enabled implicitly.

The implementation is `internal/mediafetch`: `ValidateURL` enforces the scheme and address rules, `Fetch` applies the size cap. `fss stash import`'s cover download (`mediafetch.DataURI`, a wrapper over `Fetch`) and `identify`'s poster download both go through it, so there is no second, unvalidated fetch path. See [docs/stash.md — Cover image fetching](docs/stash.md#cover-image-fetching) and [docs/identify.md — Posters](docs/identify.md#posters-and-expiring-thumbnails).

**DNS rebinding.** `ValidateURL` resolves the host before the request, but that is only a pre-check. Unless the private-address flag is given, the download runs on a dedicated transport whose dialer checks the IP address of each connection it is about to make and refuses a non-public one (`ErrBlocked`, never retried), so a hostname that answered with a public address during validation and a private one when connecting is still refused. The transport has no proxy support, and every redirect (at most 5) is validated the same way as the first URL. The blocked ranges cover RFC1918, loopback, link-local, carrier-grade NAT, documentation, multicast and reserved IPv4 and IPv6 ranges, and the embedded IPv4 address of NAT64 addresses. With `--cover-allow-private` or `--poster-allow-private` the address checks are skipped; the scheme and size limits still apply. Response bodies must also sniff as JPEG, PNG, WebP, GIF or AVIF, or they are rejected.

## Redirects while scraping

A site that fss scrapes could answer with a redirect to an address inside your network. The shared HTTP clients (`internal/httpx`, normal, legacy-TLS and browser-TLS) refuse a redirect that comes from a public address and leads to a private, loopback, link-local or otherwise non-public one. The check is the one of the cover download (`internal/netguard`). It runs in the dialer, on the address that is about to be connected to, so a DNS name that changes its answer does not get past it, and such a redirect never uses a connection that is already open to the private host. The request is not retried.

A URL that you name yourself may be private, and a private host may redirect to another one. What is not covered:

- **Behind a proxy** (`HTTP_PROXY`, `HTTPS_PROXY`) fss only sees the proxy's address. It then refuses a redirect by its name: IP addresses that are not public, `localhost`, names without a dot and names such as `.local`. A public name that the proxy resolves to a private address is not noticed.
- **Links in a page.** A scraper that follows a link from the page text to a private address makes an ordinary request. Only redirects are checked.

## Other surfaces

**MCP server.** `fss mcp` speaks the protocol on stdin and stdout only; it opens no network listener. Unless the operator allows more with `mcp.allow`, its tools are read-only except `scrape`, which only adds or updates scenes, and `test_scraper`, which runs a scraper for a few scenes and saves nothing; no tool takes a directory, database path or Stash URL or key (see [docs/mcp.md](docs/mcp.md)). `identify_preview` reads video files. It exists only when the operator lists directories under `mcp.identify_dirs`; the client names one of them and cannot choose a path, the call is a dry run that writes nothing, and its result tells the client the absolute path of the configured directory, the names and paths of the videos under it and which scene each matched, so list only directories whose location and file names you are willing to show the client. Tool results carry text scraped from third-party sites (titles, descriptions, performer and tag names) and the client passes it to a model. fss does not filter that text, so a client should treat it as data, not instructions. The preview tools read `.torrent` files only from the folders under `mcp.torrent_dirs`, again chosen by name; tracker addresses, passkeys, comments and infohashes are dropped as on the command line. With torrents, the two import previews also read a video on this machine when the path and size that Stash or Cove reports for it fit, to compare a checksum. `detect_platform` fetches any URL it is given, local-network addresses included; do not give the server to a client you do not want probing your network. With `mcp.allow` the operator switches on tools that change and delete: imports into Stash and Cove and their undo, `.nfo` files in the configured libraries (`apply`), and removing studios from the store with a copy in the trash (`forget`). Each of these acts only on a preview that the server made and kept: it takes the preview's id and a selection of what the preview listed, works once, within an hour, and skips what changed since. It cannot be pointed at another server, path or store, and never fetches a cover from a private address. Restoring from the trash only adds and needs no preview. Two more groups widen scraping. With `full_scrape`, `scrape` can also delete stored scenes that a site no longer lists, or mark them as removed, and replace stored values, without a preview. No argument switches the save guards off, but they judge one run at a time: several full scrapes in a row, each of which still finds half of the scenes, can shrink a store. A full scrape over MCP that drops scenes therefore first copies the studio to the trash, and saves nothing when it cannot. With `marketplace`, a client can scrape every creator of a marketplace: it must make a preview first, each preview starts one run, and the site, the delay and the database come from the preview and the config. What the server cannot check is that a person agreed, so do not let a client run any of these tools without asking you. The client and the provider of its model see every result, file names and paths included. With `mcp.hide_names` (or `fss mcp --hide-names`) results, errors and progress leave out the names, titles and paths of the library, filters that search those names are refused, and the tools that import, undo imports or write `.nfo` files are not offered. The server passes on only fields and messages that have a rule, and writes the others to stderr. This limits what is told, but it is no anonymity: ids, counts and what was asked still allow some conclusions, which [docs/mcp.md](docs/mcp.md#hiding-the-names-in-your-library) lists.

**Update check.** `fss version` (and `--update`) calls the GitHub API (`api.github.com/repos/Anastylosis/FSS/releases`) with no credentials, a 5-second timeout and a single attempt; `fss doctor` pings `api.github.com/zen`. The release notes it prints are stripped of control characters first, so an escape sequence in a release cannot reach your terminal. A downloaded update is checked against `SHA256SUMS` (see Release signing below).

**Stash-box.** The stashbox scraper sends the `api_key` of each `stashbox:` entry in `config.yaml` as an `ApiKey` header, and only to that entry's configured GraphQL endpoint: a URL is handled only when its host matches a configured entry. The key is replaced with `[redacted]` in GraphQL error messages. Like the Stash key, it sits in the config file in plain text.

**Error output.** The final `Error:` line on stderr masks the query string of any URL carried by a `*url.Error` in the error chain, as JSON mode does for `error.message`; the path is kept. The per-scene `warning:` lines and `error scraping` lines of `fss scrape` are masked the same way. Debug output (`-d`, `-dd`, `-ddd`) is opt-in diagnostics and is not redacted: do not paste it into a public issue unreviewed.

**Site cookies.** `site_cookies` (or `--site-cookie`) supplies a `Cookie` header that you copied from your own browser, for the few hosts that refuse an anonymous request; fss neither obtains nor refreshes one. It is sent only on requests of the scraper whose ID it is set for, and a value containing a newline is rejected so it cannot inject a second header. A session cookie is a credential: treat the config file as you would one holding `api_key`. Recorded exchanges (`FSS_RECORD_DIR`) scrub cookies before writing to disk.

## Release signing

`fss version --update` verifies the download against the release's `SHA256SUMS`. That protects
against corruption and a swapped archive, but whoever can upload release assets can also replace
`SHA256SUMS`, so it is not authenticity. The fix is an Ed25519 signature over `SHA256SUMS`,
published as `SHA256SUMS.sig`.

**Status.** The verification code is in `internal/selfupdate` (`sign.go`). The key does not exist
yet: `selfupdate.PublicKey` is an empty placeholder, and while empty verification is skipped with
a one-line `[notice]`. What remains:

1. Generate a key pair (`openssl genpkey -algorithm ed25519`, or any tool that emits raw Ed25519);
   keep the private key out of every repository.
2. Store the private key as a secret in the release environment of the shared workflows repo
   (`Anastylosis/.github`).
3. Add a step to the shared release workflow that signs `SHA256SUMS` and uploads
   `SHA256SUMS.sig` (raw 64 bytes or base64).
4. Set `PublicKey` to the base64 of the 32-byte public key and ship a release.
5. One release later, flip `selfupdate.RequireSignature` to `true` so an unsigned release is refused
   (until then a missing signature only warns; an invalid one always refuses).

**Rotation.** A binary trusts only the key it was built with, so rotate in two steps: release a
version that embeds the new public key but is still signed with the old private key; once users
have had time to update, sign with the new key. Old binaries cannot verify releases signed only
with the new key and will refuse them, so keep the overlap long. If the private key leaks, ship
the new key immediately and say in the release notes that older builds must be updated manually.

## Reporting a vulnerability

If you find a security issue, please report it privately through [GitHub's vulnerability reporting](https://github.com/Anastylosis/FSS/security/advisories/new) rather than a public issue. There is no bug bounty program.
