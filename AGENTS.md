# AGENTS.md

This repository builds **mc-gost**, a Minecraft Java reverse proxy client with
two variants and a launcher mod:

- **desktop:** the Wails application with status, logs, settings, and overrides
  edited in its UI;
- **headless:** a pure Go command-line process with no Wails, HTTP UI, or
  settings file;
- **mod:** one universal Fabric/NeoForge JAR that downloads, verifies, and
  launches the matching headless binary.

The user connects Minecraft to a subdomain whose A record points at
`127.0.0.1`, and the client forwards that connection through a GOST KCP tunnel
to a server-side GOST forwarder, which sends HAProxy PROXY v2 to the real
Minecraft server.

Read `DESIGN.md` before changing architecture, protocol handling, discovery, or
security code.

## Non-negotiable product decisions

1. **Transport is fixed: GOST `forward` over KCP.**
   - Server: GOST `forward` handler on a `kcp` listener, with a fixed
     `forwarder.nodes` target and `handler.metadata.proxyProtocol: 2`.
   - Client: GOST KCP dialer + `forward` connector.
   - The server target is never chosen by the client. If a feature appears to
     require client-chosen targets, it is out of scope.
   - Do not add alternative GOST application protocols or a second tunnel mode
     without an explicit design change.

2. **Release targets and artifacts:**
   - Linux amd64, Linux arm64, Windows amd64, Windows arm64, macOS amd64,
     macOS arm64.
   - Two variants per OS/arch: desktop (Wails) and headless (pure Go CLI).
   - Ship plain executables only: 12 raw binaries, one universal mod JAR, and
     `checksums.txt`. No archives, installers, MSI/NSIS, `.deb`, `.rpm`,
     AppImage, WebView2 bootstrapper, or `.app` bundles.
   - No auto-start/start-at-login. No tray icon. The desktop app keeps running
     while its window is minimized; closing the window quits.

3. **TXT is a pointer, never the config or secret store.**
   - TXT contains only the config URL, in the form
     `gost=https://domain.tld/config.json;`.
   - The JSON config is fetched over HTTPS.
   - The KCP key travels only over HTTPS, never in DNS TXT.
   - TXT is unauthenticated. HTTPS with certificate verification is the trust
     anchor.

4. **Redirects are allowed, but every hop is revalidated.**
   - HTTPS only, port 443 only.
   - No userinfo, no IP literals, no fragments.
   - Every hop must remain on the same registrable domain (eTLD+1) as the
     handshake hostname.
   - Every hop's resolved addresses must be public; private, loopback,
     link-local, CGNAT, multicast, documentation, benchmarking, and reserved
     ranges are rejected at dial time. Resolve at dial time and reject the whole
     lookup/host before dialing if any answer is non-public (mixed
     public/non-public answers fail; never partially dial the public subset).
   - Maximum 3 redirects; a total fetch budget applies.
   - Tests must cover same-domain redirects, cross-domain rejection, HTTP
     downgrade rejection, private-IP rejection, redirect loops, and too many
     redirects.

5. **Never feed remote JSON into GOST's config loader.**
   - Parse the config into a small, strict, versioned schema.
   - Construct fixed GOST components from allowlisted fields only.
   - Unknown fields, invalid types, and out-of-range values fail closed.

6. **The KCP key is public information.**
   - It obfuscates traffic; it is not authentication and does not prevent use.
   - Safety comes from a fixed server-side target, GOST connection/rate
     limiters, firewall rules, and operator controls.
   - Do not describe KCP `crypt` as authenticated encryption or access control.

7. **Bound everything.**
   - Frame sizes, host lengths, TXT size, config size, URL length, redirects,
     DNS/HTTP/dial timeouts, active connections, per-hostname connections, status
     pings, caches, log lines, KCP sessions, override arguments, config files,
     downloads, and child shutdown waits all have hard limits.
   - See the limits table in `DESIGN.md`.

8. **Variant ownership and mod launcher:**
   - **Headless** has no Wails, embedded frontend, HTTP server, browser UI,
     token, or settings file. It logs to stderr and is configured only by
     flags: `--listen-port`, `--overrides <json>`, `--watch-stdin`, and
     `--dns-filter-check[=true|false]`. It logs a one-line snapshot of proxy
     connection, tunnel/session, and KCP counters every 60 seconds.
   - When launched by the mod, `config/mc-gost.properties` is the source of
     truth for headless overrides, listen port, missing-binary handling, and
     the startup DNS-filter opt-out. The mod passes port, overrides, and
     `--dns-filter-check=false` as flags. Blank override values mean "use the
     server value".
   - **Desktop** is a separate manual download. Its UI and `settings.json` own
     its overrides, listen port, and DNS-filter opt-out. The mod never
     downloads, launches, or configures desktop.
   - The mod is a single universal client JAR for Fabric and NeoForge with both
     `fabric.mod.json` and `META-INF/neoforge.mods.toml`. It targets Java 21
     and Minecraft 1.20.5+ (client only), uses no Minecraft classes, bundles no
     runtime dependencies, and keeps loader APIs in thin entrypoint wrappers.
   - The mod catches `Throwable` at entrypoint and worker boundaries, logs with
     SLF4J, and never crashes Minecraft. Download, checksum, platform, config,
     port, or child failures disable the launch for that session with a clear
     log message.
   - `missingBinary=ask` is the default: a valid cached binary still launches,
     but a missing or unverified binary is never downloaded; the mod logs a
     multi-line notice with the path, expected SHA-256, pinned download URL, and
     config instructions 5 times, 60 seconds apart, then skips launch for the
     session. `allow` downloads automatically; `deny` skips without the
     detailed notice. There is no Java Swing dialog.
   - The mod downloads only HTTPS GitHub release URLs baked into the JAR at
     build time, verifies the baked SHA-256 for the matching headless
     `<os>.<arch>` binary before installation or execution, and rejects
     checksum mismatches. No user config selects a download URL.
   - The mod keeps the child's stdin pipe open, launches with `--watch-stdin`,
     and on JVM shutdown closes stdin first, waits within one shared 5-second
     total budget, then calls `destroy()`/`destroyForcibly()`.

9. **Desktop-only developer mode:**
   - Only the desktop GUI exposes developer mode. Headless has no flag, setting,
     or environment path for it.
   - It is off by default, session-only (never persisted), and enabled through
     the UI with a hard-coded password in the desktop-only source. The password
     is public and is not a security boundary.
   - While active, config URL policy (HTTPS, port 443, same-site, userinfo,
     fragment, IP-literal host), TLS certificate verification, and public
     endpoint/host checks log a warning and continue instead of stopping.
   - Structural input validation, redirect limits, timeouts, size limits,
     strict JSON parsing, KCP metadata requirements, and connection limits
     remain enforced. Disabling developer mode or restarting clears caches and
     restores the normal protections.

## Dependencies and versions

Use these exact major/minor lines unless a deliberate upgrade is made:

```text
Go                    1.27.5
Wails                 v3.2.0 (CLI and framework pinned exactly; desktop only)
Java                  21 (mod compile target)
Gradle                9.9.4 via mod/gradlew wrapper (mod builds and CI)
go-gost/x             v0.34.6
go-gost/core          v0.6.1
golang.org/x/net      current pinned release
```

Do **not** import `github.com/go-gost/gost`; it is a CLI module and is not
importable at `v3.3.3`. Use `x` + `core` for the client and E2E helpers. The
server-side GOST forwarder and the Minecraft upstream are external; this
repository delivers the client, the mod launcher, and a self-contained E2E
fixture, not a server deployment.

Wails v3.2 purego is experimental and applies only to the desktop variant. Pin
exact versions. Keep the Wails UI layer thin; core packages and the headless
binary must build and test without Wails and without CGO. The mod has no
bundled runtime dependencies: Fabric Loader, NeoForge/FML, and SLF4J are
`compileOnly` dependencies provided by the game/loader.

## Expected repository layout

```text
cmd/mc-gost/              common entry/doctor, desktop and headless entry files
cmd/proxyprotov2udp-to-tcp/ optional PROXY v2 DGRAM→TCP operator companion (not a release artifact)
internal/app/             desktop lifecycle, window state, single instance, settings
internal/proxy/           listener, accept loop, handshake replay, pipe
internal/mcproto/         bounded Minecraft handshake parser
internal/discovery/       DNS TXT lookup and HTTPS config client
internal/config/          schema, merge, validation, clamping, CLI override JSON
internal/gosttunnel/      KCP dialer, metadata layering, lifecycle
internal/security/        domain, URL, IP, redirect validation
internal/logging/         bounded ring, rotation, stderr writer, redaction
internal/settings/        desktop persisted overrides and UI settings
internal/ui/              Wails service bindings (desktop only)
frontend/                 desktop status/log/settings UI
mod/                      universal Fabric/NeoForge launcher and JUnit tests
e2e/                      self-contained integration tests
e2e/gostserver/           minimal GOST forward+KCP fixture for client tests
.github/workflows/        CI and release
```

The proxy core must remain usable from tests and from `mc-gost doctor` without
starting a Wails window. The headless build must not import `internal/app`,
`internal/ui`, any Wails package, or embedded frontend assets.

## Build and test commands

Target commands after scaffolding:

```bash
# frontend and bindings (desktop only)
npm ci
wails3 generate bindings
npm run build

# core and headless tests (no Wails, no CGO required)
go test ./internal/... ./e2e/...
go test -tags headless ./cmd/mc-gost
go test -race ./internal/...
go vet ./...
staticcheck ./...
govulncheck ./...

# mod unit tests (no Minecraft client required)
(cd mod && ./gradlew test)

# Linux desktop build (CGO disabled, purego UI)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -tags purego,production -trimpath ./cmd/mc-gost

# Headless build (no Wails)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -tags headless -trimpath ./cmd/mc-gost

# Windows desktop and headless builds
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -tags purego,production -trimpath -ldflags="-H windowsgui" ./cmd/mc-gost
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -tags headless -trimpath -ldflags="-H windowsgui" ./cmd/mc-gost

# macOS builds cross-compile from Linux with CGO disabled
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 \
  go build -tags purego,production -trimpath ./cmd/mc-gost
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 \
  go build -tags headless -trimpath ./cmd/mc-gost
```

Linux desktop needs GTK4 + WebKitGTK 6.0 at runtime; GTK3 is not supported.
Windows desktop needs the WebView2 runtime. macOS desktop uses the built-in
WKWebView and is an unsigned, unbundled executable. Headless has no GUI
runtime dependency on any OS. These OS/runtime dependencies are not bundled into
the executables.

Windows headless is built with `-H windowsgui` too. Manual Windows headless
runs are supported only from cmd/PowerShell (redirect stdout/stderr to capture
logs); do not add a console-subsystem build, console attachment, or log-file
fallback. The mod captures stdout/stderr through pipes.

## Coding rules

- Keep the proxy core independent of Wails. Wails services only translate
  state and settings to/from the frontend. The desktop variant alone links
  Wails and the embedded frontend.
- Headless must not import Wails, `internal/app`, `internal/ui`, or frontend
  assets. It wires the core directly, logs to stderr, reads no settings file,
  and reads configuration only from validated flags.
- Headless `--overrides` JSON is parsed strictly, rejects unknown keys and
  trailing data, and clamps values with `config.ClampOverrides`. `--listen-port`
  must be 1-65535. Server-authoritative config fields cannot be overridden.
  `--dns-filter-check=false` skips only the startup DNS-filter probes and
  warning; normal DNS/dial filtering remains enforced.
- Use `context.Context` for all network and filesystem work.
- Close every connection, response body, file, and listener on every path.
- Use table-driven tests. Add fuzz targets for handshake, TXT, URL, and JSON
  parsing.
- Normalize hostnames in exactly one place:
  NUL → TCPShield/other suffix → `?` properties (extract `_o`) → strip
  pre-26.4 `id@host` through last `@` → trailing dot → lowercase → IDNA ASCII
  (`Lookup` profile) → validation.
- Preserve the raw handshake bytes. Never rewrite the Minecraft handshake.
- Use `golang.org/x/net/publicsuffix.EffectiveTLDPlusOne` on the full public
  suffix list (including private suffixes), after IDNA normalization and
  trailing-dot stripping.
- Redact KCP keys, config bodies, and sensitive URL components from logs and
  UI. Use text rendering, not HTML, for untrusted hostnames and log text.
- Do not add UI bindings that fetch arbitrary URLs or execute commands.
- Do not log packet payloads.

## Mod launcher rules

- One universal JAR must load on Fabric and NeoForge clients via
  `fabric.mod.json` and `META-INF/neoforge.mods.toml`. Keep separate thin
  loader entrypoints around one Minecraft-free Java core; do not put Fabric
  and NeoForge APIs in shared code.
- `--release 21`. Only `compileOnly` loader/NeoForge/SLF4J dependencies and
  test-only JUnit dependencies. The JAR must contain no bundled third-party
  classes.
- Require Minecraft 1.20.5+ on both loaders (Fabric metadata must not use `*`).
  Purpose: prevent Java 21 class-version crashes on older Java runtimes.
- Wrap entrypoint and daemon-worker code in `catch (Throwable)`. No mod error
  may escape to Minecraft or the loader. Log with SLF4J, and fall back to
  stderr only if logging itself fails.
- The mod launches only the headless variant. It never downloads or launches
  the desktop binary.
- Auto-create `config/mc-gost.properties` with `enabled=true`,
  `missingBinary=ask`, `headless.listenPort=25565`,
  `headless.dnsFilterCheck=true`, and blank KCP override keys. Parse with an
  explicit size cap and UTF-8. Only explicitly set overrides go into the
  `--overrides` JSON; explicit zero/false must be preserved.
  `headless.dnsFilterCheck=false` passes `--dns-filter-check=false`. Invalid
  syntax, `missingBinary` value, port, DNS-check boolean, unknown/duplicate
  keys, or unreadable config logs an error and does not launch.
- `missingBinary=ask` verifies the cache only. If the cached binary is missing
  or invalid, log a multi-line WARN block containing the reason, target path,
  expected SHA-256, pinned GitHub download URL, config file path, and
  instructions to set `allow`, install manually, or set `deny`, 5 times (first
  immediately, then 60 seconds between sends), then skip launch without
  downloading. A valid cached binary launches in all modes. `allow` uses the
  verified automatic download flow; `deny` skips launch without the detailed
  notice. Shutdown interrupts notice delays. Do not add a Swing/AWT or
  Minecraft-screen dialog.
- Use the baked manifest for release tag, HTTPS GitHub base URL, and SHA-256 of
  the six headless `<os>.<arch>` binaries. Never accept a URL from config.
  Follow only HTTPS redirects (no HTTP downgrade), bound time/download size,
  verify SHA-256 before installing, write via temp file + atomic move, set
  POSIX owner-execute, and cache by tag + checksum so running binaries are never
  overwritten. Use a `FileChannel` lock for concurrent launches. Log download
  progress every 10 seconds or every 10% (whichever comes first); if the total
  size is unknown, log downloaded bytes every 10 seconds.
- Keep stdin open on the child with `--watch-stdin`; forward merged
  stdout/stderr to SLF4J. On shutdown, close stdin, share one overall 5-second
  total wait budget across the shutdown stages, then call `destroy()` and
  `destroyForcibly()`. Do not log packet payloads or config bodies; the mod
  config contains only safe overrides.

## KCP implementation rules

### Metadata layering

GOST's KCP metadata parser loads `kcp.config`, then unconditionally assigns
flat `kcp.*` keys. Absent flat keys overwrite nested values with zero values.
This can zero the key, crypt, keepalive, MTU, windows, and interval.

Always supply both layers with agreeing values:

```go
md := map[string]any{
    "kcp.config": map[string]any{
        // full config: key, crypt, mode, mtu, sndwnd, rcvwnd,
        // datashard, parityshard, dscp, nocomp, nodelay, interval,
        // resend, nc, acknodelay, smuxver, sockbuf, smuxbuf,
        // streambuf, keepalive
    },
    "kcp.key":       key,
    "kcp.crypt":     crypt,
    "kcp.mode":      "", // compute presets explicitly; do not let Init overwrite
    "kcp.keepalive": 10,
    "kcp.interval":  interval,
    "kcp.mtu":       mtu,
    "kcp.rcvwnd":    rcvwnd,
    "kcp.sndwnd":    sndwnd,
    "kcp.smuxver":   smuxver,
    "kcp.smuxbuf":   1 << 20,
    "kcp.streambuf": 1 << 19,
    "kcp.nocomp":    nocomp,
}
```

`nodelay`, `resend`, `nc`, `acknodelay`, `dscp`, `datashard`, `parityshard`, and
`sockbuf` are read from `kcp.config`; keep them there. Set `kcp.keepalive`
explicitly. Add an E2E test that a wrong key fails and that keepalive is active.

### Session lifecycle

GOST's KCP dialer has no `Close()` and keeps smux sessions in a private map.
It recreates a session when `IsClosed()` is true, but a NAT-blackholed session
can still report open. Do not rely on `IsClosed()` alone, and do not fork the
module. Use a tracked base dialer:

- one KCP dialer per tunnel endpoint;
- create and track `*net.UDPConn` sockets;
- close tracked sockets on cache eviction and shutdown;
- bounded LRU (about 8 entries) with an idle TTL (about 10 minutes);
- reference-count active streams and never evict an active entry;
- always pass `dialer.NetDialerDialOption(...)`; the dialer panics without it;
- track a **session generation and health state** per entry;
- on `IsClosed`, dial/stream failure, write error, or read timeout, mark the
  entry **tainted** and exclude it from new connections;
- new connections immediately create a fresh UDP socket + KCP dialer
  generation while old streams drain;
- retry a failed dial once with the fresh generation;
- close the old base socket only when its refcount reaches zero;
- never wait for a dead session to drain before accepting new logins.

On network change or stream failure, close the session and let the next
Minecraft connection create a new one. Active players will disconnect; that is
acceptable and must be logged clearly.

### PROXY protocol

The server sends **PROXY v2** only. Do not use v1 with KCP: the header writer
does not handle mismatched TCP/UDP address families and can silently omit the
header.

E2E tests must assert the exact PROXY v2 signature, source address, and that
the Minecraft handshake follows the header. The operator's upstream firewall
must only allow the GOST server's address, otherwise PROXY source addresses
are spoofable.

## Discovery and security invariants

- The game hostname is allowed to resolve to loopback; that is the product.
- Wildcard A records (for example `*.example.com → 127.0.0.1`) are accepted for
  game hostnames. Explicit A records are not required.
- The config hostname and KCP tunnel endpoint must resolve to public addresses.
  With wildcard A, the config/tunnel host must be outside the wildcard or have
  an explicit public record.
- Perform IP checks in the custom dialer, at dial time, not before a normal
  dial. Resolve at dial time; if any returned address is non-public, reject the
  whole lookup/host before dialing anything. Never partially dial a mixed
  public/non-public answer set or fall back to a rejected address.
- Apply the same guard to the KCP UDP endpoint.
- Reject a KCP endpoint that resolves to loopback with a clear diagnostic
  ("tunnel endpoint points at this app").
- Cache config and TXT lookups per normalized hostname with singleflight,
  positive/negative TTLs, and a global lookup rate limit.
- Status pings are throttled per hostname. Login/transfer connections are not
  throttled by the status bucket.
- Never use 26.4 handshake query properties (`_id`, `_o`, etc.) for
  authorization or as the sole routing key. `_o` may be used only as a
  same-eTLD+1 TXT fallback.
- On startup, unless opted out, diagnose whether the system DNS resolver/router
  blocks public names that resolve to `127.0.0.1` (`localtest.me`, `lvh.me`,
  `127.0.0.1.nip.io`, `127-0-0-1.sslip.io`, and `localhost.direct`). Probe
  these five exact names concurrently under one shared 2-second deadline.
  Expected result: every probe returns only `127.0.0.1`. If any lookup is
  blocked, fails, or returns a non-loopback/AAAA answer, desktop shows a
  **dismissable warning** and headless logs the warning text. Continue normal
  startup; do not block the listener, config fetch, or tunnel work. Headless
  does not persist dismissal. Opt-out skips the probes and warning entirely:
  desktop `dnsFilterCheck=false` setting, headless
  `--dns-filter-check=false`, mod `headless.dnsFilterCheck=false`; `doctor`
  still runs the check explicitly. This is a DNS-filter diagnostic, not a test
  of the client's public-IP classifier.
- At discovery time, if the actual config or tunnel host resolves to
  loopback/private space, report an actionable error (desktop UI or headless
  stderr log), including the wildcard-A cause when relevant.

## First-ping status response

When a status handshake arrives and no config/tunnel is cached, send a minimal
synthetic Minecraft status response immediately:

- packet `0x00` + bounded JSON: version name `mc-gost`, client protocol echoed,
  players 0/0, description "mc-gost: connecting...";
- handle the follow-up ping packet `0x01` with a pong;
- close the synthetic connection after the pong;
- continue discovery asynchronously so the next ping uses the real tunnel.

Only status receives the synthetic response. Login and transfer are never
answered synthetically. Apply the normal status throttle and bound the JSON.
Test modern status across representative protocol versions, including 26.4.

## Testing requirements

Automated tests must not require a real Minecraft client. Use raw packet
fixtures and a self-contained E2E harness.

Required coverage:

- Handshake protocol versions: 1.7.10 (5), 1.8.9 (47), 1.12.2 (340),
  1.16.5 (754), 1.18.2 (758), 1.19.2 (760), 1.20.1 (763), 1.21.5 (770),
  26.4 (778).
- 26.4 host properties, 1024-byte host, `_id`, `_o`, `id@host`, transfer state.
- Forge markers (`\0FML\0`, `\0FML2\0`, `\0FML3\0`, `\0FORGE`), NeoForge,
  Fabric, BungeeCord host data, TCPShield suffix/prefix, legacy 1.6 ping
  (including uncached close without synthetic response).
- Malformed VarInts, negative/oversized lengths, negative next state, invalid
  UTF-8, NUL injection, truncated packets, 1025-byte hosts, multibyte hosts
  over 1024 UTF-8 bytes, IP literals, trailing dots, IDN.
- TXT parsing without parentheses, multiple records, malformed `gost=`,
  redirect revalidation (including non-443/userinfo/fragment/IP literal),
  public suffix cases, SSRF/DNS-rebinding cases, and mixed public/non-public
  answers rejected before dialing.
- Config schema, bounds, merge precedence, user-override clamping, secret
  redaction.
- Wildcard-A game names and public-loopback diagnostic names: `localtest.me`,
  `lvh.me`, `127.0.0.1.nip.io`, `127-0-0-1.sslip.io`, `localhost.direct`.
  Verify they are rejected as config or tunnel endpoints at dial time.
- Startup DNS-filter diagnostic: blocked/failed loopback-name lookups produce
  a dismissable desktop warning and a headless stderr log warning; the client
  still binds, fetches config, and serves traffic. Desktop dismissal changes
  nothing else; headless has no dismissal state. Opt-out via desktop
  `dnsFilterCheck=false`, headless `--dns-filter-check=false`, and mod
  `headless.dnsFilterCheck=false` performs no probe lookups and emits no
  warning; explicit doctor still runs it.
- Synthetic first-ping status response: correct packet framing, bounded JSON,
  pong, close, follow-up deadline, and no synthetic login/transfer/legacy
  response; test modern status across versions including 26.4.
- KCP generation/health: simulate a NAT drop while a status/idle stream is
  open; verify the next login creates a fresh session immediately, the tainted
  entry is excluded, and old streams drain/close without blocking new work.
  When the 8-generation cache is full with active tainted entries, verify the
  oldest tainted generation is force-closed (active streams dropped/logged) and
  that all-active-healthy overflow fails cleanly.
- Desktop no-tray behavior: minimize keeps the proxy running; closing the
  window quits and closes the listener.
- Headless CLI:
  - build with `-tags headless`; verify `go list -deps` and binary build info
    contain no Wails, `internal/ui`, `internal/app`, or frontend assets;
  - verify no `settings.json` or log file is read or created;
  - strict `--overrides` JSON parsing (unknown keys, wrong types, trailing
    data, size cap, absent vs explicit zero/false) and clamping;
  - `--dns-filter-check=false` skips startup probe lookups/warning and invalid
    boolean values fail before binding;
  - invalid flags/port fail before binding; port conflict exits nonzero with a
    clear stderr error;
  - stdin watcher EOF/read-error shutdown; built-binary integration with a
    stdin pipe exits 0, releases the listener, and closes active connections;
    signal shutdown and already-closed stdin;
  - Linux binary has no GTK/WebKit/X11/Wayland dynamic dependencies.
- Mod launcher (JUnit, no Minecraft):
  - both metadata files target client and require Minecraft 1.20.5+; no
    bundled runtime classes;
  - embedded manifest has release tag, pinned HTTPS base URL, and exactly the
    six headless `<os>.<arch>` SHA-256 values; the mod never requests desktop
    assets;
  - OS/arch mapping, unsupported platforms, config defaults/auto-create
    (`headless.dnsFilterCheck=true`), `missingBinary` modes and invalid values,
    invalid config, blank vs explicit zero/false override serialization,
    `headless.dnsFilterCheck=false` emitting `--dns-filter-check=false`;
  - cache inspection without download; `ask` logs the path, checksum, pinned
    URL, and config instructions 5 times (first immediately, then 60 seconds
    apart) and skips launch; `deny` skips without the notice; `allow`
    downloads; valid caches launch in every mode; shutdown interrupts notice
    repeats and cancels downloads without installing;
  - installer cache hit/miss, file lock serialization, temp file + atomic
    install, size cap, timeouts, HTTPS-only redirects/host allowlist/port/
    userinfo/fragment checks, redirect cap, checksum match/mismatch
    (never install or execute a mismatch), POSIX execute bit;
  - `Throwable` containment at entrypoint/bootstrap/worker, with no process
    started after failure;
  - fake-child supervisor tests: output forwarding, stdin kept open, shutdown
    closes stdin before `destroy`, bounded forced fallback.
- E2E: real DNS packets (miekg/dns), real TLS config server, real GOST
  `forward+kcp` fixture, mock Minecraft client/server, PROXY v2 assertion
  (signature, IPv4/UDP family/proto, source/destination, following handshake).
- Fuzz parsers (handshake, TXT, URL, config JSON, overrides JSON); race
  detector; goroutine/heap leak checks; optional soak test with packet loss and
  source-port churn.

A small manual real-client acceptance pass before release is required; it is
not a CI dependency. Include Fabric 1.20.5+ and NeoForge 1.20.5+ with the
universal mod JAR (download, verify, cache hit, offline failure,
`missingBinary=ask`/`allow`/`deny`, `enabled=false`, overrides, clean Minecraft
exit, killed JVM), headless and
desktop on each release OS/arch, and macOS Gatekeeper behavior.

## CI and release

- Build on one Ubuntu runner.
- Cross-compile 12 raw binaries: linux/windows/darwin × amd64/arm64 ×
  desktop/headless. No macOS-specific jobs, signing, or notarization.
- Build frontend/bindings once. Desktop uses `CGO_ENABLED=0` and
  `-tags purego,production`; headless uses `CGO_ENABLED=0` and `-tags headless`.
  Windows uses `-H windowsgui` for both variants.
- Verify the headless binary links no Wails/UI/frontend package and runs on
  Linux without GTK/WebKit/X11/Wayland libraries, including a stdin-EOF smoke.
- Artifacts: 12 raw binaries, `mc-gost-mod-<tag>.jar`, and `checksums.txt`. No
  archives, installers, or `.app` bundles. Build the mod after the binaries,
  embedding the six headless binary hashes; final checksums cover all binaries
  and the JAR.
- Run Go unit/E2E/headless tests, Java mod tests, fuzz smoke, lint, race, and
  govulncheck before packaging.
- The GOST forwarder is an E2E fixture, not a server deliverable.
- Windows Authenticode signing and Apple signing/notarization are not available
  for the first release. Ship unsigned binaries and document the expected
  SmartScreen and Gatekeeper warnings.
- Pin GitHub Actions, Go, Node, JDK, and Gradle tool versions. Do not put
  secrets in PR workflows.

## Do not

- Do not add auto-start/start-at-login.
- Do not add installers, archive bundles, `.app` bundles, or other packaging
  formats; ship the raw executables, mod JAR, and checksums.
- Do not add client-chosen tunnel targets or an alternative application
  protocol.
- Do not add Wails, an embedded frontend, an HTTP server/control panel, or
  `settings.json` handling to the headless variant.
- Do not add a console-subsystem build, console attach, or log-file fallback
  for Windows headless; keep `-H windowsgui`.
- Do not let the mod download, launch, or configure the desktop variant.
- Do not add runtime dependencies or Minecraft classes to the mod, or require
  Minecraft versions below 1.20.5.
- Do not download or execute a mod-managed binary without the baked SHA-256
  check, or accept a download URL from config.
- Do not let a mod error escape into Minecraft or the mod loader.
- Do not put the config JSON or KCP key in DNS TXT.
- Do not allow a redirect without revalidating its destination.
- Do not use resolve-then-dial hostname checks.
- Do not log keys, config bodies, or Minecraft packet payloads.
- Do not use `http.DefaultClient` or environment proxies for config fetches.
- Do not use PROXY v1.
- Do not import the `gost` CLI module.
- Do not fork `go-gost/x` for KCP lifecycle; use the tracked-socket wrapper and
  upstream a cleanup PR separately.
