# mc-gost

mc-gost is a performance-enhancing local Minecraft Java Edition proxy built on top of [GOST](https://github.com/go-gost/gost). Minecraft TCP packets (mostly version agnostic, tested with vanilla 26.4) is tunneled through the [KCP](https://github.com/skywind3000/kcp/blob/master/README.en.md) protocol to minimize "lag" under lossy network connections. KCP trades off bandwidth for lower latency by sending redundant packets and having a more aggressive resend timer. Leading to an overall lower perceived latency/less ping spikes on a lossy network compared to TCP.

NOTE: This proxy **requires server-side support**! If you are unsure, ask your server operator about it.

## Why?

This is mostly an attempt at solving crappy performance when playing Minecraft when:
1. You're on spotty mobile data
2. You're on spotty WiFi
3. You live in a different country than the Minecraft server
4. You have high ping/jitter/packet loss to the destination Minecraft server.

Minecraft mostly relies on TCP. When a packet is lost, [everything else behind it gets practically shut down](https://en.wikipedia.org/wiki/Head-of-line_blocking) until it's redelivered. This leads to ping spikes (1000ms+) that ruins the game (usually seen as rubberbanding, dying instantly to a mob, etc.), when on a normal day you can get about 30-60ms to the server without issue.

Here's a rough comparison between regular TCP and tunneling it through KCP on lossy links.
<img width="1024" height="512" alt="rtt-p95" src="https://github.com/user-attachments/assets/ad457190-0f38-4c55-a28c-5c86d3727302" />

Under the consideration that client connections should be made as simple as possible, most of the critical configuration (address, port, KCP parameters) are supplied by the server through DNS and HTTPS, with available client overrides on the app itself.

## Player Guide

mc-gost is available as a desktop app, a standalone headless CLI, and a
universal Fabric/NeoForge mod (that launches the headless binary for you).

### Quick Start - mod (Fabric or NeoForge, Minecraft 1.20.5+)

1. Download `mc-gost-mod-<tag>.jar` from a GitHub Release (or Modrinth) and place it in your
   Minecraft `mods` folder. The same JAR supports Fabric and NeoForge clients.
2. Start Minecraft. On first launch the mod creates
   `config/mc-gost.properties` with `enabled=true`, `missingBinary=ask`, listen
   port `25565`, and blank KCP overrides.
3. With the default `missingBinary=ask`, if the matching headless binary is
   not cached or fails its embedded SHA-256 check, the mod does not download
   it. It logs a multi-line notice with the target path, expected SHA-256,
   pinned GitHub download URL, and config instructions 5 times, 60 seconds
   apart, then skips the launch for that session. Set `missingBinary=allow` and
   restart to download, verify, install, and start the binary automatically
   (download progress logs every 10 seconds or 10%, whichever comes first), or
   download it manually, place it at the target path, and restart.
   `missingBinary=deny` skips the launch without the detailed notice.
4. Edit `config/mc-gost.properties` and restart Minecraft to change the listen
   port, KCP overrides, missing-binary handling, or the startup DNS check
   (`headless.dnsFilterCheck=false` stops the five probe lookups). Blank
   override values use the server's values. `enabled=false` disables the mod.

If an `allow` download cannot be completed or fails verification, the mod logs
the reason and does nothing else for that session. Logs are written to
Minecraft's log output.

### Quick Start - desktop app (manual)

1. Download the desktop binary for your OS and architecture from a GitHub
   Release and verify `checksums.txt`.
2. Run it and keep it open in the background. Minimizing keeps the proxy
   running; closing the window quits it.
3. Configure overrides and the listen port in the desktop UI. Desktop settings
   live in the desktop settings file and are independent of the mod.
4. The desktop UI has an optional, session-only **Developer mode** for local
   development. It is disabled by default, asks for the hard-coded developer
   password from the source, and shows a warning banner while active. It relaxes
   config URL, TLS, and public-endpoint protections so violations are logged as
   warnings instead of stopping work; malformed input, size/time bounds, and
   strict config validation remain enforced. Restarting or disabling it restores
   normal protections. Headless has no developer mode.

### Quick Start - headless CLI (manual)

1. Download `mc-gost-headless-<os>-<arch>` (or `.exe` on Windows) and verify
   `checksums.txt`.
2. Run it directly. It binds `127.0.0.1:25565` by default, logs to stderr, and
   reads no settings file.

```bash
mc-gost-headless-linux-amd64 \
  --listen-port 25565 \
  --overrides '{"mtu":1350,"acknodelay":false}' \
  --watch-stdin
```

- `--listen-port <1-65535>` sets the local Minecraft port.
- `--overrides <json>` accepts only `mtu`, `sndwnd`, `rcvwnd`, `nodelay`,
  `interval`, `resend`, `nc`, `acknodelay`, and `dscp`; unknown fields,
  wrong types, malformed JSON, and trailing data fail closed before binding.
  Values are clamped.
- `--watch-stdin` exits when stdin reaches EOF or a read error. The mod keeps
  the child's stdin pipe open and relies on this to stop the proxy when
  Minecraft exits. Without it, stop the process with SIGINT/SIGTERM.
- `--dns-filter-check=false` skips the startup lookup of five public names used
  to detect DNS-rebinding protection that blocks `127.0.0.1` answers. It emits
  no warning and disables no other DNS or security check. The desktop app has
  the same opt-out as the `dnsFilterCheck` setting, and `doctor` still runs the
  check when invoked explicitly.
- Every 60 seconds the headless process logs a one-line `stats:` snapshot with
  proxy connection, tunnel/session, and KCP counters to stderr.
- On Windows headless builds use the GUI subsystem, so manual runs must be
  launched from cmd/PowerShell with stderr redirected to capture logs. There is
  no console-subsystem build or log-file fallback.

Then find your multiplayer server's guide to connecting through this method
and connect using the address your server operator provides.

### Requirements

- Linux desktop: GTK4 and WebKitGTK 6.0 at runtime. GTK3 is not supported.
- Windows desktop: WebView2 runtime (normally preinstalled on Windows 10/11).
- macOS desktop: built-in WKWebView; the executable is unsigned and may need
  manual Gatekeeper approval.
- Headless (all OSes/architectures): no GUI runtime dependencies.
- Mod: Fabric Loader or NeoForge with Minecraft 1.20.5+ and Java 21. The mod JAR
  has no bundled runtime dependencies; SLF4J and the loader are provided by
  Minecraft.

There is no installer, no auto-start, and no tray icon. Minimizing the desktop
window keeps the proxy running; closing the window quits it. Clients connect
with a DNS A record pointing at `127.0.0.1`.

### Known Issues and Limitations

- Certain routers (e.g. FRITZ!Box, OPNSense) might block DNS resolution to 127.0.0.1 (DNS rebinding protection). Workaround is to override the entry with your /ets/hosts or override it on your router.

## Server Admin Guide
To allow players to connect with mc-gost, you need 4 components:
- Forwarder: a server/VM/container running GOST itself (to accept KCP connections and forward them to Minecraft TCP + optional PROXY Protocol v2)
- Backend: a backend Minecraft/Bungee/Velocity/mc-router instance that can accept the Minecraft TCP connection + optional PROXY Protocol v2
- Ability to add a DNS TXT record to inform where the app needs to fetch the config file.
- A static file host within the same domain containing the config.json.

### DNS and Configuration contract

```text
*.mc-tun.example.com.     60 IN A    127.0.0.1
*.mc-tun.example.com.     60 IN TXT  "gost=https://config.example.com/mc-gost/config.json;"
config.example.com.       60 IN A    <PUBLIC_IP>   ; must be public; documentation ranges like 203.0.113.0/24 are rejected
```

- TXT contains only `gost=https://...;`. It never contains the config or key.
- The config URL must be HTTPS on port 443, on the same registrable domain as
  the game hostname. Redirects are allowed up to three hops and revalidated at
  every hop.
- The config host and tunnel endpoint must resolve to public addresses. Do not
  put them under a wildcard A record that points at `127.0.0.1`.
- Game hosts are A-only.

Example config.json:

```json
{
  "version": 1,
  "host": "tunnel.example.com",
  "port": 8443,
  "crypt": "aes",
  "key": "change-me",
  "datashard": 10,
  "parityshard": 3,
  "nocomp": true,
  "smuxver": 2,
  "mode": "fast2",
  "mtu": 1350,
  "sndwnd": 1024,
  "rcvwnd": 1024,
  "acknodelay": true,
  "dscp": 0
}
```

`version`, `host`, `port`, `crypt`, `key`, `datashard`, `parityshard`,
`nocomp`, `smuxver`, and `mode` are server-authoritative. Clients can override
only `mtu`, `sndwnd`, `rcvwnd`, `nodelay`, `interval`, `resend`, `nc`,
`acknodelay`, and `dscp`, and those values are clamped. Desktop uses its UI and
settings file; the mod and standalone headless clients use the
`headless.*` properties or `--overrides` JSON.

The KCP key is public information that obfuscates traffic; it is not
authentication. Safety comes from the fixed server-side forward target, GOST
connection/rate limits, firewall rules, and operator controls.

### GOST on the Server

Example compose.yml:
```yml
services:
  app:
    image: gogost/gost:3.3.3
    ports:
      - "8443:8443/udp"
    volumes:
      - ./conf:/etc/gost:ro,z
    restart: unless-stopped
    command: "-C /etc/gost/config.yaml"
```

Example config.yaml (inside ./conf/config.yaml relative to compose.yml):
```yml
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
        kcp.key: "change-me"
        kcp.crypt: aes
        kcp.mode: fast2
        kcp.mtu: 1350
        kcp.sndwnd: 1024
        kcp.rcvwnd: 1024
        kcp.datashard: 10
        kcp.parityshard: 3
        kcp.dscp: 0
        kcp.nocomp: true
        kcp.acknodelay: true
        kcp.smuxver: 2
        kcp.sockbuf: 1048576
        kcp.smuxbuf: 1048576
        kcp.streambuf: 524288
        kcp.keepalive: 10
    forwarder:
      nodes:
        - name: minecraft
          addr: 192.168.41.251:25565 # change with your backend IP:Port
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

These examples assume that your backend server accepts PROXY Protocol v2 UDP. If it does not, then add the next component.

### PROXY v2 UDP-to-TCP companion app

GOST's KCP listener uses UDP addresses, so its `forward` handler emits PROXY v2
headers with `DGRAM` transport addresses. TCP-only consumers such as mc-router
may reject those or fail to write their own downstream PROXY header.

`proxyprotov2udp-to-tcp` is a tiny companion TCP proxy that accepts GOST's
PROXY v2 header, rewrites the transport byte from UDP (`DGRAM`) to TCP
(`STREAM`), preserves the address block, and forwards the stream. When the
source address is IPv6, an IPv4-mapped IPv6 destination address is rewritten to
the IPv6 unspecified address (`::`).

It listens on TCP `:25565` and accepts exactly two flags:

- `--forward-to <host[:port]>`: target such as mc-router. Port defaults to
  `25565`.
- `--accept-from <ip-or-cidr>[,<ip-or-cidr>...]`: required source allowlist
  for incoming connections from GOST. A bare IP is treated as a `/32` or
  `/128`.

```bash
docker run -d --name proxyprotov2udp-to-tcp --restart unless-stopped \
  -p 25565:25565 \
  ghcr.io/nathanadhitya/proxyprotov2udp-to-tcp:latest \
  --forward-to 192.168.20.1 \
  --accept-from 192.168.100.0/24,192.168.99.3/32,192.168.88.1
```

Point GOST's forwarder node at this proxy instead of the backend:

```yaml
    forwarder:
      nodes:
        - name: minecraft
          addr: "proxyprotov2udp-to-tcp:25565"
```

Keep mc-router's `-receive-proxy-protocol` and `-use-proxy-protocol` enabled.
If `-trusted-proxies` is used on mc-router, allow the proxy container/host, as
it is now the direct TCP peer. Keep the listener on a private Docker network or
restrict `--accept-from`; do not expose it publicly, because anyone who can
connect can supply a PROXY header.

Build locally with:

```bash
CGO_ENABLED=0 go build -trimpath -o bin/proxyprotov2udp-to-tcp \
  ./cmd/proxyprotov2udp-to-tcp
```

The container image is built for `linux/amd64` and `linux/arm64` by
`.github/workflows/container.yml` and published to GHCR.


## Developer Guide

### Inner Workings TL;DR
1. When the client starts, it listens on 127.0.0.1:25565.
2. Minecraft connects to 127.0.0.1:25565; the client gets the server
   name/domain from the Minecraft handshake.
3. It uses the domain to discover DNS TXT + config from HTTPS.
4. It creates a new tunnel using the supplied config.
5. It forwards the TCP stream through the tunnel with GOST.
6. The server-side GOST forwarder accepts the connection, translates it to TCP
   (and adds Proxy Protocol v2), and forwards it to the backend Minecraft
   server.

### Build

```bash
npm --prefix frontend ci
go run github.com/wailsapp/wails/v3/cmd/wails3@v3.2.0 generate bindings -b -f "-tags=purego,production" ./cmd/mc-gost ./internal/ui
npm --prefix frontend run build

# desktop (Wails, purego UI; CGO disabled)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -tags purego,production -trimpath -o bin/mc-gost-desktop-linux-amd64 ./cmd/mc-gost

CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -tags purego,production -trimpath -ldflags="-H windowsgui" \
  -o bin/mc-gost-desktop-windows-amd64.exe ./cmd/mc-gost

CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 \
  go build -tags purego,production -trimpath -o bin/mc-gost-desktop-darwin-arm64 ./cmd/mc-gost

# headless (pure Go CLI, no Wails; CGO disabled)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -tags headless -trimpath -o bin/mc-gost-headless-linux-amd64 ./cmd/mc-gost

CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -tags headless -trimpath -ldflags="-H windowsgui" \
  -o bin/mc-gost-headless-windows-amd64.exe ./cmd/mc-gost

CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 \
  go build -tags headless -trimpath -o bin/mc-gost-headless-darwin-arm64 ./cmd/mc-gost
```

The frontend build copies static files and generated bindings into
`internal/ui/assets`, which is embedded only in desktop executables. The
headless build imports no Wails, `internal/app`, `internal/ui`, frontend
assets, or desktop settings. `go build` alone works after that copy; the Wails
CLI is only needed when Go service signatures change.

Release targets are Linux, Windows, and macOS on amd64 and arm64, with desktop
and headless variants: 12 raw binaries total. The release also ships one
universal `mc-gost-mod-<tag>.jar` and `checksums.txt`; there are no archives,
installers, or `.app` bundles. Windows and macOS binaries are unsigned for the
first release, so SmartScreen and Gatekeeper may warn; verify the published
SHA-256 checksums.

Mod build and tests (Java 21; the committed wrapper pins Gradle 9.9.4):

```bash
cd mod
./gradlew test
```

Building the mod JAR needs the six headless binaries present first so their
SHA-256 values can be baked into `mc-gost-manifest.properties`:

```bash
repo_root="$(git rev-parse --show-toplevel)"
(cd mod && ./gradlew -Pversion=v0.1.0 -PheadlessDir="$repo_root/dist" assemble)
```

`assemble` runs the JAR metadata/no-dependency check and fails if either loader
metadata, the six checksums, or the pinned HTTPS release URL is invalid.


### Releasing

Releases are built and published by GitHub Actions from semver tags. Push a
tag to start a release:

```bash
git tag v0.1.0
git push origin v0.1.0
```

`.github/workflows/release.yml` validates the tag, runs the full CI gate on the
tagged commit (Go unit/E2E/headless/race/mod tests, vet, staticcheck,
govulncheck, and fuzz smoke), cross-compiles the 12 raw executables, verifies
the headless binary boundaries and smoke behavior, builds the universal mod JAR
with six headless checksums embedded, and publishes a GitHub Release with the
12 binaries, the mod JAR, and `checksums.txt`. Tags with a suffix such as
`v0.1.0-rc.1` are published as prereleases. Re-running the workflow updates the
existing release.

### Doctor

`doctor` is available in the desktop and headless binaries:

```bash
mc-gost-desktop-linux-amd64 doctor mc.example.com
mc-gost-headless-linux-amd64 doctor mc.example.com
```

The doctor checks the hostname, A/AAAA answers, TXT, HTTPS config validation and
redirects, that the tunnel endpoint resolves to a public address, and whether
the system resolver returns loopback for well-known test names. Output is
redacted. Server-side deployment is the operator's responsibility.

On Windows the release binaries use the GUI subsystem. The desktop binary
attaches to the launching console for `doctor`; headless manual runs use
cmd/PowerShell with stderr redirected, and there is no console attach or
log-file fallback.

### Security notes

- The config is trusted only because it arrives over verified HTTPS from the
  same registrable domain as the game hostname.
- DNS TXT is an unauthenticated pointer, not a trust anchor.
- All DNS answers for config and tunnel endpoints are filtered at dial time;
  loopback, private, link-local, CGNAT, multicast, documentation, benchmarking,
  and reserved addresses are rejected.
- The tunnel operator can see and modify game traffic. Real client IPs are
  forwarded with PROXY v2 by design.
- The server should enforce connection/rate limits and a firewall. A public KCP
  key does not prevent unauthorized use. KCP over UDP is inherently exposed to
  DDoS; rate-limit UDP and monitor bandwidth and session counts at the server.
- The mod downloads only HTTPS GitHub release URLs baked into the JAR, verifies
  the baked SHA-256 for the matching `<os>.<arch>` headless binary before
  installing or executing it, and never accepts a download URL from user
  config. A checksum mismatch disables the launch.

### Tests

```bash
go test ./internal/... ./e2e/... ./cmd/proxyprotov2udp-to-tcp
go test -tags headless ./cmd/mc-gost
go test -race ./internal/... ./cmd/proxyprotov2udp-to-tcp
go test -race -tags headless ./cmd/mc-gost
(cd mod && ./gradlew test)
go vet ./...
```

E2E tests are self-contained: real DNS packets, a TLS config server, a GOST
`forward` + `kcp` fixture, PROXY v2 assertions, and mock Minecraft clients.

### Performance harness

`perf/` contains a self-hosted, Podman-based network performance harness. It
compares Cubic TCP, BBR TCP, and the real mc-gost/GOST KCP path under editable
`tc netem` conditions and writes RTT/traffic SVG charts plus a Markdown report.

```bash
./perf/run.sh
```

See `perf/README.md` for the topology, test points, artifacts, and CI example.
It is intentionally not part of the GitHub-hosted workflows.

## License

BSD-3-Clause. See `LICENSE`.
