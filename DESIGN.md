# mc-gost Design

Status: proposed v1 design (revised for headless, macOS, and the mod launcher)
Date: 2026-12-14; revised 2026-12-26
Targets: Linux, Windows, and macOS on amd64/arm64
Variants: desktop (Wails UI) and headless (pure Go CLI)
UI: Wails v3.2.0, desktop variant only
Mod launcher: one universal Fabric/NeoForge JAR
Transport: GOST `forward` over KCP
Proxy protocol: HAProxy PROXY v2 (external upstream contract)

---

## 1. Summary

mc-gost is a client for Minecraft Java Edition that lets a client connect to a
subdomain whose DNS A record points at `127.0.0.1`. The client listens on
`127.0.0.1:25565`, reads the Minecraft handshake to discover the requested
hostname, resolves a DNS TXT pointer, downloads a small JSON config over HTTPS,
validates and merges it, and forwards the raw TCP stream through a GOST KCP
tunnel to a server-side GOST forwarder. The server sends PROXY protocol v2 to a
fixed Minecraft upstream.

The client is built in two variants from the same Go core:

- **Desktop:** the existing Wails application with status, logs, settings, and
  overrides edited in the UI.
- **Headless:** a pure Go command-line process with **no Wails, no embedded
  frontend, no HTTP control server, and no settings file**. It logs to stderr
  and reads configuration from flags. When launched by the mod, the mod passes
  configuration from `config/mc-gost.properties`.

A single version-agnostic Fabric/NeoForge mod can download the checksum-pinned
release binary for the current OS/architecture, start it, and tie its lifetime
to the Minecraft JVM. The design is deliberately narrow:

- One local listener.
- One fixed server-side target.
- One transport: GOST `forward` over KCP.
- One config source: HTTPS JSON pointed to by DNS TXT.
- No client-selected tunnel target, no general proxy, no alternative tunnel
  application protocol.

---

## 2. Goals and non-goals

### Goals

- Zero client configuration beyond connecting to the published subdomain.
- Keep the desktop app running in the background while its window is
  minimized. No auto-start and no tray icon; the user launches it.
- Support Linux, Windows, and macOS on amd64 and arm64.
- Ship two variants from one Go core:
  - desktop: one plain executable with embedded frontend assets;
  - headless: one plain CLI executable with no Wails, frontend assets, HTTP
    control server, or settings file.
- Ship one universal Fabric/NeoForge mod JAR that downloads and verifies the
  matching headless release binary. The mod launches only the headless variant;
  desktop is downloaded and run manually.
- Ship no installers, archives, or `.app` bundles. Linux desktop uses GTK4
  only; Linux headless has no GUI runtime dependencies.
- Parse Minecraft Java handshakes without requiring a Minecraft client in CI.
- Support modern and modded handshakes, including Minecraft 26.4 changes.
- Apply only safe user overrides to KCP tuning. Desktop edits them in the UI;
  headless reads them from flags supplied from the mod config.
- Enforce server-authoritative transport parameters.
- Bound every network, memory, and CPU resource.
- Reject SSRF, DNS rebinding, cross-domain config fetches, and malformed
  redirects.
- Provide useful status and logs without leaking secrets.
- Show a synthetic "connecting" status response on the first server-list ping.
- Detect DNS resolver/router rebinding protection at startup. Desktop shows a
  dismissable warning; headless logs the warning.
- Build all release artifacts from one Ubuntu GitHub Actions runner.

### Non-goals for v1

- Any client-selected tunnel target or alternative tunnel application protocol.
- Server-side deployment, the GOST forwarder, and the Minecraft upstream. This
  repository delivers the client, the mod launcher, and a self-contained E2E
  fixture only.
- A headless web UI, browser control panel, or local HTTP API.
- Storing headless configuration in `settings.json`. Headless has no persistent
  settings; the mod config is the source of truth when the mod launches it.
- Launching or configuring the desktop binary from the mod. Desktop is a
  separate manual download with its own UI and `settings.json`.
- Auto-update of the mod JAR or of downloaded binaries. Updating means
  installing a new mod JAR or release binary.
- Windows Authenticode signing and Apple signing/notarization.
- Installers (MSI/NSIS, `.deb`, `.rpm`, AppImage, WebView2 bootstrapper),
  archive bundles, or `.app` bundles.
- Auto-start/start-at-login.
- Bedrock Edition or gameplay features that depend on Minecraft APIs.
- Per-user authentication or multi-tenant access control.
- A general-purpose SOCKS/HTTP proxy.
- Multi-server profiles.
- Telemetry.
- IPv6 game-host support; v1 documents A-only, `127.0.0.1`.
- SRV-based game-host routing; v1 parses SRV-era handshakes but documents
  "no SRV" for reliable setup.
- Full Minecraft login/encryption handling; the proxy is transparent after the
  handshake.

---

## 3. End-user flow

### Desktop binary

1. Download and launch the mc-gost desktop executable. There is no installer.
2. The app binds `127.0.0.1:25565` and shows "Waiting for Minecraft".
3. The window may be minimized; the app keeps running while minimized. Closing
   the window quits the app. There is no auto-start; the user launches it each
   session.
4. In Minecraft, connect to `mc.example.com` (A record `127.0.0.1`).
5. On first connection, the app performs TXT and HTTPS discovery, establishes a
   KCP tunnel, and forwards the connection.
6. If the first packet is a status ping and discovery is still running, the app
   answers with a synthetic "mc-gost: connecting..." status response.
7. The UI shows the connected hostname, tunnel endpoint, active connection
   count, and recent log entries.
8. Status pings are throttled; login and transfer connections are not.

If the app is not running or its window is closed, Minecraft shows "Connection
refused". Minimize the window to keep the proxy running. Auto-start and tray
icons are not part of the product.

### Mod launcher and headless binary

1. Install one universal mod JAR with Fabric or NeoForge (client, Minecraft
   1.20.5 or newer). Start Minecraft. On first launch the mod creates
   `config/mc-gost.properties` with `enabled=true` and the default `headless.*`
   keys.
2. In the background, the mod detects OS and architecture, downloads the
   matching headless binary from the pinned GitHub release, verifies its
   SHA-256 checksum against values embedded in the JAR, installs it in the
   user's cache directory, and starts it with `--watch-stdin` and the headless
   settings from the mod config.
3. The headless process binds `127.0.0.1:25565`, writes logs to stderr (which
   the mod forwards to SLF4J/Minecraft's log), and serves Minecraft exactly
   like the desktop app. There is no window and no browser UI.
4. Changing KCP overrides or the listen port means editing
   `config/mc-gost.properties` and restarting Minecraft. Blank override
   properties use the server's values.
5. When Minecraft exits, the mod closes the child's stdin and waits for a clean
   exit. If the JVM is killed, the pipe closes and the headless process exits.
   The mod never launches the desktop variant; desktop users download and run
   that binary separately and configure it in its own UI.

If the binary is missing and cannot be downloaded or verified, the log states
why and the mod does nothing else. If port 25565 is already in use, the
headless process logs a clear error and exits; Minecraft shows "Connection
refused".

---

## 4. Architecture

```text
Minecraft client
   │  mc.example.com:25565, A = 127.0.0.1
   ▼
┌──────────────────────────────────────────────────────────────┐
│ mc-gost client: desktop (Wails) or headless (pure Go CLI)    │
│                                                              │
│ 127.0.0.1:25565 listener                                     │
│   → connection limits + handshake deadline                   │
│   → bounded handshake parser + raw replay buffer             │
│   → hostname normalization                                   │
│   → status-ping token bucket                                 │
│   → TXT + HTTPS config cache/singleflight                    │
│   → strict config validation + override merge                │
│   → KCP tunnel cache (GOST KCP dialer + forward connector)   │
│   → raw bidirectional pipe                                   │
│                                                              │
│ desktop: Wails UI: status, log, overrides, doctor, settings  │
│ headless: flags, stderr logs, stdin-EOF shutdown; no Wails   │
└──────────────────────────────────────────────────────────────┘
                          ▲
                          │ downloads, verifies, starts, stops
┌─────────────────────────┴────────────────────────────────────┐
│ Universal Fabric/NeoForge mod JAR (client)                   │
│  fabric.mod.json + META-INF/neoforge.mods.toml               │
│  config/mc-gost.properties: enabled, headless.*               │
│  Java HttpClient download + built-in SHA-256 manifest        │
└──────────────────────────────────────────────────────────────┘
   │ KCP / UDP, server-authoritative parameters
   ▼
┌──────────────────────────────────────────────────────────────┐
│ External server contract (not shipped)                       │
│ static HTTPS config host + DNS TXT/A records                 │
│ GOST v3.3.3: forward handler on kcp listener                 │
│   → PROXY protocol v2                                        │
│   → Minecraft upstream (operator responsibility)             │
└──────────────────────────────────────────────────────────────┘
```

### Components

```text
cmd/mc-gost/              common entry and doctor; desktop and headless entry files
internal/app/             desktop lifecycle and settings wiring
internal/proxy/           listener, accept loop, handshake replay, pipe
internal/mcproto/         bounded handshake parser and fixtures
internal/discovery/       DNS TXT, HTTPS config client, redirect policy
internal/config/          schema, merge, bounds, redaction, CLI override parsing
internal/gosttunnel/      KCP metadata, dialer, sessions, reconnect
internal/security/        domain, URL, IP, public-suffix, DNS filter diagnostic
internal/logging/         bounded ring, rotating file, stderr writer, redaction
internal/settings/        desktop persisted overrides and UI settings
internal/ui/              Wails service bindings (desktop only)
frontend/                 desktop status, log, settings
mod/                      universal Fabric/NeoForge launcher, config, downloader
e2e/                      self-contained integration tests
e2e/gostserver/           GOST forward+KCP fixture for client tests
```

Core packages must not import Wails. `mc-gost doctor` and E2E tests use the core
without starting a window. The headless variant must not import `internal/ui`,
`internal/app`, or any Wails package, and must not link embedded frontend assets.

Build selection:

- Desktop: `-tags purego,production`, Wails UI included.
- Headless: `-tags headless`, Wails and frontend excluded.
- Both Windows variants use `-ldflags="-H windowsgui"` so launching from a
  `javaw.exe` Minecraft process does not create a console window; redirected
  pipes still carry logs.

---

## 5. Client connection flow

### 5.1 Listener

- Bind `127.0.0.1:25565` by default.
- Allow a configured port to resolve local conflicts.
- v1 is IPv4 loopback only; `::1` is a future option.
- Global semaphore: 256 active connections.
- Per-domain semaphore: 64 active connections.
- Accept loop backs off on temporary errors.
- If the listener cannot bind, desktop keeps the UI open and shows an
  actionable error with a "Change port" action. Headless logs a clear port
  conflict and exits nonzero without starting a listener. The mod does not
  retry in a loop.

### 5.2 Accept and read handshake

- Set a 5-second read deadline for the first packet.
- Read at most 4 KiB for the first frame.
- Buffer every byte read, including buffered read-ahead, for exact replay.
- Reject connections that do not start with a valid handshake or supported
  legacy ping.
- Clear the deadline after parsing.
- Recover panics per connection.

### 5.3 Parse and normalize

See section 6. The parser returns:

```go
type Handshake struct {
    ProtocolVersion int32
    RawHost         string
    RoutingHost     string
    Port            uint16
    NextState       int32
    Legacy          bool
}
```

`RawHost` is preserved for logging and diagnostics. `RoutingHost` is normalized
and validated. The raw packet bytes are forwarded unchanged.

### 5.4 Status-ping throttle

- Only `NextState == 1` (status) is throttled.
- Per-host token bucket: 1 token/second, burst 3.
- Global status limiter: 50/second.
- If denied, close immediately without DNS, HTTP, or tunnel work.
- Login (`2`) and transfer (`3`) bypass the status bucket but still obey global
  and per-domain connection limits.

### 5.5 First-ping status response

The first server-list ping can arrive before discovery and tunnel setup finish.
When a status handshake arrives and no usable tunnel is cached:

1. Start discovery asynchronously.
2. Read the status request packet (`0x00`).
3. Reply immediately with a synthetic status response:
   - packet `0x00`,
   - bounded JSON with version name `mc-gost`, the client's protocol version,
     players 0/0, and description "mc-gost: connecting...",
   - no favicon, no player sample, no server address.
4. If the client sends the ping packet (`0x01`), reply with a pong and close.
5. Keep the discovery promise alive so the next status ping uses the real
   tunnel.

Rules:

- Only status receives a synthetic response. Login and transfer are never
  answered synthetically.
- Apply the normal status-ping token bucket.
- Bound the JSON and packet size.
- If discovery finishes before the status request, forward normally instead.
- If discovery fails, close and log; do not send a misleading "online" response
  indefinitely.

### 5.6 Discovery

- Cache key: normalized hostname.
- Positive TTL: 60 seconds, aligned with DNS/config cache headers.
- Negative TTL: 15 seconds.
- Maximum cache entries: 256, LRU.
- Singleflight per hostname.
- Global lookup token bucket: 10/second.
- Prefetch the last successful desktop hostname on app start if available.
- Headless has no remembered host and performs no prefetch.
- First status ping is answered by the synthetic response in 5.5; discovery
  continues with a 4-5 second total budget.
- Prefetch only the last successful hostname; no persistent KCP key cache.

### 5.7 Tunnel and pipe

- Get or create a tunnel for the effective config.
- Tunnel cache: maximum 8 entries, 10-minute idle TTL, reference-counted.
- Dial deadline: 5 seconds for the KCP session; 10 seconds for the first stream.
- Replay the exact buffered handshake and any pre-read bytes.
- Pipe both directions with half-close support where available.
- On error, close both sides, update status/logs, and release the stream.
- No hard connection lifetime; rely on Minecraft/client close, TCP keepalive,
  and smux keepalive. Optional idle timeout can be added later.

---

## 6. Minecraft handshake compatibility

### 6.1 Frame and field limits

| Item | Limit |
|---|---|
| First frame | 4 KiB |
| VarInt | 5 bytes |
| Host string | 1024 bytes/characters |
| Legacy host | 255 UTF-16 code units |
| Protocol version | signed int32; negative and high-bit values accepted |
| Next state | 1, 2, 3; unknown non-negative values forwarded |

The parser rejects:

- negative or zero frame length,
- frame length above the cap,
- VarInts longer than 5 bytes,
- negative or oversized string lengths,
- invalid UTF-8,
- truncated payloads,
- empty host after normalization.

### 6.2 Normalization order

1. Split at the first NUL. Forge and Bungee data live after it.
2. Handle TCPShield forms:
   - Standard suffix: `host///ip:port///timestamp///signature`.
   - Tolerate a leading `///host` variant from older tools.
3. Split at the first `?` (Minecraft 26.4 properties).
4. If 26.4 `_o` is present, keep it only as a same-eTLD+1 TXT fallback.
5. Trim one trailing dot.
6. Lowercase.
7. IDNA `ToASCII`.
8. Validate:
   - 1-253 characters,
   - labels 1-63,
   - no empty labels, spaces, control characters, backslashes, percent escapes,
   - not an IP literal,
   - not `localhost`,
   - has a public-suffix eTLD+1.

### 6.3 Minecraft 26.4

Protocol 778 (26.4, released 2026-12-08) changed `minecraft:intention`:

- host may contain `?key=value&key2` properties,
- host limit is 1024,
- keys/values are percent-encoded,
- `id@host` becomes `host?_id=id`,
- with SRV, the resolved domain is primary and the typed original is `_o`,
- next state includes transfer (`3`),
- `allowed-connection-ids` makes `_id` meaningful.

Rules:

- Use the primary host (before `?`) for routing.
- Preserve the entire raw host, including properties, to the upstream.
- Never use `_id` or `_o` for authorization.
- Do not use `_o` as the sole routing key.
- If `_o` differs but shares the primary's eTLD+1, it may be tried as a TXT
  fallback; otherwise ignore it.
- Test 1024-char hosts and 1025-char rejection.

### 6.4 Forge, NeoForge, Fabric, Bungee, TCPShield

| Case | Marker/format | Routing treatment |
|---|---|---|
| Forge 1.7-1.12 | `\0FML\0` | split at NUL |
| Forge 1.13-1.17 | `\0FML2\0` | split at NUL |
| Forge 1.18-1.20.1 | `\0FML3\0` | split at NUL |
| LexForge 1.20.4+ | `\0FORGE` | split at NUL |
| NeoForge modern | none | no marker |
| Fabric | none | no marker |
| BungeeCord | `host\0ip\0uuid\0properties` | split at NUL |
| TCPShield | `host///ip:port///...` | cut at `///` |
| Legacy 1.6 ping | `0xFE 0x01 0xFA MC|PingHost...` | parse UTF-16BE host |

The raw bytes are always forwarded unchanged. The parser only extracts the
routing host.

### 6.5 SRV

SRV is the least reliable part of the DNS setup.

- 26.4 sends resolved primary + `_o`; pre-26.4 clients may send only the SRV
  target.
- Status pings and some versions have historically used the typed hostname
  rather than the SRV target.
- v1 documentation requires **no SRV** for game subdomains.
- If an operator insists on SRV:
  - target must have its own A record `127.0.0.1`,
  - port must match the app's listen port,
  - TXT must exist on both original and target names.
- The app never performs SRV resolution itself.

---

## 7. DNS TXT and HTTPS config discovery

### 7.1 TXT format

```text
gost=https://config.example.com/mc-gost/config.json;
```

Parsing:

- Concatenate character-strings within each TXT record.
- Do not require or emit parentheses.
- Split directives on `;`.
- Find exactly one `gost=` directive.
- Ignore unrelated records (SPF, site verification).
- Fail closed on a malformed `gost=` record or two conflicting `gost=` records.
- Maximum TXT payload: 4 KiB across at most 16 records.
- Reject semicolons inside the URL.

### 7.2 Config URL validation

- Scheme must be `https`.
- Port must be empty or 443.
- No userinfo, fragment, IP literal, control characters, or percent-escaped
  host.
- URL length <= 2048.
- Normalize hostname with IDNA and trailing-dot removal.
- Compare `publicsuffix.EffectiveTLDPlusOne(configHost)` with
  `EffectiveTLDPlusOne(handshakeHost)`.
  - The full PSL, including private suffixes, is required.
  - `foo.github.io` and `bar.github.io` must not match.
  - `foo.github.io` and `config.foo.github.io` may match.
- Resolve and filter addresses at dial time.
- Wildcard A is accepted for game hostnames. If a wildcard A also covers the
  config or tunnel hostname, the resulting loopback answer is rejected at dial
  time; tell the operator to use an explicit public record outside the
  wildcard.

### 7.3 Redirect policy

Redirects are allowed, but security is re-evaluated on every hop.

For every redirect:

- Resolve relative `Location` against the current URL.
- Require `https`.
- Require port 443 or empty.
- Reject userinfo, fragments, IP literals, and malformed hosts.
- Normalize the host (IDNA, lowercase, trailing dot).
- Require same eTLD+1 as the **original handshake hostname**.
- Reject if any resolved address is private/loopback/link-local/CGNAT/
  multicast/documentation/benchmarking/reserved.
- Keep the custom dialer active for the hop; the IP filter runs at dial time.
- Maximum 3 redirects.
- Total fetch budget <= 10 seconds.
- Redirect bodies are drained up to a small cap and closed.
- Cookies and environment proxies are disabled.
- 3xx responses without a usable `Location` fail closed.

A same-domain CDN hop is allowed. A redirect to another registrable domain,
HTTP, a private address, or a metadata endpoint is rejected.

### 7.4 HTTP client

- Custom `http.Client`, never `http.DefaultClient`.
- `CheckRedirect` performs the per-hop validation above.
- `Transport.Proxy = nil`.
- `DisableCompression = true`.
- `TLSClientConfig.MinVersion = tls.VersionTLS12`.
- TLS certificate verification enabled.
- Dial context resolves, filters, and dials public addresses only.
- `TLSHandshakeTimeout`: 3 seconds.
- `ResponseHeaderTimeout`: 4 seconds.
- Total request timeout: 10 seconds.
- `MaxResponseHeaderBytes`: 16 KiB.
- `Accept-Encoding: identity`.
- Response status must be 200.
- Body limited to 64 KiB.
- No HTTP auth, cookies, or client certificates.

### 7.5 Caching

- Positive config cache: 60 seconds.
- Negative cache: 15 seconds.
- Config cache keyed by the original normalized handshake hostname.
- Singleflight per hostname.
- Maximum 256 entries, LRU.
- Cache stores validated configs only; raw TXT/JSON bodies are not retained.
- KCP key stays in memory and is never written to disk or logs.

### 7.6 Startup DNS-filter diagnostic

Some DNS resolvers and routers enable DNS-rebinding protection that refuses to
return loopback addresses for public names. That would prevent a bridge
subdomain with `A 127.0.0.1` from resolving in Minecraft.

Known public names that currently resolve to `127.0.0.1`:

```text
localtest.me
*.localtest.me
lvh.me
*.lvh.me
127.0.0.1.nip.io
127-0-0-1.sslip.io
localhost.direct
```

Do not rely on `vcap.me`; it does not currently resolve to loopback.

Behavior:

- At startup, resolve one or more of these names with a 2-second timeout.
- Expected result: `127.0.0.1`.
- If the lookups are blocked, fail, or return a non-loopback address:
  - desktop shows a dismissable warning:
    "Your DNS resolver or router may block hostnames that resolve to 127.0.0.1.
    Minecraft may not resolve the bridge subdomain. A hosts-file entry can work
    around this."
  - headless logs the same warning text through its stderr logger.
- Continue normal startup regardless:
  - bind the listener,
  - fetch TXT/config when a client connects,
  - serve traffic.
- Dismissing the desktop warning has no other effect and is persisted in
  desktop settings. Headless does not persist or dismiss it and logs it on
  every process start if the check fails. There is no blocking mode, no
  listener disable, and no retry-only screen.
- If DNS is unavailable, produce the same desktop warning or headless log
  warning, or skip it; either way, continue.
- The diagnostic makes no HTTPS request and no config fetch.
- Also available in `mc-gost doctor`.
- At runtime, if the actual config/tunnel host resolves loopback/private,
  report an actionable per-connection error (desktop UI, or headless stderr
  log) that mentions wildcard A when relevant. That is the client's SSRF
  classifier, separate from this DNS-filter diagnostic.

Tests use a fake resolver for determinism. A blocked resolver must produce a
desktop warning and a headless log warning while the listener and config/tunnel
paths still work.

---

## 8. Config schema

### 8.1 Example

```json
{
  "version": 1,
  "host": "tunnel.example.com",
  "port": 8443,
  "crypt": "aes",
  "key": "shared-kcp-key",
  "datashard": 10,
  "parityshard": 3,
  "nocomp": false,
  "smuxver": 1,
  "mode": "fast",
  "mtu": 1350,
  "sndwnd": 1024,
  "rcvwnd": 1024,
  "nodelay": 0,
  "interval": 30,
  "resend": 2,
  "nc": 1,
  "acknodelay": false,
  "dscp": 0
}
```

`host` and `port` are the KCP tunnel endpoint. There is no target field; the
server target is fixed in the server's GOST config.

### 8.2 Authoritative fields

The user cannot override:

```text
version, host, port, crypt, key, datashard, parityshard,
nocomp, smuxver, mode
```

### 8.3 User-overridable fields

```text
mtu, sndwnd, rcvwnd, nodelay, interval, resend, nc,
acknodelay, dscp
```

Precedence:

1. Built-in safe defaults.
2. Server `mode` preset expanded to effective values.
3. Server explicit tuning values.
4. User overrides:
   - desktop: UI controls, persisted in desktop `settings.json`;
   - headless: `--overrides <json>` supplied from `headless.*` properties in
     the mod config, or passed directly on the command line for standalone use.
5. Validation/clamping.

### 8.4 Bounds

| Field | Rule |
|---|---|
| `version` | must be 1 |
| `host` | valid DNS name or public IP; <=253 |
| `port` | 1-65535 |
| `crypt` | allowlist; reject unknown; `none` rejected by default |
| `key` | 8-256 bytes; no empty value |
| `datashard`/`parityshard` | both 0 or both 1-128; sum <=256 |
| `nocomp` | boolean |
| `smuxver` | 1 or 2 |
| `mode` | normal, fast, fast2, fast3, or empty |
| `mtu` | 576-1500; warn below 1280 |
| `sndwnd`/`rcvwnd` | 64-2048 |
| `nodelay` | 0 or 1 |
| `interval` | 10-100 ms |
| `resend` | 0-2 |
| `nc` | 0 or 1 |
| `acknodelay` | boolean |
| `dscp` | 0-63 |

Strict JSON:

- `DisallowUnknownFields`
- no trailing tokens
- integer-only numeric fields
- maximum body 64 KiB
- missing required fields fail closed

### 8.5 KCP metadata layering

GOST's KCP metadata parser loads `kcp.config`, then unconditionally assigns flat
`kcp.*` keys. Absent flat keys overwrite nested values with zero values. This can
zero the key, crypt, keepalive, MTU, windows, and interval.

The client must build one flat metadata map containing both layers with agreeing
values:

```go
md := map[string]any{
    "kcp.config": map[string]any{
        // full KCP config including FEC, timing, DSCP, sockbuf
    },
    "kcp.key":       key,
    "kcp.crypt":     crypt,
    "kcp.mode":      "", // presets computed explicitly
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
`sockbuf` are read from `kcp.config`.

`kcp.keepalive` is always explicit. `kcp.mode` is empty on the client after
computing presets, so `Config.Init()` cannot overwrite user overrides. The
server may use `mode: fast` with matching effective values.

E2E must prove:

- a wrong key fails,
- keepalive is active,
- FEC/compression/smux settings are actually applied,
- user tuning reaches the KCP socket.

---

## 9. GOST transport

### 9.1 Client

Use `github.com/go-gost/x v0.34.6` and `github.com/go-gost/core v0.6.1`.

Construction:

```text
kcp.NewDialer(...)
  + metadata map (nested + flat)
  + forward.NewConnector(...)
  + custom base UDP dialer via dialer.NetDialerDialOption
  + kcpDialer.Dial(ctx, tunnelAddr)
  + forwardConnector.Connect(ctx, conn, "tcp", "")
```

Do not import `github.com/go-gost/gost`; it is a CLI module and not importable
at v3.3.3.

Do not use the GOST config loader.

### 9.2 Session lifecycle

The built-in KCP dialer:

- keeps smux sessions in a private map keyed by endpoint,
- deletes and recreates a session when `smux.Session.IsClosed()` is true,
- has no `Close()`,
- panics if no base dialer is provided.

`IsClosed()` is not enough. A mobile hotspot change, NAT timeout, or UDP
blackhole can leave a session half-dead while `IsClosed()` still reports false.
A new login can then reuse a session that will never carry data, while the
existing status/idle stream keeps the entry referenced.

Use a tracked entry with generation and health state:

```text
tunnelEntry:
  configKey
  generation
  kcpDialer
  trackedBaseUDPDialer
  health: healthy | tainted | dead
  refCount
  lastUsed
```

Rules:

- one KCP dialer and one base UDP socket set per generation;
- new connections only use a `healthy` entry;
- on `IsClosed`, dial failure, stream-open failure, write error, or read
  timeout, atomically mark the entry `tainted`;
- tainted entries are excluded from new dials immediately;
- create a new generation (new UDP socket + new KCP dialer) without waiting for
  the old streams to drain;
- retry a failed dial once with the fresh generation;
- old streams continue until they error or close; when `refCount` reaches zero,
  close the old base sockets;
- keep at most one healthy entry and one draining tainted entry per config;
- global cache limit: 8 entries; evict zero-ref tainted/expired entries first;
- ordered shutdown: listener -> accept stop -> drain with timeout -> close all
  base sockets.

This fixes the dead-session case: an open status ping or idle stream cannot pin
a dead generation and block the next login.

Do not fork or replace `go-gost/x`. A `Close()` PR upstream is a follow-up.

### 9.3 Server

GOST v3.3.3, `forward` handler over `kcp` listener, fixed `forwarder.nodes`
target, `handler.metadata.proxyProtocol: 2`.

The server never accepts a client-selected target.

### 9.4 PROXY protocol

- v2 only.
- v1 can silently omit the header when KCP yields UDP addresses; never use it.
- Header source is the KCP peer address.
- Upstream PROXY v2 acceptance and firewall configuration are the operator's
  responsibility; this repository only defines the wire contract.
- E2E asserts the v2 signature, source IP/port, and following handshake bytes.

---

## 10. External server contract (not shipped)

The GOST forwarder, DNS/config hosting, and Minecraft upstream are operated
outside this repository. This section defines the contract the client expects
and the minimal fixture used by E2E tests.

### 10.1 DNS

```text
*.mc.example.com.     60 IN A    127.0.0.1
mc.example.com.       60 IN TXT  "gost=https://config.example.com/mc-gost/config.json;"
config.example.com.   60 IN A    203.0.113.10   ; real public IP required
```

Rules:

- Wildcard A for game names is accepted, for example `*.mc.example.com`.
- Game name: A only, no AAAA, no SRV.
- Config host: public A/AAAA, valid TLS certificate.
- Config host must not resolve to loopback. Keep it outside any wildcard A
  record or give it an explicit public record.
- Some ISPs block loopback A answers; document the hosts-file fallback.
- Use a short TTL (60 seconds) so key rotation and config changes propagate.
- TXT is per hostname; wildcard TXT is optional and provider-dependent.

### 10.2 Static config host

- Serve JSON with `application/json`, `Cache-Control: max-age=60`.
- Configure HTTPS with a valid certificate.
- No authentication or cookies.
- The KCP key is public; do not treat the config as secret.
- Optionally add `X-Robots-Tag: noindex`, but do not rely on obscurity.
- Operator responsibility; not a deliverable of this repository.

### 10.3 GOST forwarder fixture (E2E contract)

```yaml
services:
  - name: mc-tunnel
    addr: ":8443"
    handler:
      type: forward
      metadata:
        proxyProtocol: 2
    listener:
      type: kcp
      metadata:
        kcp.config:
          key: "REPLACE_WITH_RANDOM_KEY"
          crypt: aes
          mode: fast
          mtu: 1350
          sndwnd: 1024
          rcvwnd: 1024
          datashard: 10
          parityshard: 3
          dscp: 0
          nocomp: false
          nodelay: 0
          interval: 30
          resend: 2
          nc: 1
          acknodelay: false
          smuxver: 1
          sockbuf: 1048576
          smuxbuf: 1048576
          streambuf: 524288
          keepalive: 10
        kcp.key: "REPLACE_WITH_RANDOM_KEY"
        kcp.crypt: aes
        kcp.mode: fast
        kcp.keepalive: 10
        kcp.interval: 30
        kcp.mtu: 1350
        kcp.rcvwnd: 1024
        kcp.sndwnd: 1024
        kcp.smuxver: 1
        kcp.smuxbuf: 1048576
        kcp.streambuf: 524288
        kcp.nocomp: false
    forwarder:
      nodes:
        - name: minecraft
          addr: 127.0.0.1:25565
    climiter: mc-conn
    rlimiter: mc-rate

climiters:
  - name: mc-conn
    limits:
      - "$ 1000"
      - "$$ 20"

rlimiters:
  - name: mc-rate
    limits:
      - "$ 200"
      - "$$ 5"
```

Notes:

- `proxyProtocol: 2` is on the handler, not the listener.
- The listener must not be service-level PROXY-enabled; that option controls
  receiving headers, not sending them.
- The forwarder node is the only target.
- Both KCP metadata layers are present with matching values.
- Limiters are starters for the operator; tuning is out of scope here.
- This fixture is used by E2E tests. Production deployment and hardening are
  operator responsibilities.

### 10.4 Upstream (out of scope)

The Minecraft upstream and its PROXY v2 configuration are external. The client
contract is only:

- the GOST forwarder must send PROXY v2 before the Minecraft bytes,
- the upstream must accept the header or be configured with PROXY disabled by
  the operator.

No upstream deployment, upstream configuration, or server automation is a
deliverable of this repository.

### 10.5 Doctor

`mc-gost doctor <domain>`:

- normalize and validate the hostname,
- check A/AAAA (warn if not loopback),
- fetch and parse TXT,
- fetch and validate the config, including redirects,
- resolve the tunnel endpoint and check it is public,
- optionally open a KCP stream and close it,
- print redacted results and exit non-zero on failure.

The doctor is client-side only. Server-side DNS/GOST/upstream checks are the
operator's responsibility.

---

## 11. Security model

### 11.1 Trust anchors

- The user chooses the hostname; DNS determines where the client connects.
- The app trusts a config only if it is served over HTTPS from the same
  registrable domain as the game hostname.
- TXT is an unauthenticated pointer; it cannot inject the config body or key.
- TLS certificate verification is mandatory.

### 11.2 What the KCP key means

- The key is public because the config is public.
- KCP `crypt` is obfuscation, not authenticated encryption.
- The key does not prevent unauthorized use.
- Fixed server target + server limits + operator controls are the security
  boundary.

### 11.3 SSRF

- Config fetch:
  - HTTPS/443 only,
  - same eTLD+1 on every redirect hop,
  - no userinfo/fragments/IP literals,
  - dial-time public IP filtering,
  - no environment proxy,
  - no redirects to private resources.
- Tunnel endpoint:
  - public IP only,
  - dial-time filtering,
  - self-connect detection,
  - no loopback/private/LAN default.
- Wildcard A:
  - accepted for game hostnames,
  - config/tunnel hosts under the wildcard that resolve to loopback are
    rejected with an explanatory error.
- Startup DNS-filter diagnostic:
  - resolves public loopback names through the system resolver,
  - desktop warns dismissably; headless logs a warning if they are blocked or
    non-loopback,
  - does not change the listener, config fetch, or tunnel state.
  - Separate from the public-IP classifier, which rejects loopback endpoints
    at dial time.
- Upstream target:
  - fixed by the external forwarder; never client-controlled.

### 11.4 DDoS and abuse

- Desktop listener is loopback-only; any local process can still connect.
- Global/per-domain connection caps.
- Status-ping token bucket.
- Discovery singleflight and caching.
- Bounded logs and caches.
- Server GOST connection/rate limiters.
- Firewall UDP rate limiting and conntrack.
- KCP UDP exposure is inherently DDoS-able; document it.
- Monitor bandwidth and session counts.
- Synthetic status responses are throttled and bounded; they never answer
  login/transfer.

### 11.5 Privacy

- The tunnel operator can see and modify game traffic.
- Real client IPs are forwarded via PROXY v2 by design.
- No telemetry.
- Logs are local; keys and payloads are not logged.

### 11.6 Logging and interfaces

- Redact keys, config bodies, and sensitive URL components.
- Render untrusted hostnames/log text as text, not HTML.
- Desktop CSP and local-only assets. There is no headless HTTP interface.
- Desktop has no generic URL-fetch or command-execution bindings.
- Desktop settings files are 0600 and written atomically.
- Headless logs to stderr only; there is no log ring or log file. When launched
  by the mod, stderr is forwarded to SLF4J. Minecraft packet payloads are never
  logged.
- Headless does not read or write `settings.json`. Its listen port and
  overrides come only from validated command-line flags supplied by the mod or
  by the user.
- Override inputs cannot change server-authoritative fields; they are parsed
  strictly, clamped, and merged by the existing config code.

### 11.7 Bounds

| Resource | Limit |
|---|---|
| First frame | 4 KiB |
| Host string | 1024 |
| Legacy host | 255 UTF-16 units |
| TXT payload | 4 KiB / 16 records |
| Config body | 64 KiB |
| Config URL | 2048 |
| Redirects | 3 |
| Config fetch budget | 10 s |
| DNS lookup | 2 s |
| HTTP header timeout | 4 s |
| Handshake timeout | 5 s |
| KCP dial | 5-10 s |
| Active connections | 256 |
| Per-domain connections | 64 |
| Status pings | 1/s burst 3 per domain; 50/s global |
| Synthetic status JSON | 4 KiB |
| Startup DNS-filter diagnostic | 2 s, warning only |
| Headless stats log interval | 60 s |
| Config cache | 256 entries, 60 s |
| Negative cache | 15 s |
| Tunnel cache | 8 entries, 10 min idle |
| Log ring | 2000 entries x 4 KiB (desktop) |
| KCP key | 256 bytes |
| Headless override argument | 4 KiB |
| Mod config file | 64 KiB |
| Mod manifest | 16 KiB |
| Downloaded binary | 64 MiB; 10 s connect, 2 min total |
| Child shutdown wait | 5 s, then forced termination |

### 11.8 Mod launcher and downloader

- One universal JAR contains both `fabric.mod.json` and
  `META-INF/neoforge.mods.toml`; Fabric and NeoForge each ignore the other
  loader's metadata. The shared core uses no Minecraft classes.
- Entrypoints and the background worker catch `Throwable`, log with SLF4J, and
  never throw into the loader or crash Minecraft. Failed downloads, checksum
  mismatches, unsupported platforms, invalid config, port conflicts, and child
  crashes all disable the launch for that session with a clear log message.
- A build-generated `mc-gost-manifest.properties` inside the JAR records the
  release tag, pinned GitHub release URL base, and SHA-256 for the six headless
  `<os>.<arch>` binaries. The manifest is read-only build output; the mod never
  accepts download URLs from user config.
- The downloader uses HTTPS with normal certificate verification and no HTTP
  downgrade, enforces timeouts and the size cap, verifies SHA-256 in a single
  streaming pass, writes a temporary file, and only then installs it. POSIX
  binaries get owner-execute permission. No unverified file is executed.
- During a binary download, the mod logs progress every 10 seconds or every 10%
  of the declared Content-Length, whichever comes first. When the total size is
  unknown, it logs downloaded bytes every 10 seconds.
- The cache lives under the OS user cache directory, keyed by release tag and
  checksum so an upgrade does not overwrite a running executable. A
  `FileChannel` lock serializes downloads across concurrent launches.
- The mod reads `config/mc-gost.properties`, auto-creating defaults if missing:
  `enabled=true`, `headless.listenPort=25565`, and blank KCP override keys.
  Only explicit values are serialized into the headless `--overrides` JSON.
  Invalid syntax or an invalid listen port logs an error and does not launch.
  Out-of-range tuning values are clamped by the Go binary. Changes require
  restarting Minecraft.
- `enabled=false` does nothing. The mod only launches the headless binary; it
  never downloads or launches desktop.
- The mod runs startup/download off the game thread on a daemon thread. It
  keeps the child's stdin pipe open, starts the binary with `--watch-stdin`,
  merges stdout/stderr into SLF4J, and never starts a second copy after an
  unexpected exit. The JVM shutdown hook closes the stdin pipe first, waits up
  to the bounded timeout for a clean exit, then calls `destroy()` /
  `destroyForcibly()`. If the JVM dies abruptly, the OS closes the pipe and the
  child exits through its stdin watcher.

### 11.9 Desktop-only developer mode

The desktop GUI has an opt-in, session-only developer mode for local
development. Headless has no flag or configuration for it.

- Off by default; never written to settings. Restarting restores protections.
- Enabled from the UI by entering a hard-coded password stored only in the
  desktop application package. The password is public and is not a security
  boundary; it only guards against accidental activation.
- While active, the following policy checks log a developer-mode warning and
  continue instead of blocking: config URL HTTPS/443/same-site/userinfo/
  fragment/IP-host rules, TLS certificate verification, non-public tunnel
  endpoint hosts and IP literals, and non-public resolved addresses during
  config or tunnel dialing.
- Structural validation remains fail-closed: malformed URLs or JSON, unknown
  config fields, invalid ranges, unsupported URL schemes, redirect limits,
  fetch/dial timeouts, size caps, KCP metadata requirements, and connection
  limits remain enforced.
- The UI shows a persistent warning banner while active. Disabling it or
  restarting clears discovery and tunnel caches so strict policy applies to
  subsequent work. In-flight connections may finish under the old policy.
- Violations are logged as `developer mode:` warnings and remain visible in the
  desktop log.

---

## 12. Interfaces

### 12.1 Desktop status

Keep it simple:

- State: Starting / Waiting / Connecting / Connected / Paused / Error.
- Listening address.
- Last hostname.
- Tunnel endpoint.
- Active connection count.
- Last error, redacted.
- Retry / pause / resume.
- A dismissable warning banner if the startup DNS-filter diagnostic detects
  resolver/router rebinding protection. Dismissing it changes nothing else.
- A first-ping "connecting" status is served by the proxy; the UI may show the
  same state.

### 12.2 Desktop log

- Connection attempts, protocol version/state, hostname.
- Discovery result, redirects, config validation errors.
- Tunnel dial/close, duration, bytes.
- GOST errors via an adapter.
- Levels, text filter, pause auto-scroll, copy, clear, open log folder.
- Bounded ring and rotating file.

### 12.3 Desktop advanced settings

- User overrides with min/max/default hints.
- Presets: Default, Lossy, Low-latency.
- Read-only server-authoritative values after discovery; key masked.
- Listen port.
- Start minimized (the app keeps running; no tray icon).
- Clear caches / retry.
- Doctor.

### 12.4 Desktop background behavior

- No tray icon.
- Minimize the window to keep the proxy running.
- Closing the window quits the app and closes the listener.
- Single instance; second launch focuses the window.
- No auto-start; the app must be launched by the user.
- Port conflict shows an actionable error and a port picker.

### 12.5 Desktop Wails specifics

- `SingleInstance` unique ID.
- No system tray.
- Default window-close behavior (close quits).
- `OnShutdown` closes the listener and tunnels.
- UI service methods validate all inputs; core enforces limits.
- No `--watch-stdin`; the mod launches only the headless binary.

### 12.6 Headless CLI

- No Wails, no webview, no frontend assets, no HTTP server, no token, no
  browser, and no settings file.
- Flags:
  - `--listen-port <1-65535>` (default 25565);
  - `--overrides <json object>` containing only the user-overridable keys from
    8.3 (default: no overrides);
  - `--watch-stdin` (exit when stdin reaches EOF or errors).
- Invalid flags, malformed override JSON, unknown override keys, and invalid
  ports fail before binding, log a clear error, and exit nonzero.
- Logs go to stderr with the existing redaction. There is no log ring or log
  file in this variant. Every 60 seconds it logs a one-line `stats:` snapshot
  with proxy connection counters, tunnel/session counters, and KCP counters;
  it includes no endpoints, keys, or payloads.
- Windows headless is built with `-H windowsgui` like desktop, so it never
  creates a console window under `javaw.exe`. Manual runs are supported only
  from cmd/PowerShell (redirect stdout/stderr to capture logs); there is no
  console-subsystem build, console attachment, or log-file fallback. The mod
  captures stdout/stderr through pipes.
- On `SIGINT`/`SIGTERM`, or stdin EOF/error with `--watch-stdin`, stop
  accepting, close active connections and tunnels, and exit 0. Startup and bind
  errors exit nonzero.
- `doctor` remains available in the headless binary.
- Standalone users set the same flags directly; when launched by the mod, the
  mod supplies them from `config/mc-gost.properties`.

### 12.7 Mod configuration

`config/mc-gost.properties`, created on first launch by the mod:

```properties
enabled=true

headless.listenPort=25565
headless.mtu=
headless.sndwnd=
headless.rcvwnd=
headless.nodelay=
headless.interval=
headless.resend=
headless.nc=
headless.acknodelay=
headless.dscp=
```

- `enabled` defaults to `true`. `enabled=false` disables download and launch.
- Blank override values mean "use the server value". Explicit numbers/booleans
  are passed in `--overrides`; the Go binary clamps ranges.
- These keys configure only the mod-launched headless process. Desktop is not
  launched by the mod and keeps its overrides and listen port in the desktop UI
  and `settings.json`.
- The file is read once at startup; changes take effect on the next Minecraft
  launch. There is no live reload and no UI for editing it.

---

## 13. Testing

### 13.1 Unit and golden tests

Protocol versions:

| Version | Protocol |
|---|---:|
| 1.7.10 | 5 |
| 1.8.9 | 47 |
| 1.12.2 | 340 |
| 1.16.5 | 754 |
| 1.18.2 | 758 |
| 1.19.2 | 760 |
| 1.20.1 | 763 |
| 1.21.5 | 770 |
| 26.4 | 778 |

Cases:

- 26.4 query properties, `_id`, `_o`, `id@host`, 1024 host, 1025 reject.
- Forge FML/FML2/FML3/FORGE, NeoForge, Fabric.
- Bungee forwarded host, TCPShield suffix/prefix.
- Legacy 1.6 ping.
- Malformed VarInts, negative/oversized lengths, truncation, invalid UTF-8,
  NUL injection, IP literals, trailing dots, IDN.
- Fuzz parsers with allocation and panic assertions.

Discovery:

- TXT single/multiple/malformed/conflicting records; no parentheses required.
- Same-domain redirect allowed.
- Cross-domain redirect rejected.
- HTTP downgrade rejected.
- Private/loopback redirect rejected.
- Redirect loop and >3 redirects rejected.
- Relative Location.
- DNS rebinding: first public, then private; dial-time filter must reject.
- Public loopback names (`localtest.me`, `lvh.me`, `127.0.0.1.nip.io`,
  `127-0-0-1.sslip.io`, `localhost.direct`) rejected as config/tunnel targets.
- Wildcard-A game host accepted; config/tunnel host under the wildcard that
  resolves to loopback rejected with a clear error.
- Startup DNS-filter diagnostic: blocked/failed loopback-name lookups produce
  a dismissable desktop warning and a headless log warning; listener, config,
  and tunnel work continue normally.
- eTLD+1 table including private suffixes.
- Oversized/slow/compressed responses.
- Unknown JSON fields and out-of-range values.
- Synthetic first-ping status response: framing, bounded JSON, pong, close, and
  no synthetic login/transfer response.
- Warning dismissal: dismissing the DNS-filter warning does not alter the
  listener, cache, or tunnel state.

Config:

- Authoritative fields cannot be overridden.
- Override clamping.
- `mode` preset + explicit values.
- Key redaction.
- KCP metadata layering.
- Headless CLI override JSON: absent vs explicit zero/false, unknown keys,
  wrong types, trailing data, oversized input, and clamping.
- Headless logging redaction through the stderr writer.

### 13.2 Headless and mod launcher

Headless:

- `go list -deps -tags headless ./cmd/mc-gost` contains no Wails/UI/frontend
  package, and the built binary's module list contains no Wails module.
- The headless binary ignores desktop `settings.json`; it neither reads nor
  creates it. It creates no log file or log ring.
- Invalid flags, malformed override JSON, unknown override keys, and invalid
  ports fail before the listener is bound.
- Listen-port conflict logs a clear error and exits nonzero.
- Periodic stats: every 60 seconds the headless runtime logs a single line
  containing proxy connection counters, tunnel/session counters, and KCP
  counters; logging stops cleanly on shutdown.
- Stdin watcher unit test: EOF and read error request shutdown; a context
  cancellation does not require further reads.
- Integration: start the built headless binary with a pipe on stdin, confirm
  the listener, close the pipe, assert exit 0, listener closed, and active
  connections closed. Repeat with `SIGTERM` and with an already-closed stdin.
- The built Linux headless binary has no GTK, WebKit, X11, or Wayland dynamic
  dependencies and no embedded frontend assets.

Mod launcher (plain JUnit, no Minecraft):

- `fabric.mod.json` and `neoforge.mods.toml` both target client only and require
  Minecraft 1.20.5 or newer; the JAR contains no bundled runtime dependencies.
- Build manifest contains the release tag, pinned HTTPS base URL, and exactly
  the six expected `<os>.<arch>` headless SHA-256 values.
- OS/arch mapping including amd64/x86_64, aarch64, Windows/macOS/Linux names,
  and unsupported platforms.
- Properties defaults and auto-creation; invalid listen port; blank values
  omitted; explicit zero/false preserved in `--overrides`.
- The mod never requests or accepts a desktop binary asset name.
- Installer: cache hit, missing download, lock serialization, temporary file,
  checksum match, checksum mismatch (never installed or executed), size cap,
  timeout, HTTP/downgrade rejection, POSIX execute bit, and progress logging
  every 10% or 10 seconds (whichever comes first), including unknown size.
- Fail-cleanly tests inject failures at each stage and assert no `Throwable`
  escapes the entrypoint/bootstrap or worker and no process is started.
- Supervisor test with a fake child: stdout/stderr lines forwarded, stdin stays
  open while running, shutdown closes stdin before destroy, and forced
  termination is a bounded fallback.

### 13.3 E2E, self-contained

No real Minecraft client required.

- Real DNS server (`miekg/dns`) on an ephemeral port, scripted TXT zones.
- Real HTTPS config server with a test CA; redirect scenarios.
- Real GOST v3.3.3 `forward+kcp` fixture in-process or as a helper process.
- Mock Minecraft upstream:
  - parses PROXY v2,
  - asserts source address,
  - reads the exact handshake bytes,
  - serves minimal status/login responses.
- Mock client sends raw handshake/status/login/legacy bytes.
- Cases:
  - status, login, transfer,
  - 26.4 properties/SRV/`_id`,
  - Forge markers preserved,
  - legacy ping,
  - PROXY v2 bytes,
  - wrong KCP key,
  - tunnel/upstream down,
  - redirect same-domain/cross-domain,
  - cache hit counts,
  - status throttle,
  - config rotation,
  - shutdown with active connections.

### 13.4 Reliability

- `go test -race` on core.
- Fuzz smoke in CI (30 s per target, anchored `-fuzz` patterns).
- Goroutine/heap leak checks under many aborted connections.
- Optional 24-hour soak with packet loss and source-port churn.
- NAT rebinding/session recreation test.
- Wrong-key and wrong-parameter failure tests.
- Dead-session generation test: hold a status/idle stream open, simulate a NAT
  drop/blackhole, then start a login. The login must create a fresh session
  immediately; the tainted entry must not be reused; the old stream must be
  allowed to drain and close.
- At most one healthy and one draining generation per config; bounded total
  entries; no socket/goroutine leaks after drain.

### 13.5 Real-client acceptance

Automated CI uses raw fixtures. Before release, manually test:

- Desktop and headless modes on each release OS/architecture.
- 1.8.9, 1.20.1, 1.21.5, 26.4.
- Direct and wildcard A records.
- Forge/NeoForge/Fabric handshake markers.
- External forwarder with PROXY v2 (operator-provided).
- No SRV; one SRV case documented as unsupported/variant.
- Fabric 1.20.5+ and NeoForge 1.20.5+ with the universal mod JAR on a current
  release: auto-created config, first-run download, checksum verification,
  cached second launch, offline failure, `enabled=false`, headless
  overrides/listen port, Minecraft quit cleanly stops the child, and a killed
  Minecraft JVM does not leave the headless child running.
- Desktop launched manually, with its UI and `settings.json`, independent of
  the mod.
- macOS Gatekeeper behavior for unsigned raw binaries when downloaded manually.

This is a release gate, not a CI dependency.

---

## 14. CI/CD

### 14.1 Targets and assets

Twelve raw executables:

- variants: `desktop`, `headless`;
- OS/arch: `linux/amd64`, `linux/arm64`, `windows/amd64`,
  `windows/arm64`, `darwin/amd64`, `darwin/arm64`.

Asset names are `mc-gost-<variant>-<os>-<arch>` with `.exe` on Windows.
Release assets also include:

- one universal mod JAR, `mc-gost-mod-<tag>.jar`;
- `checksums.txt` covering all 12 binaries and the mod JAR.

No archives, installers, or `.app` bundles.

### 14.2 Workflow

`ci.yml` on push/PR (and called by the release workflow):

1. Ubuntu 24.04 runner.
2. Setup Go 1.27.5, Node 26, JDK 21, and use the committed Gradle 9.9.4
   wrapper distribution; cache Go, npm, and Gradle User Home (including on
   failed jobs). Resolve Maven Central through Google's mirror with Central
   fallback and bounded retries.
3. `npm ci`, generate Wails bindings, `npm run build` once.
4. `go test ./internal/... ./e2e/...`; `go test -tags headless ./cmd/mc-gost`;
   Java mod unit tests.
5. `go test -race ./internal/...`; fuzz smoke.
6. `go vet`, `staticcheck`, and `govulncheck`, including the headless build.
7. Cross-compile all 12 raw binaries with `CGO_ENABLED=0`, `-trimpath`, and
   version ldflags:
   - desktop: `-tags purego,production`;
   - headless: `-tags headless`;
   - Windows: both add `-H windowsgui`.
8. Linux headless smoke: start the binary with an isolated config/home, assert
   it runs without GTK/WebKit/X11/Wayland libraries, has no Wails module or
   embedded frontend, serves the listener, exits 0 on stdin EOF, and releases
   the listener.
9. Build the mod JAR after the binaries: create the embedded manifest from the
   build version/tag, repository URL, and the six headless binary SHA-256
   values; run the mod JAR metadata/no-dependency checks; then create
   `checksums.txt` over all 12 binaries and the JAR.
10. Upload the 12 binaries, mod JAR, and `checksums.txt` as the release bundle
    (the mod JAR is built even on branch CI with the branch version; only tag
    builds are published).

`release.yml` on tag:

- Run the CI gate.
- Download the bundle, verify its exact file list and all checksums, and check
  the mod JAR contains both loader metadata files and the six headless manifest
  hashes.
- Publish the 12 raw binaries, mod JAR, and `checksums.txt`.
- No installers, archives, or macOS/Windows signing/notarization. Document the
  Windows SmartScreen and macOS Gatekeeper warnings.

### 14.3 Build notes

- Pin Wails CLI/framework exactly `v3.2.0` and the Gradle distribution
  (`9.9.4` via the committed `mod/gradlew` wrapper).
- The Wails CLI and frontend build apply to the desktop variant only.
- Desktop Wails purego is experimental; keep a cgo/Docker fallback plan for
  Linux if it breaks. Headless never imports Wails and is unaffected.
- `internal/ui` and embedded frontend assets are desktop-only. A headless build
  must fail the dependency check if a Wails or frontend package is linked.
- Linux desktop uses GTK4 + WebKitGTK 6.0 only. Do not add a GTK3 build target.
- Windows builds use `-H windowsgui`; `doctor` keeps its parent-console attach.
- macOS desktop binaries are unsigned and run as plain executables without an
  app bundle; the mod launches only the headless variant.

### 14.4 Runtime dependencies

- Linux desktop: GTK4, WebKitGTK 6.0 (Ubuntu 24.04+, Debian 13+, Fedora 40+).
  GTK3 is not supported.
- Linux headless: no GUI libraries; only the OS libc/runtime used by Go.
- Windows desktop: WebView2 runtime (preinstalled on Windows 10/11).
- Windows headless: no WebView2 or GUI runtime.
- macOS: headless uses no GUI framework; desktop uses the built-in WKWebView.
- Mod: Fabric Loader or NeoForge with Minecraft 1.20.5+ (Java 21+); SLF4J is
  provided by Minecraft/the loader. No bundled libraries.

---

## 15. Milestones

| Phase | Duration | Deliverable |
|---|---:|---|
| 0. Spikes | 2-3 days | Forward+KCP PROXY v2 E2E; all 12 cross-builds; desktop purego launch smoke on each OS; Fabric/NeoForge universal-JAR load smoke; 26.4 parser fixtures; redirect harness |
| 1. Headless core | 1-1.5 weeks | Listener, parser, discovery, config, KCP tunnel, limits, doctor |
| 2. E2E and security | 3-5 days | Real DNS/TLS/KCP/GOST/mock-MC tests, fuzz, SSRF/redirect suite |
| 3. Desktop UI | 1 week | Status, log, advanced, window state, single instance, port conflict |
| 4. Headless CLI and mod | 1 week | Pure-Go headless flags/stdin lifecycle, universal JAR config/downloader/supervisor, Java tests |
| 5. Hardening | 3-5 days | Race/leaks/soak, redaction, key rotation, DNS-filter diagnostic, docs |
| 6. CI/release | 2-3 days | 12 raw binaries + mod JAR + checksums, headless smoke, Windows/macOS smoke, release workflow |
| 7. Beta | 1 week | Real clients/servers, Fabric/NeoForge clients, Windows/Linux/macOS smoke, setup docs |

Realistic estimate: 6-7 weeks for one experienced developer.

---

## 16. Risks and mitigations

| Risk | Impact | Mitigation |
|---|---|---|
| Wails purego is experimental | Desktop build/runtime breakage | Pin v3.2.0; spike; keep cgo/Docker fallback; Linux launch smoke; headless has no Wails dependency |
| Linux GTK/WebKit runtime variance | Desktop fails to start | GTK4 baseline; document requirements; no GTK3 fallback; the mod launches headless only and needs none |
| KCP UDP blocked/throttled | “Server offline” on some networks | Document; transport interface for future TLS/WS fallback |
| KCP NAT rebinding | Active sessions drop | Tracked sockets; recreate session; log; soak test |
| KCP metadata layering | Zeroed key/keepalive/tuning | Nested + flat metadata; E2E assertions |
| Public KCP key | Open use of tunnel bandwidth | Fixed target; server limiters; firewall; operator controls |
| Status ping race | First list ping fails | Synthetic connecting response; cache/prefetch; singleflight |
| SRV/AAAA/DNS64 | Client bypasses or fails | A-only, no SRV; docs; doctor warnings; wildcard-A diagnostics |
| Upstream lacks PROXY v2 | No real IP or rejected connections | External contract; operator responsibility; fixture tests |
| DNS/TXT misconfiguration | Generic connection refused | Doctor command; startup DNS-filter warning; redacted diagnostics |
| Windows binaries unsigned | SmartScreen warning | Document; no Authenticode in v1 |
| macOS binaries unsigned/unbundled | Gatekeeper warning or no app identity | Headless default via mod; document manual approval; no `.app` in v1 |
| Mod download unavailable or tampered | No launch or compromised binary | Pinned HTTPS release URL + built-in SHA-256; fail closed; clear log; cache offline after first download |
| Mod loader/API drift after 1.20.5 | Entrypoint not found or fails | Tiny loader surface; metadata lower bound; fail-cleanly wrappers; real-client acceptance on Fabric and NeoForge |
| Mod crashes Minecraft | Game startup failure | Catch `Throwable` at entrypoint/worker/shutdown; background daemon; Java 21 metadata floor; tests |
| Orphaned headless process | Proxy keeps running after Minecraft | `--watch-stdin`; mod keeps pipe open; OS closes pipe on crash; shutdown closes pipe then bounded destroy |
| Confusion between mod config and desktop UI | Users expect one to control the other | Mod launches only headless; desktop is a separate manual download with its own UI/settings |
| Scope creep | Late/shallow release | Narrow variants; strict non-goals; shared core unchanged |

---

## 17. Decisions and open questions

Defaults chosen for v1:

- Variants: desktop (Wails UI) and headless (pure Go CLI, no Wails/HTTP UI).
- Mod: launches only the headless variant. Headless overrides/listen port live
  in `config/mc-gost.properties` and reach the binary as flags. Desktop is a
  separate manual download; its settings and overrides stay in the desktop
  UI/`settings.json`, and headless never reads or writes that file.
- Packaging: 12 raw executables, one universal mod JAR, `checksums.txt`; no
  archives, installers, or `.app` bundles.
- Linux UI stack: GTK4 + WebKitGTK 6.0 for desktop; none for headless.
- Windows signing and macOS signing/notarization: none; unsigned raw binaries,
  warnings documented. Desktop macOS is an unbundled purego executable.
- Background: desktop runs while minimized; closing the window quits; no tray
  icon; no auto-start. Mod-launched headless processes stop when stdin closes
  (Minecraft exit/crash). Desktop has no `--watch-stdin`.
- Game host: A-only, IPv4 loopback, no SRV; wildcard A accepted.
- TXT: no parentheses; `gost=https://...;`.
- Status pings: throttle + cache + synthetic "connecting" response for the
  first ping.
- Startup: DNS-filter diagnostic only; desktop shows a dismissable banner and
  headless logs a warning; normal startup continues.
- Upstream: external and out of scope; client contract is PROXY v2 from the
  GOST forwarder.
- Transport: KCP only; define an internal transport interface for a future
  TLS/WS fallback, but do not implement it in v1.
- No per-user auth; document public-key model.
- Mod: one universal JAR, Java 21, no Minecraft APIs, no runtime dependencies,
  checksum-pinned headless downloads from the GitHub release matching the JAR
  build. Desktop is not launched from the mod.
- Windows headless build: `-H windowsgui` only, same as desktop. Manual Windows
  headless runs are supported only from cmd/PowerShell; no console-subsystem
  build, console attachment, or log-file fallback.

Still worth confirming before implementation:

- Should the startup DNS-filter diagnostic be opt-out for privacy (it performs
  one external DNS lookup)?

---

## 18. Appendix: protocol and configuration references

- Minecraft Java 26.4 announcement: host properties, 1024-char host, SRV `_o`,
  `_id`, transfer state, login changes.
- Minecraft protocol history: VarInt, string, handshake, status, login.
- mc-router: reference behavior for Forge NUL markers, TCPShield, legacy ping,
  hostname normalization. Do not import its parser; implement bounded parsing.
- GOST v3: KCP transport, forward handler, PROXY protocol, limiters.
- `golang.org/x/net/publicsuffix`: full PSL including private suffixes.
- `golang.org/x/net/idna`: hostname normalization.
- HAProxy PROXY protocol v2: external server contract; upstream configuration
  is out of scope.
