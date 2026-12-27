# mc-gost Design

Status: v1 design (as built; audited 2026-12-27)
Date: 2026-12-14; audited 2026-12-27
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
`127.0.0.1:25565` by default, reads the Minecraft handshake to discover the requested hostname, resolves a DNS TXT pointer, downloads a small JSON config over HTTPS,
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
2. The app binds `127.0.0.1:25565` by default (or the configured port) and
   shows "Waiting for Minecraft".
3. The window may be minimized; the app keeps running while minimized. Closing
   the window quits the app. There is no auto-start; the user launches it each
   session.
4. In Minecraft, connect to `mc.example.com` (A record `127.0.0.1`).
5. On first connection (or the desktop startup prefetch of the last successful
   hostname), the app performs TXT and HTTPS discovery, establishes a KCP
   tunnel, and forwards the connection.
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
   `config/mc-gost.properties` with `enabled=true`, `missingBinary=ask`, and the
   default `headless.*` keys.
2. In the background, the mod detects OS and architecture and verifies the
   cached headless binary against the SHA-256 checksum embedded in the JAR.
   A valid cached binary starts immediately. If it is missing or unverified:
   - `missingBinary=ask` (default) logs a multi-line notice with the reason,
     target path, expected SHA-256, pinned GitHub download URL, and config
     instructions 5 times, 60 seconds apart, then skips launch for the session;
     it never downloads.
   - `missingBinary=allow` downloads the matching binary from the pinned GitHub
     release, verifies its SHA-256, installs it in the user's cache directory,
     and starts it.
   - `missingBinary=deny` skips launch without downloading or logging the
     detailed notice.
3. The headless process binds `127.0.0.1:25565`, writes logs to stderr (which
   the mod forwards to SLF4J/Minecraft's log), and serves Minecraft exactly
   like the desktop app. There is no window, browser UI, or Java Swing dialog.
4. Changing KCP overrides, the listen port, missing-binary handling, or the
   startup DNS check means editing `config/mc-gost.properties` and restarting
   Minecraft. Blank override properties use the server's values.
5. When Minecraft exits, the mod closes the child's stdin and waits for a clean
   exit. If the JVM is killed, the pipe closes and the headless process exits.
   The mod never launches the desktop variant; desktop users download and run
   that binary separately and configure it in its own UI.

If the binary is missing in `ask` or `deny` mode, the mod does nothing else for
that session. If an `allow` download fails or cannot be verified, the log states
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
│  config: enabled, missingBinary, headless.*                  │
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
cmd/proxyprotov2udp-to-tcp/ optional operator companion (PROXY v2 DGRAM→TCP shim; not a release artifact)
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
- Per-hostname semaphore: 64 active connections (keyed by normalized routing
  hostname, not by registrable domain).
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
- The same 5-second handshake deadline bounds the follow-up status request and
  synthetic ping writes/reads.
- Clear the deadline after parsing (and after the status exchange).
- Recover panics per connection.

### 5.3 Parse and normalize

See section 6. The parser returns:

```go
type Handshake struct {
    ProtocolVersion int32
    RawHost         string
    RoutingHost     string
    FallbackHost    string
    Port            uint16
    NextState       int32
    Legacy          bool
}
```

`RawHost` is preserved for diagnostics and must be escaped/sanitized before it
is logged. `RoutingHost` is normalized and validated. `FallbackHost` is the
normalized Minecraft 26.4 `_o` hostname when it is same-site with
`RoutingHost`, and is used only as a TXT lookup fallback. The raw packet bytes
are forwarded unchanged.

### 5.4 Status-ping throttle

- Only `NextState == 1` (status) is throttled.
- Per-hostname token bucket: 1 token/second, burst 3. At most 1024 host buckets
  are retained; the map clears when it reaches that bound.
- Global status limiter: 50/second, burst 50.
- If denied, close immediately without DNS, HTTP, or tunnel work.
- Login (`2`) and transfer (`3`) bypass the status bucket but still obey global
  and per-hostname connection limits.

### 5.5 First-ping status response

The first modern status ping can arrive before discovery and tunnel setup
finish. When a modern status handshake arrives and no usable tunnel is cached:

1. Start discovery asynchronously (unless an earlier discovery error is still
   cached as a negative result).
2. Read the status request packet (`0x00`) under the 5-second handshake
   deadline.
3. If discovery finished and a config is cached by then, forward the status
   request normally instead.
4. If discovery failed or the global lookup bucket cannot start it, close and
   log without sending a synthetic response.
5. Otherwise reply immediately with a synthetic status response:
   - packet `0x00`,
   - bounded JSON (4 KiB) with version name `mc-gost`, the client's protocol
     version, players 0/0, and description "mc-gost: connecting...",
   - no favicon, no player sample, no server address.
6. If the client sends the ping packet (`0x01`) within the 5-second deadline,
   reply with a pong and close.
7. Keep the discovery promise alive so the next status ping uses the real
   tunnel.

Rules:

- Only modern status receives a synthetic response. Login and transfer are
  never answered synthetically.
- Legacy 1.6 pings are never answered synthetically. If a config is cached,
  forward the legacy ping; otherwise start discovery and close so the next ping
  uses the tunnel.
- Apply the normal status-ping token bucket.
- Bound the JSON and packet size.
- If discovery finishes before the status request, forward normally instead.
- If discovery fails after the synthetic response was sent, the connection
  closes at the ping deadline or when the client closes; discovery errors are
  logged and cached negatively. Never keep a synthetic connection open
  indefinitely.

### 5.6 Discovery

- Cache key: normalized primary hostname.
- Positive TTL: fixed 60 seconds; client ignores DNS and HTTP `Cache-Control`
  headers.
- Negative TTL: fixed 15 seconds.
- Maximum cache entries: 256 total across positive and negative entries, LRU.
- Singleflight per hostname.
- Global lookup token bucket: 10/second, burst 5. Each TXT lookup (primary or
  `_o` fallback) consumes one token.
- TXT lookup order: query the primary host; if that lookup or parse yields no
  usable `gost=` directive and `_o` is a same-site normalized hostname, try
  `_o` as a second TXT lookup. The config URL is always validated against the
  primary hostname, never against `_o`.
- Prefetch the last successful desktop hostname from persisted desktop settings
  on app start if available; prefetch uses the same strict discovery policy.
- Headless has no remembered host and performs no prefetch.
- The first status ping is answered by the synthetic response in 5.5 without
  waiting for discovery. The fetch itself has a 10-second total budget (§7.4).
- Prefetch only the last successful hostname; no persistent KCP key cache.
- Changing desktop overrides invalidates positive/negative entries and detaches
  in-flight fetches so stale results are not cached.

### 5.7 Tunnel and pipe

- Get or create a tunnel for the effective config (§9.2).
- Tunnel cache: maximum 8 generations total, 10-minute idle TTL,
  reference-counted.
- Dial deadline: 5 seconds for the KCP session; 10 seconds for the first stream.
- Replay the exact buffered handshake and any pre-read bytes. Retries are not
  allowed after replay bytes have been written.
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
| Raw host field | 1024 UTF-8 bytes (including 26.4 properties and forwarding data) |
| Normalized routing hostname | 253 ASCII characters; labels 1-63 |
| Legacy host | 255 UTF-16 code units |
| Protocol version | signed int32; negative and high-bit values accepted |
| Next state | 1, 2, 3; unknown non-negative values forwarded; negative rejected |

The 1024-byte raw-host limit is a strict client bound (it includes all query
properties and forwarding suffixes). It is stricter than the protocol's
1024-character limit for multibyte text: a host within 1024 characters but
larger than 1024 UTF-8 bytes is rejected. A 1024-byte host still fits inside
the 4 KiB first-frame cap.

The parser rejects:

- negative or zero frame length,
- frame length above the cap,
- VarInts longer than 5 bytes,
- non-zero packet ID or extra bytes inside the handshake frame,
- negative or oversized string lengths,
- invalid UTF-8,
- negative next state,
- truncated payloads,
- empty host after normalization.

### 6.2 Normalization order

1. Split at the first NUL. Forge and Bungee data live after it.
2. Handle TCPShield forms:
   - Standard suffix: `host///ip:port///timestamp///signature`; cut at the first
     `///`.
   - Tolerate a leading `///host` variant from older tools: trim one leading
     `///` before cutting a suffix.
3. Split at the first `?` (Minecraft 26.4 properties). The primary host is
   everything before `?`; raw host properties are parsed only for `_o`.
4. Extract `_o` (the first `_o` property, percent-decoded once; malformed
   escapes or invalid values are ignored). Keep it only if it normalizes as a
   domain sharing the primary's eTLD+1, for use as a TXT fallback. Ignore all
   other property keys.
5. Tolerate the pre-26.4 `id@host` form by stripping everything through the
   last `@` from the primary host before normalization.
6. Trim one trailing dot.
7. Lowercase.
8. IDNA `Lookup` profile `ToASCII`.
9. Validate:
   - 1-253 ASCII characters,
   - labels 1-63, letters/digits/hyphen only, no leading or trailing hyphen,
   - no empty labels, spaces, control characters, backslashes, percent escapes,
     or other invalid characters,
   - not an IP literal or alternate numeric IPv4 form (`127.1`, `0x7f.0.0.1`),
   - not `localhost` or `*.localhost`,
   - has a public-suffix eTLD+1.

`RawHost` is never used for routing and is sanitized before logging.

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
- `_o` is tried as a TXT fallback only when the primary TXT lookup or parse
  yields no usable `gost=` directive. It must normalize as a domain sharing the
  primary's eTLD+1; otherwise ignore it. The config URL is always validated
  against the primary hostname.
- Tolerate the pre-26.4 `id@host` form by stripping the prefix through the last
  `@` before normalization; preserve the raw host upstream.
- Test 1024-byte hosts (including query properties and forwarding suffixes) and
  1025-byte rejection, plus multibyte hosts that are ≤1024 characters but
  >1024 UTF-8 bytes.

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
- The app never performs SRV resolution itself. E2E "SRV" cases exercise
  handshakes that carry a resolved primary host and `_o`, not client SRV
  lookups.

---

## 7. DNS TXT and HTTPS config discovery

### 7.1 TXT format

```text
gost=https://config.example.com/mc-gost/config.json;
```

Parsing:

- Concatenate character-strings within each TXT record. Zone-style quotes
  and outer parentheses are tolerated but not required or emitted.
- Split directives on `;` within each record, trimming whitespace; directive
  keys are case-sensitive.
- Find exactly one `gost=` directive across all records. Two `gost=` directives
  fail closed even when identical (treated as conflicting).
- Ignore unrelated directives/records (SPF, site verification); a `gost` with
  no value, an empty `gost=`, a malformed `gost=` record, or a bare directive
  after `gost=` fails closed.
- Maximum TXT payload: 4 KiB across at most 16 records; more than 16 records or
  more than 4 KiB total fails closed.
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
- Query strings are allowed within the URL length cap; error messages strip
  query strings and other sensitive URL components.
- Resolve every A/AAAA answer at dial time. If **any** resolved address is
  loopback/private/link-local/CGNAT/multicast/documentation/benchmarking/
  reserved (after unmapping IPv4-mapped IPv6), reject the whole host before
  dialing anything. Never partially dial a mixed answer set. Resolve once in
  the dialer and dial only the validated addresses; TLS SNI/certificate
  verification uses the URL hostname.
- Wildcard A is accepted for game hostnames. If a wildcard A also covers the
  config or tunnel hostname, the resulting loopback answer is rejected at dial
  time; tell the operator to use an explicit public record that overrides the
  wildcard or a name outside the wildcard.
- Normal mode applies the HTTPS/TLS rules above. Desktop-only developer mode
  relaxes them only as described in §11.9.

### 7.3 Redirect policy

Redirects are allowed, but security is re-evaluated on every hop.

For every redirect:

- Resolve relative `Location` against the current URL.
- Require `https`.
- Require port 443 or empty.
- Reject userinfo, fragments, IP literals, and malformed hosts.
- Normalize the host (IDNA, lowercase, trailing dot).
- Require same eTLD+1 as the **original handshake hostname**.
- Resolve every A/AAAA answer at dial time and reject the whole hop before
  dialing if any resolved address is non-public (same classifier and
  reject-any rule as §7.2).
- Keep the custom dialer active for the hop; the IP check runs at dial time.
- Maximum 3 redirects (a redirect loop fails by hitting this limit or earlier
  on validation).
- Total fetch budget <= 10 seconds.
- Redirect bodies are drained up to a small cap (8 KiB) and closed.
- Cookies and environment proxies are disabled.
- 3xx responses without a usable `Location` fail closed.

A same-domain CDN hop is allowed. A redirect to another registrable domain,
HTTP, a non-443 port, userinfo/fragment, an IP literal, a non-public address, or
a metadata endpoint is rejected (developer mode relaxes policy rules per
§11.9; redirect count and time/size bounds remain enforced).

### 7.4 HTTP client

- Custom `http.Client`, never `http.DefaultClient`.
- `CheckRedirect` performs the per-hop validation above.
- `Transport.Proxy = nil`.
- `DisableCompression = true`.
- `TLSClientConfig.MinVersion = tls.VersionTLS12`.
- TLS certificate verification enabled (normal mode; desktop developer mode
  disables verification with a warning per §11.9).
- Dial context resolves every address at dial time and dials only when all
  answers are public; mixed answers are rejected before dialing.
- `TLSHandshakeTimeout`: 3 seconds.
- `ResponseHeaderTimeout`: 4 seconds.
- Total request timeout/fetch budget: 10 seconds across TXT, redirects, TLS,
  headers, and body.
- `MaxResponseHeaderBytes`: 16 KiB.
- `Accept-Encoding: identity`.
- Response status must be 200.
- Body limited to 64 KiB.
- No HTTP auth, cookies, or client certificates.

### 7.5 Caching

- Positive config cache: fixed 60 seconds; response `Cache-Control` headers
  do not alter the TTL.
- Negative cache: fixed 15 seconds.
- Config cache keyed by the original normalized primary handshake hostname;
  an `_o` TXT fallback does not create a separate cache entry.
- Singleflight per hostname; config discovery cache is bounded 256 entries
  total across positive and negative entries, LRU.
- Cache stores validated configs and sanitized error messages only; raw
  TXT/JSON bodies are not retained.
- Changing desktop overrides clears discovery-cache entries and detaches
  in-flight fetches so pre-change results cannot be cached.
- KCP key stays in memory and is never written to disk or logs.

### 7.6 Startup DNS-filter diagnostic

Some DNS resolvers and routers enable DNS-rebinding protection that refuses to
return loopback addresses for public names. That would prevent a bridge
subdomain with `A 127.0.0.1` from resolving in Minecraft.

Known public names that currently resolve to `127.0.0.1`:

```text
localtest.me
lvh.me
127.0.0.1.nip.io
127-0-0-1.sslip.io
localhost.direct
```

Do not rely on `vcap.me`; it does not currently resolve to loopback. Probe
these five exact names (no wildcard lookups).

Behavior:

- At startup, unless opted out, resolve all five names concurrently under one
  shared 2-second timeout.
- Expected result: every probe returns only `127.0.0.1` (after unmapping
  IPv4-mapped IPv6; any AAAA or other answer fails the probe).
- If any lookup is blocked, fails, returns no addresses, or returns a
  non-loopback address:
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
  every process start if the check is enabled and fails. There is no blocking
  mode, no listener disable, and no retry-only screen.
- If DNS is unavailable, produce the same desktop warning or headless log
  warning (when the check is enabled) and continue.
- Privacy opt-out (skips the five startup probes entirely; no DNS queries and
  no warning):
  - desktop: persisted `dnsFilterCheck` setting, default `true`, UI checkbox;
    dismissal of the warning is a separate setting;
  - headless: `--dns-filter-check=false` (default `true`);
  - mod config: `headless.dnsFilterCheck=true` in generated config (blank or
    absent means true; `false` passes `--dns-filter-check=false`);
  - `mc-gost doctor` still runs the diagnostic when explicitly invoked;
  - opting out does not disable normal DNS resolution, TXT/config fetch, or
    dial-time public-IP filtering.
- The diagnostic makes no HTTPS request and no config fetch.
- Also available in `mc-gost doctor`.
- At runtime, if the actual config/tunnel host resolves only to
  loopback/private (or returns any mixed public/non-public answer), report an
  actionable per-connection error (desktop UI, or headless stderr log) that
  mentions wildcard A when relevant. That is the client's SSRF classifier,
  separate from this DNS-filter diagnostic.

Tests use a fake resolver for determinism. A blocked resolver must produce a
desktop warning and a headless log warning while the listener and config/tunnel
paths still work. Opt-out tests verify no probe lookup and no warning in
desktop, headless, and mod-config paths.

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
5. User-override clamping.

Server values (including explicit tuning values) are validated strictly and
out-of-range values fail the config; user overrides are clamped to the same
bounds. Explicit user zero/false values remain set; absent override keys leave
the server value unchanged.

Mode presets affect only `nodelay`, `interval`, `resend`, and `nc`:

| `mode` | `nodelay` | `interval` | `resend` | `nc` |
|---|---:|---:|---:|---:|
| `normal` | 0 | 40 | 2 | 1 |
| `fast` | 0 | 30 | 2 | 1 |
| `fast2` | 1 | 20 | 2 | 1 |
| `fast3` | 1 | 10 | 2 | 1 |
| empty | defaults | defaults | defaults | defaults |

Explicit server tuning fields override the expanded preset; user overrides
override both.

### 8.4 Bounds and defaults

Required fields are `version`, `host`, `port`, `crypt`, and `key`. Other
fields have the defaults shown below and may be omitted.

| Field | Rule / default |
|---|---|
| `version` | must be 1 (required) |
| `host` | valid DNS name <=253 or public IP literal (required; bracketed IPv6 accepted and normalized); IPv6 tunnel endpoints are allowed; developer mode relaxes non-public/invalid-name policy per §11.9 |
| `port` | 1-65535 (required) |
| `crypt` | allowlist, lowercased; reject unknown; `none` always rejected |
| `key` | 8-256 bytes; no empty value (required) |
| `datashard`/`parityshard` | both 0 or both 1-128; sum <=256; default 0/0 |
| `nocomp` | boolean; default false |
| `smuxver` | 1 or 2; default 1 |
| `mode` | normal, fast, fast2, fast3, or empty; default empty |
| `mtu` | 576-1500; default 1350; warn below 1280 (logged once per hostname) |
| `sndwnd`/`rcvwnd` | 64-2048; default 1024/1024 |
| `nodelay` | 0 or 1; default 0 |
| `interval` | 10-100 ms; default 30 |
| `resend` | 0-2; default 2 |
| `nc` | 0 or 1; default 1 |
| `acknodelay` | boolean; default false |
| `dscp` | 0-63; default 0 |

Strict JSON:

- `DisallowUnknownFields`
- no trailing tokens
- integer-only numeric fields
- maximum body 64 KiB
- missing required fields fail closed
- `null` for an optional field is treated as absent; `null` for a required
  field fails as missing
- JSON object keys are case-sensitive per field tags; duplicate keys are not
  rejected by the decoder (last value wins)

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
  health: opening | healthy | tainted
  refCount
  lastUsed
```

Rules:

- one KCP dialer and one base UDP socket set per generation;
- new connections only use a `healthy` entry; concurrent creations for one
  config fingerprint are singleflighted, and waiting dials reuse the opening
  generation once it publishes healthy;
- on `IsClosed`, dial failure, stream-open failure, or any non-benign read/write
  I/O error (including a timeout), atomically mark the entry `tainted`;
- tainted entries are excluded from new dials immediately;
- create a new generation (new UDP socket + new KCP dialer) without waiting for
  the old streams to drain;
- retry a failed dial once with the fresh generation; retries apply only to
  generation-setup failures (dialer/connector init, KCP dial, forward-stream
  open) before any replay bytes are written; once handshake bytes are sent
  there is no retry;
- old streams continue until they error or close; when `refCount` reaches zero,
  close the old base sockets;
- there is no per-config limit of one draining generation: a config may have
  one healthy generation and multiple tainted draining generations, bounded
  only by the global cache limit;
- global cache limit: 8 generations (healthy, opening, and tainted count); evict
  zero-reference entries first (tainted, expired healthy, then LRU healthy);
  if all entries are pinned, force-close the oldest tainted generation
  (lowest generation number), closing its base sockets and dropping its active
  streams with a warning count; if all entries are active healthy/opening
  generations, fail the new dial with a clear cache-full error;
- ordered shutdown: stop accepting and close the listener, close active client
  connections and tunnel streams, wait up to 3 seconds for handlers to exit,
  then close all base sockets (and reject further dials).

This fixes the dead-session case: an open status ping or idle stream cannot pin
a dead generation and block the next login, and dead tainted generations cannot
permanently exhaust the cache.

Do not fork or replace `go-gost/x`. A `Close()` PR upstream is a follow-up.

### 9.3 Server

GOST v3.3.3, `forward` handler over `kcp` listener, fixed `forwarder.nodes`
target, `handler.metadata.proxyProtocol: 2`.

The server never accepts a client-selected target.

### 9.4 PROXY protocol

- v2 only.
- v1 can silently omit the header when KCP yields UDP addresses; never use it.
- Wire contract produced by the GOST `forward` handler over KCP:
  - PROXY v2 signature and version/command (`PROXY`),
  - address family INET/INET6,
  - transport protocol `DGRAM` (UDP) because KCP carries UDP peer addresses,
  - source = KCP peer UDP IP and ephemeral UDP port (not the original Minecraft
    TCP source port),
  - destination = the forwarder target address/port,
  - followed immediately by the unchanged Minecraft bytes.
- The E2E fixture asserts signature, version/command, IPv4/UDP family/proto,
  source and destination addresses, and the following handshake bytes.
- TCP-only downstreams may reject a `DGRAM` header or fail to rewrite it. The
  optional companion tool `cmd/proxyprotov2udp-to-tcp` accepts GOST's PROXY v2
  header, rewrites the transport byte to `STREAM`, preserves the address block,
  and forwards over TCP. It is an operator companion built and published
  separately (container workflow), not one of the 12 release binaries. It must
  stay on a private network or use a source allowlist because anyone who can
  connect can supply a PROXY header.
- Upstream PROXY v2 acceptance and firewall configuration are the operator's
  responsibility; this repository only defines the wire contract. The upstream
  firewall should allow only the GOST server (or companion proxy) source.

---

## 10. External server contract (not shipped)

The GOST forwarder, DNS/config hosting, and Minecraft upstream are operated
outside this repository. This section defines the contract the client expects
and the minimal fixture used by E2E tests.

### 10.1 DNS

```text
mc.example.com.       60 IN A    127.0.0.1
*.mc.example.com.     60 IN A    127.0.0.1
mc.example.com.       60 IN TXT  "gost=https://config.example.com/mc-gost/config.json;"
config.example.com.   60 IN A    <PUBLIC_IP>   ; real public IP required; documentation ranges are rejected
```

Rules:

- Wildcard A for game names is accepted, for example `*.mc.example.com`, but a
  wildcard does not cover the zone apex; add an explicit A record for any apex
  game hostname (as shown for `mc.example.com`).
- Game name: A only (`127.0.0.1`), no AAAA, no SRV.
- Config host: public A/AAAA, valid TLS certificate. Every resolved answer must
  be public; mixed public/non-public answers are rejected.
- Config host must not resolve to loopback. Keep it outside any wildcard A
  record or give it an explicit public record that overrides the wildcard.
- Do not use documentation/benchmarking ranges (for example `203.0.113.0/24`)
  for the config host; the client's public-IP classifier rejects them. Replace
  `<PUBLIC_IP>` with a real public address.
- Some ISPs block loopback A answers; document the hosts-file fallback.
- Use a short TTL (60 seconds) so key rotation and config changes propagate;
  the client still uses a fixed 60-second discovery TTL.
- TXT is per hostname; wildcard TXT is optional and provider-dependent.

### 10.2 Static config host

- Serve JSON with `application/json`, `Cache-Control: max-age=60` (the client
  uses a fixed 60s TTL regardless of cache headers).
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

- the GOST forwarder must send PROXY v2 before the Minecraft bytes (with the
  IPv6/IPv4 + UDP/DGRAM fields described in §9.4),
- the upstream must accept that PROXY v2 header (or sit behind the optional
  companion that converts DGRAM to STREAM). Disabling PROXY parsing on the
  upstream does not remove the header: if GOST still has `proxyProtocol: 2`,
  the upstream would treat the header as Minecraft payload and the connection
  would fail. To stop sending the header, the operator must remove
  `proxyProtocol: 2` from the server-side GOST handler (losing real client IP
  forwarding).
- Only the GOST server (or companion proxy) should be allowed to connect to the
  upstream; otherwise PROXY v2 source addresses are spoofable.

No upstream deployment, upstream configuration, or server automation is a
deliverable of this repository.

### 10.5 Doctor

`mc-gost doctor <domain>`:

- normalize and validate the hostname,
- check the game host's A answer is `127.0.0.1` (warn if not loopback or if any
  AAAA record is present; v1 game hosts are A-only),
- run the DNS-filter diagnostic (explicit doctor invocation always runs it,
  independent of the startup opt-out setting),
- fetch and parse TXT,
- fetch and validate the config, including redirects,
- resolve the tunnel endpoint and check every answer is public (mixed
  public/non-public fails),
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
- TLS certificate verification is mandatory in normal mode (the desktop-only
  developer mode exception is §11.9).

### 11.2 What the KCP key means

- The key is public because the config is public.
- KCP `crypt` is obfuscation, not authenticated encryption.
- The key does not prevent unauthorized use.
- Fixed server target + server limits + operator controls are the security
  boundary.

### 11.3 SSRF

- Config fetch:
  - HTTPS/443 only in normal mode,
  - same eTLD+1 on every redirect hop,
  - no userinfo/fragments/IP literals,
  - dial-time resolution and reject-any policy: every resolved answer must be
    public; any non-public answer rejects the whole lookup before dialing,
  - no environment proxy,
  - no redirects to private resources.
- Tunnel endpoint:
  - public resolved addresses only,
  - dial-time reject-any public-IP check (mixed public/non-public fails),
  - loopback endpoint detection with the "tunnel endpoint points at this app"
    diagnostic,
  - no loopback/private/LAN default.
- Wildcard A:
  - accepted for game hostnames,
  - config/tunnel hosts under the wildcard that resolve to loopback (or mix
    loopback with public answers) are rejected with an explanatory error.
- Startup DNS-filter diagnostic:
  - resolves the five named public loopback names through the system resolver
    unless opted out (desktop `dnsFilterCheck`, headless `--dns-filter-check=false`,
    mod `headless.dnsFilterCheck=false`),
  - desktop warns dismissably; headless logs a warning if they are blocked or
    non-loopback,
  - does not change the listener, config fetch, or tunnel state,
  - separate from the public-IP classifier, which rejects non-public endpoints
    at dial time.
- Upstream target:
  - fixed by the external forwarder; never client-controlled.
- Upstream PROXY v2 trust:
  - only the GOST server or companion proxy may connect to the upstream.

### 11.4 DDoS and abuse

- The listener is loopback-only in both variants; any local process can still
  connect.
- Global/per-hostname connection caps.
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
- The startup DNS-filter diagnostic performs five DNS lookups for well-known
  public test names unless opted out; opt-out queries are not sent.
- Logs are local; keys and payloads are not logged.

### 11.6 Logging and interfaces

- Redact keys, config bodies, and sensitive URL components.
- Render untrusted hostnames/log text as text, not HTML.
- Desktop CSP and local-only assets. There is no headless HTTP interface.
- Desktop has no generic URL-fetch or command-execution bindings.
- Desktop settings files are 0600 on POSIX (Windows mode bits are not ACLs)
  and written atomically.
- Desktop log files rotate at 5 MiB with 3 backups; log lines are capped at
  4 KiB.
- Headless logs to stderr only; there is no log ring or log file. When launched
  by the mod, stderr is forwarded to SLF4J. Minecraft packet payloads are never
  logged.
- Headless does not read or write `settings.json`. Its listen port, overrides,
  DNS-filter opt-out, and stdin-watch behavior come only from validated
  command-line flags supplied by the mod or by the user.
- Override inputs cannot change server-authoritative fields; they are parsed
  strictly, clamped, and merged by the existing config code.

### 11.7 Bounds

| Resource | Limit |
|---|---|
| First frame | 4 KiB |
| Raw host field | 1024 UTF-8 bytes |
| Normalized hostname | 253 ASCII chars; labels 63 |
| Legacy host | 255 UTF-16 units |
| TXT payload | 4 KiB / 16 records |
| Config body | 64 KiB |
| Config URL | 2048 |
| Redirects | 3 |
| Config fetch budget | 10 s total (DNS 2 s, TLS 3 s, headers 4 s subordinate) |
| HTTP header timeout | 4 s |
| Handshake timeout | 5 s (including follow-up status/ping) |
| KCP dial / first stream | 5 s / 10 s |
| Active connections | 256 |
| Per-hostname connections | 64 |
| Status pings | 1/s burst 3 per hostname; 50/s burst 50 global; 1024 host buckets |
| Discovery lookup bucket | 10/s, burst 5 global |
| Synthetic status JSON | 4 KiB |
| Startup DNS-filter diagnostic | 5 probes, 2 s total, warning only; opt-out available |
| Headless stats log interval | 60 s |
| Discovery cache | 256 entries total (positive + negative); 60 s / 15 s TTL |
| Tunnel cache | 8 generations, 10 min idle; active overflow force-closes oldest tainted |
| Proxy shutdown handler wait | 3 s |
| Log ring | 2000 entries x 4 KiB (desktop) |
| Desktop log file | 5 MiB x 3 backups |
| Desktop settings file | 64 KiB |
| Headless override argument | 4 KiB |
| KCP key | 256 bytes |
| Mod config file | 64 KiB |
| Mod manifest | 16 KiB |
| Mod download redirects | 3 |
| Missing-binary notice | 5 sends; first immediately, 60 s between sends |
| Downloaded binary | 64 MiB; 10 s connect, 2 min total, shared across redirects |
| Child shutdown wait | 5 s shared total budget, then forced termination |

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
  downgrade, allows only port 443, rejects userinfo/fragments, allows only
  `github.com` and `*.githubusercontent.com` hosts, follows at most 3 HTTPS
  redirects with the same URL checks on every hop, and applies one total
  deadline across all hops. It enforces timeouts and the size cap, verifies
  SHA-256 in a single streaming pass, writes a temporary file, and only then
  installs it. POSIX binaries get owner-execute permission. No unverified file
  is executed.
- During a binary download, the mod logs progress every 10 seconds or every 10%
  of the declared Content-Length, whichever comes first. When the total size is
  unknown, it logs downloaded bytes every 10 seconds.
- The cache lives under the OS user cache directory, keyed by release tag and
  checksum so an upgrade does not overwrite a running executable. A
  `FileChannel` lock serializes downloads across concurrent launches. Old
  tag/checksum cache entries are not deleted automatically (operators can prune
  the cache directory).
- The mod reads `config/mc-gost.properties`, auto-creating defaults if missing:
  `enabled=true`, `missingBinary=ask`, `headless.listenPort=25565`,
  `headless.dnsFilterCheck=true`, and blank KCP override keys. The file is
  bounded to 64 KiB and strict UTF-8 (an optional BOM is accepted); the Java
  properties syntax is parsed strictly and duplicate or unknown keys fail.
  Values are validated: `true`/`false` (case-insensitive) for booleans,
  `ask`/`allow`/`deny` for `missingBinary`, and integer syntax for port and
  tuning overrides. Wrong types, invalid syntax, an invalid `missingBinary`
  value, or an invalid listen port logs an error and does not launch.
  Out-of-range numeric tuning values are passed through and clamped by the Go
  binary. Only explicit override values are serialized into the headless
  `--overrides` JSON; `headless.dnsFilterCheck=false` adds
  `--dns-filter-check=false`. Changes require restarting Minecraft.
- `enabled=false` does nothing. A valid cached binary launches in every
  `missingBinary` mode. When the binary is missing or fails SHA-256
  verification, `ask` verifies the cache only, logs a multi-line WARN block
  with the reason, target path, expected SHA-256, pinned download URL, config
  file path, and instructions to set `allow`, install manually, or set `deny`,
  5 times with the first log immediately and 60 seconds between sends, then
  skips launch without downloading. `allow` downloads, verifies, installs, and
  launches automatically. `deny` skips launch without downloading or logging
  the detailed notice. The mod never downloads or launches desktop.
- The mod runs startup, cache inspection, notice repeats, and downloads off the
  game thread on a daemon thread. The shutdown hook interrupts an in-progress
  notice delay and cancels an in-progress download, removing its temporary
  file without installing after shutdown. It keeps the child's stdin pipe open,
  starts the binary with `--watch-stdin`, merges stdout/stderr into SLF4J, and
  never starts a second copy after an unexpected exit. The JVM shutdown hook
  closes the stdin pipe first and shares one overall 5-second budget across
  the shutdown stages, then calls `destroy()` / `destroyForcibly()`. If the JVM
  dies abruptly, the OS closes the pipe and the child exits through its stdin
  watcher.

### 11.9 Desktop-only developer mode

The desktop GUI has an opt-in, session-only developer mode for local
development. Headless has no flag or configuration for it.

- Off by default; never written to settings. Restarting restores protections.
- Enabled from the UI by entering a hard-coded password stored only in the
  desktop application package. The password is public and is not a security
  boundary; it only guards against accidental activation.
- While active, the following normal-mode policy checks log a developer-mode
  warning and continue instead of blocking:
  - config URL must be HTTPS and port 443 (so developer mode permits `http` and
    non-443 ports with warnings),
  - same-site, userinfo, fragment, and IP-literal config-host rules,
  - TLS certificate verification,
  - non-public tunnel endpoint hosts and endpoint IP literals,
  - non-public resolved addresses (including mixed answers) during config or
    tunnel dialing.
- Structural validation remains fail-closed: malformed URLs or JSON, unknown
  config fields, invalid ranges, redirect limits, fetch/dial timeouts, size
  caps, KCP metadata requirements, connection limits, and URL schemes other
  than `http`/`https` remain enforced.
- Enabling developer mode clears discovery and tunnel caches. The UI shows a
  persistent warning banner while active. Disabling it or restarting clears
  discovery and tunnel caches and bumps the discovery generation so in-flight
  fetch results from developer mode are discarded rather than cached; strict
  policy applies to subsequent work. In-flight connections may finish under
  the old policy. Restarting always restores strict policy.
- Violations are logged as `developer mode:` warnings and remain visible in the
  desktop log.

---

## 12. Interfaces

### 12.1 Desktop status

Keep it simple:

- State: Starting / Waiting / Connecting / Connected / Paused / Stopped / Error.
- Listening address.
- Last hostname.
- Tunnel endpoint and read-only effective crypt/mode/MTU; key masked.
- Active connection count.
- Last error, redacted.
- Retry / pause / resume. Pause closes the listener (active connections
  continue) and Resume rebinds it; Retry clears discovery/tunnel caches and
  retries a failed bind.
- A dismissable warning banner if the startup DNS-filter diagnostic detects
  resolver/router rebinding protection. Dismissing it changes nothing else.
  The startup diagnostic can be disabled in settings (default enabled).
- A first-ping "connecting" status is served by the proxy; the UI may show the
  same state.

### 12.2 Desktop log

- Connection attempts, protocol version/state, hostname.
- Discovery result, redirects, config validation errors.
- Tunnel dial/close, duration, bytes.
- GOST errors via an adapter.
- Levels, text filter, pause auto-scroll, copy, clear, open log folder.
- Bounded ring (2000 entries x 4 KiB) and rotating file (5 MiB x 3 backups,
  4 KiB line cap).

### 12.3 Desktop advanced settings

- User overrides with min/max/default hints.
- Presets: Default (all overrides blank = server values), Lossy, Low-latency.
  Presets set only user-overridable fields; server-authoritative fields remain
  read-only.
- Read-only server-authoritative values after discovery; key masked.
- Listen port.
- Start minimized (the app keeps running; no tray icon).
- Startup DNS check checkbox (`dnsFilterCheck`, default enabled; persisted;
  skipping disables only the five startup probe lookups and their warning).
- Clear caches / retry.
- Doctor.
- Persisted settings (`settings.json`): `listenPort`, `overrides`,
  `startMinimized`, `dnsWarningDismissed`, `dnsFilterCheck`, `lastHost`;
  bounded 64 KiB, strict JSON, atomic write, 0600 on POSIX.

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
  - `--watch-stdin` (exit when stdin reaches EOF or errors);
  - `--dns-filter-check[=true|false]` (default true; false skips the startup
    DNS-filter probe lookups and warning).
- Invalid flags, malformed override JSON, unknown override keys, invalid
  ports, and invalid boolean flag values fail before binding, log a clear
  error, and exit nonzero.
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
- `doctor` remains available as the `doctor <domain>` subcommand in the
  headless binary; it always runs the DNS-filter diagnostic and ignores the
  startup opt-out.
- Standalone users set the same flags directly; when launched by the mod, the
  mod supplies them from `config/mc-gost.properties`.

### 12.7 Mod configuration

`config/mc-gost.properties`, created on first launch by the mod:

```properties
enabled=true
missingBinary=ask

headless.listenPort=25565
headless.dnsFilterCheck=true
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
- `missingBinary` defaults to `ask`: if the cached binary is missing or fails
  verification, log the actionable notice (immediately, then 4 more times 60
  seconds apart) and skip launch without downloading. `allow` downloads,
  verifies, installs, and launches automatically. `deny` skips launch without
  the detailed notice.
- `headless.dnsFilterCheck` defaults to true (blank/absent also true); explicit
  `false` passes `--dns-filter-check=false` to the headless binary. Invalid
  boolean values fail config parsing and do not launch.
- Blank override values mean "use the server value". Explicit numbers/booleans
  are passed in `--overrides`; the Go binary clamps numeric ranges. Malformed
  values, unknown keys, duplicate keys, and wrong types fail config parsing and
  do not launch.
- These keys configure only the mod-launched headless process. Desktop is not
  launched by the mod and keeps its overrides, listen port, and DNS-check
  setting in the desktop UI and `settings.json`.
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

- 26.4 query properties, `_id`, `_o`, `id@host`, 1024-byte host, 1025-byte
  reject, and multibyte hosts ≤1024 characters but >1024 UTF-8 bytes rejected.
- Forge FML/FML2/FML3/FORGE, NeoForge, Fabric.
- Bungee forwarded host, TCPShield suffix/prefix.
- Legacy 1.6 ping; no synthetic response and close when uncached.
- Malformed VarInts, negative/oversized lengths, negative next state,
  truncation, invalid UTF-8, NUL injection, IP literals, trailing dots, IDN.
- Fuzz targets for handshake, TXT, URL, config JSON, and overrides JSON with
  allocation and panic assertions.

Discovery:

- TXT single/multiple/malformed/conflicting records; no parentheses required.
- Same-domain redirect allowed.
- Cross-domain redirect rejected.
- HTTP downgrade rejected.
- Non-443 port, userinfo, fragment, and IP-literal redirects rejected.
- Private/loopback redirect rejected.
- Redirect loop and >3 redirects rejected.
- Relative Location.
- DNS rebinding: public answer then private answer on a later resolution must be
  rejected at dial time.
- Mixed public + non-public answers rejected before any dial (strict reject-any
  policy); all-public candidates dial normally; developer mode warns and
  continues.
- Public loopback names (`localtest.me`, `lvh.me`, `127.0.0.1.nip.io`,
  `127-0-0-1.sslip.io`, `localhost.direct`) rejected as config/tunnel targets.
- Wildcard-A game host accepted; config/tunnel host under the wildcard that
  resolves to loopback rejected with a clear error.
- Startup DNS-filter diagnostic: blocked/failed loopback-name lookups produce
  a dismissable desktop warning and a headless log warning; listener, config,
  and tunnel work continue normally. All five exact probes share one 2s
  deadline; any non-`127.0.0.1` or AAAA answer fails the diagnostic.
- Opt-out: desktop `dnsFilterCheck=false`, headless
  `--dns-filter-check=false`, and mod `headless.dnsFilterCheck=false` perform
  no probe lookup and emit no warning; explicit `doctor` still runs it.
- eTLD+1 table including private suffixes.
- Oversized/slow/compressed responses; cache headers do not change fixed 60s
  TTL.
- Unknown JSON fields and out-of-range values.
- Synthetic first-ping status across protocol versions including 26.4: framing,
  bounded JSON, pong, close, follow-up deadline, and no synthetic
  login/transfer response.
- Warning dismissal and opt-out: dismissing the DNS-filter warning does not
  alter the listener, cache, or tunnel state; disabling the check clears a
  current warning and skips future probe queries.
- Desktop no-tray behavior: minimize keeps the proxy running; closing the
  window quits and releases the listener; pause keeps active connections, resume
  rebinds; port conflict/rebind; settings atomic write and bounds; log rotation.

Config:

- Authoritative fields cannot be overridden.
- Override clamping.
- `mode` preset + explicit values.
- Key redaction.
- KCP metadata layering.
- Headless CLI override JSON: absent vs explicit zero/false, unknown keys,
  wrong types, trailing data, oversized input, and clamping.
- Headless logging redaction through the stderr writer.
- Config/override strictness: null optional vs required behavior, duplicate
  keys, server-reject vs override-clamp, and mode preset expansion.
- Developer mode: enabling/disabling clears caches and discards in-flight fetch
  results; headless has no developer-mode flag; HTTP allowed with warning in
  developer mode and other schemes rejected.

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
- Headless tests: `--dns-filter-check=false` skips probe lookups and warning;
  parse defaults and invalid boolean values covered.
- The built Linux headless binary has no GTK, WebKit, X11, or Wayland dynamic
  dependencies and no embedded frontend assets.
- `go test ./internal/... ./e2e/... ./cmd/proxyprotov2udp-to-tcp` includes the
  optional companion package.

Mod launcher (plain JUnit, no Minecraft):

- `fabric.mod.json` and `neoforge.mods.toml` both target client only and require
  Minecraft 1.20.5 or newer; the JAR contains no bundled runtime dependencies.
- Build manifest contains the release tag, pinned HTTPS base URL, and exactly
  the six expected `<os>.<arch>` headless SHA-256 values.
- OS/arch mapping including amd64/x86_64, aarch64, Windows/macOS/Linux names,
  and unsupported platforms.
- Properties defaults and auto-creation (`headless.dnsFilterCheck=true`);
  `missingBinary` defaults and invalid values; invalid listen port; blank values
  omitted; explicit zero/false preserved in `--overrides`;
  `headless.dnsFilterCheck=false` emits `--dns-filter-check=false`; invalid
  DNS-check boolean and unknown/duplicate keys fail closed.
- Missing-binary handling: cache inspection without download; `ask` logs the
  path, checksum, pinned URL, and config instructions 5 times (first
  immediately, 60 seconds between sends) and skips launch; `deny` skips without
  the notice; `allow` downloads; a valid cache launches in every mode; shutdown
  interrupts notice repeats and cancels downloads without installing.
- The mod never requests or accepts a desktop binary asset name.
- Installer: cache hit, missing download, lock serialization, temporary file,
  checksum match, checksum mismatch (never installed or executed), size cap,
  timeout, HTTP downgrade/host-allowlist/port/userinfo/fragment rejection,
  redirect cap, POSIX execute bit, and progress logging every 10% or 10 seconds
  (whichever comes first), including unknown size.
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
  - legacy ping (including uncached ping closing without synthetic data),
  - PROXY v2 bytes (including IPv4/UDP family/proto and source/destination),
  - wrong KCP key,
  - tunnel/upstream down,
  - mixed public/non-public DNS answers rejected before dialing,
  - redirect same-domain/cross-domain/non-443/userinfo/fragment/IP-literal,
  - cache hit counts and fixed TTL ignoring cache headers,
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
- At most one healthy generation per config; multiple tainted draining
  generations are allowed within the global 8-generation bound. When the cache
  is full, force-closing the oldest tainted generation drops its active streams
  so new logins proceed; when all entries are active healthy generations, the
  new dial fails with a cache-full error. No socket/goroutine leaks after
  drain/shutdown.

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
4. `go test ./internal/... ./e2e/... ./cmd/proxyprotov2udp-to-tcp`;
   `go test -tags headless ./cmd/mc-gost`; Java mod unit tests.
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
- Windows builds use `-H windowsgui`; the desktop build's `doctor` attaches to
  its parent console, while headless never attaches to a console.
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
| 6. CI/release | 2-3 days | 12 raw binaries + mod JAR + checksums, headless smoke, manual Windows/macOS smoke, release workflow |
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
  headless logs a warning; normal startup continues. Opt-out for privacy:
  desktop `dnsFilterCheck=false`, headless `--dns-filter-check=false`, mod
  `headless.dnsFilterCheck=false`; `doctor` still runs the check explicitly.
- Public-IP policy: every resolved answer must be public; mixed
  public/non-public answers reject the whole lookup before dialing (desktop
  developer mode warns and continues).
- Discovery/config TTLs: fixed 60s positive / 15s negative; cache headers are
  ignored.
- Raw host cap: 1024 UTF-8 bytes including 26.4 properties and forwarding data.
- Legacy 1.6 ping: never synthetic; forward if cached, otherwise start
  discovery and close.
- Tunnel cache overflow: force-close the oldest tainted active generation;
  fail only when all entries are active healthy/opening generations.
- Developer mode: desktop-only, session-only; keeps normal HTTPS-only behavior
  except that it logs warnings and continues for HTTP, non-443 ports,
  same-site, userinfo/fragment/IP-host, TLS verification, and non-public
  endpoint/address rules; other URL schemes remain rejected.
- Upstream: external and out of scope; client contract is PROXY v2 from the
  GOST forwarder (IPv4/IPv6 + UDP/DGRAM); optional
  `cmd/proxyprotov2udp-to-tcp` companion converts to TCP/STREAM and is built
  separately, not part of the 12 release binaries.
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

- None. The design audit on 2026-12-27 resolved the mixed-DNS, legacy-ping,
  tunnel-overflow, HTTPS/developer-mode, TTL, host-byte-limit, and DNS-filter
  opt-out questions above.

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
