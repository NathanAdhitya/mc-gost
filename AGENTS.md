# AGENTS.md

This repository builds **mc-gost**, a desktop Minecraft Java reverse proxy.

The user runs the app in the background, connects Minecraft to a subdomain whose
A record points at `127.0.0.1`, and the app forwards that connection through a
GOST KCP tunnel to a server-side GOST forwarder, which sends HAProxy PROXY v2 to
the real Minecraft server.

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

2. **Release targets are only:**
   - Linux amd64
   - Linux arm64
   - Windows amd64
   - Windows arm64
   - macOS is not a release target.
   - Ship plain executables only. No installers, MSI/NSIS, `.deb`, `.rpm`,
     AppImage, or WebView2 bootstrapper.
   - No auto-start/start-at-login. No tray icon. The app keeps running while
     its window is minimized; closing the window quits.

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
     ranges are rejected at dial time.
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
     DNS/HTTP/dial timeouts, active connections, per-domain connections, status
     pings, caches, log lines, and KCP sessions all have hard limits.
   - See the limits table in `DESIGN.md`.

## Dependencies and versions

Use these exact major/minor lines unless a deliberate upgrade is made:

```text
Go                    1.27.x
Wails                 v3.2.0 (CLI and framework pinned exactly)
go-gost/x             v0.34.6
go-gost/core          v0.6.1
golang.org/x/net      current pinned release
```

Do **not** import `github.com/go-gost/gost`; it is a CLI module and is not
importable at `v3.3.3`. Use `x` + `core` for the client and E2E helpers. The
server-side GOST forwarder and the Minecraft upstream are external; this
repository delivers the client and a self-contained E2E fixture, not a server
deployment.

Wails v3.1 purego is experimental. Pin exact versions. Keep the Wails UI layer
thin; core packages must build and test without Wails and without CGO.

## Expected repository layout

```text
cmd/mc-gost/              Wails app entry point and `doctor` subcommand
internal/app/             lifecycle, window state, single instance, settings
internal/proxy/           listener, accept loop, handshake replay, pipe
internal/mcproto/         bounded Minecraft handshake parser
internal/discovery/       DNS TXT lookup and HTTPS config client
internal/config/          schema, merge, validation, clamping
internal/gosttunnel/      KCP dialer, metadata layering, lifecycle
internal/security/        domain, URL, IP, redirect validation
internal/logging/         bounded ring buffer, redaction, rotation
internal/settings/        persisted overrides and UI settings
internal/ui/              Wails service bindings
frontend/                 simple status/log/settings UI
e2e/                      self-contained integration tests
e2e/gostserver/           minimal GOST forward+KCP fixture for client tests
.github/workflows/        CI and release
```

The proxy core must remain usable from tests and from `mc-gost doctor` without
starting a Wails window.

## Build and test commands

Target commands after scaffolding:

```bash
# frontend and bindings
npm ci
wails3 generate bindings
npm run build

# core tests (no Wails, no CGO required)
go test ./internal/... ./e2e/...
go test -race ./internal/...
go vet ./...
staticcheck ./...
govulncheck ./...

# Linux build (CGO disabled, purego UI)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -tags purego,production -trimpath ./cmd/mc-gost

# Windows build
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -tags purego,production -trimpath -ldflags="-H windowsgui" ./cmd/mc-gost
```

Linux needs GTK4 + WebKitGTK 6.0 at runtime; GTK3 is not supported. Windows needs
the WebView2 runtime. These are OS/runtime dependencies; they are not bundled
into the executable.

## Coding rules

- Keep the proxy core independent of Wails. Wails services only translate
  state and settings to/from the frontend.
- Use `context.Context` for all network and filesystem work.
- Close every connection, response body, file, and listener on every path.
- Use table-driven tests. Add fuzz targets for handshake, TXT, URL, and JSON
  parsing.
- Normalize hostnames in exactly one place:
  NUL → TCPShield/other suffix → `?` properties → trailing dot → lowercase →
  IDNA ASCII → validation.
- Preserve the raw handshake bytes. Never rewrite the Minecraft handshake.
- Use `golang.org/x/net/publicsuffix.EffectiveTLDPlusOne` on the full public
  suffix list (including private suffixes), after IDNA normalization and
  trailing-dot stripping.
- Redact KCP keys, config bodies, and sensitive URL components from logs and
  UI. Use text rendering, not HTML, for untrusted hostnames and log text.
- Do not add UI bindings that fetch arbitrary URLs or execute commands.
- Do not log packet payloads.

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
  dial. Resolve → filter every candidate → dial only filtered addresses.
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
- On startup, diagnose whether the system DNS resolver/router blocks public
  names that resolve to `127.0.0.1` (`localtest.me`, `lvh.me`,
  `127.0.0.1.nip.io`, `127-0-0-1.sslip.io`, or `localhost.direct`). Expected
  result: `127.0.0.1`. If the lookups are blocked, fail, or return a
  non-loopback address, show a **dismissable warning** that DNS rebinding
  protection may prevent the bridge subdomain from resolving. Continue normal
  startup; do not block the listener, config fetch, or tunnel work.
  This is a DNS-filter diagnostic, not a test of the app's public-IP
  classifier.
- At discovery time, if the actual config or tunnel host resolves to
  loopback/private space, show an actionable error, including the wildcard-A
  cause when relevant.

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
- 26.4 host properties, 1024-char host, `_id`, `_o`, `id@host`, transfer state.
- Forge markers (`\0FML\0`, `\0FML2\0`, `\0FML3\0`, `\0FORGE`), NeoForge,
  Fabric, BungeeCord host data, TCPShield suffix/prefix, legacy 1.6 ping.
- Malformed VarInts, negative/oversized lengths, invalid UTF-8, NUL injection,
  truncated packets, 1025-char hosts, IP literals, trailing dots, IDN.
- TXT parsing without parentheses, multiple records, malformed `gost=`,
  redirect revalidation, public suffix cases, SSRF/DNS-rebinding cases.
- Config schema, bounds, merge precedence, user-override clamping, secret
  redaction.
- Wildcard-A game names and public-loopback diagnostic names: `localtest.me`,
  `lvh.me`, `127.0.0.1.nip.io`, `127-0-0-1.sslip.io`, `localhost.direct`.
  Verify they are rejected as config or tunnel endpoints at dial time.
- Startup DNS-filter diagnostic: blocked/failed loopback-name lookups produce
  a dismissable warning; the app still binds, fetches config, and serves
  traffic. Dismissing the warning changes nothing else.
- Synthetic first-ping status response: correct packet framing, bounded JSON,
  pong, close, and no synthetic login/transfer response.
- KCP generation/health: simulate a NAT drop while a status/idle stream is
  open; verify the next login creates a fresh session immediately, the tainted
  entry is excluded, and old streams drain/close without blocking new work.
- No-tray behavior: minimize keeps the proxy running; closing the window quits
  and closes the listener.
- E2E: real DNS packets (miekg/dns), real TLS config server, real GOST
  `forward+kcp` fixture, mock Minecraft client/server, PROXY v2 assertion.
- Fuzz parsers; race detector; goroutine/heap leak checks; optional soak test
  with packet loss and source-port churn.

A small manual real-client acceptance pass before release is required; it is
not a CI dependency.

## CI and release

- Build on one Ubuntu runner.
- Matrix: linux/amd64, linux/arm64, windows/amd64, windows/arm64.
- No macOS artifacts, jobs, signing, or notarization.
- Build frontend/bindings once, then cross-compile with `CGO_ENABLED=0` and
  `-tags purego,production`.
- Artifacts: plain Linux binary in `tar.gz`, plain Windows `.exe` in `zip`,
  `checksums.txt`. No installers.
- Run unit, E2E, fuzz smoke, lint, race, and govulncheck before packaging.
- The GOST forwarder is an E2E fixture, not a server deliverable.
- Windows Authenticode signing is not available for the first release. Ship
  unsigned Windows binaries and document the expected SmartScreen warning.
- Pin GitHub Actions and tool versions. Do not put secrets in PR workflows.

## Do not

- Do not add macOS release support.
- Do not add auto-start/start-at-login.
- Do not add installers or packaging formats; ship plain binaries.
- Do not add client-chosen tunnel targets or an alternative application
  protocol.
- Do not put the config JSON or KCP key in DNS TXT.
- Do not allow a redirect without revalidating its destination.
- Do not use resolve-then-dial hostname checks.
- Do not log keys, config bodies, or Minecraft packet payloads.
- Do not use `http.DefaultClient` or environment proxies for config fetches.
- Do not use PROXY v1.
- Do not import the `gost` CLI module.
- Do not fork `go-gost/x` for KCP lifecycle; use the tracked-socket wrapper and
  upstream a cleanup PR separately.
