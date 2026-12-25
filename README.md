# mc-gost

mc-gost is a desktop Minecraft Java reverse proxy. It listens on
`127.0.0.1:25565`, reads the Minecraft handshake to find the requested
hostname, discovers a small JSON config through DNS TXT + HTTPS, and forwards
the raw TCP stream through a GOST `forward` connector over KCP. The server-side
GOST forwarder sends HAProxy PROXY protocol v2 to the real Minecraft server.

The only transport is GOST `forward` over KCP. The client never chooses the
server-side target. The KCP key is public; it obfuscates traffic and is not
authentication.

## Requirements

- Linux: GTK4 and WebKitGTK 6.0 at runtime. GTK3 is not supported.
- Windows: WebView2 runtime (normally preinstalled on Windows 10/11).
- Clients connect with a DNS A record pointing at `127.0.0.1`.

There is no installer, no auto-start, and no tray icon. Minimizing keeps the
proxy running; closing the window quits it.

## Build

```bash
npm --prefix frontend ci
go run github.com/wailsapp/wails/v3/cmd/wails3@v3.2.0 generate bindings -b -f "-tags=purego,production" ./cmd/mc-gost ./internal/ui
npm --prefix frontend run build

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -tags purego,production -trimpath -o bin/mc-gost ./cmd/mc-gost

CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -tags purego,production -trimpath -ldflags="-H windowsgui" \
  -o bin/mc-gost.exe ./cmd/mc-gost
```

The frontend build copies static files and generated bindings into
`internal/ui/assets`, which is embedded in the executable. `go build` alone
works after that copy; the Wails CLI is only needed when Go service signatures
change.

Release targets are Linux amd64/arm64 and Windows amd64/arm64. macOS is not a
release target. Windows binaries are unsigned for the first release, so
SmartScreen may warn on first launch; verify the published SHA-256 checksums.

## Run

1. Start mc-gost. It binds `127.0.0.1:25565` and shows "Waiting".
2. Connect Minecraft to the published subdomain.
3. The first status ping may show `mc-gost: connecting...` while discovery runs.
4. Status pings are throttled; login and transfer connections are not.
5. The Stats panel shows live payload and KCP wire throughput, retransmits, and
   cached tunnel sessions. Counters are local only and are never sent anywhere.

If the listener port is busy, change it in Settings and save. The app keeps the
window open and shows the bind error.

## DNS and config contract

```text
*.mc.example.com.     60 IN A    127.0.0.1
mc.example.com.       60 IN TXT  "gost=https://config.example.com/mc-gost/config.json;"
config.example.com.   60 IN A    203.0.113.10   ; must be public
```

- TXT contains only `gost=https://...;`. It never contains the config or key.
- The config URL must be HTTPS on port 443, on the same registrable domain as
  the game hostname. Redirects are allowed up to three hops and revalidated at
  every hop.
- The config host and tunnel endpoint must resolve to public addresses. Do not
  put them under a wildcard A record that points at `127.0.0.1`.
- Game hosts are A-only. SRV is unsupported for v1.

Example config:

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

`version`, `host`, `port`, `crypt`, `key`, `datashard`, `parityshard`,
`nocomp`, `smuxver`, and `mode` are server-authoritative. The UI can override
only `mtu`, `sndwnd`, `rcvwnd`, `nodelay`, `interval`, `resend`, `nc`,
`acknodelay`, and `dscp`, and those values are clamped.

## Server setup (Docker)

The server runs GOST v3.x with a KCP listener and a `forward` handler. The
forwarder target is fixed; the upstream must accept PROXY protocol v2 from the
GOST host.

`config.yaml`:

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
          addr: 10.0.0.10:25565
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

Set the KCP `key` in both layers, the same KCP values in the JSON config
served over HTTPS, and `forwarder.nodes[0].addr` to the real Minecraft server.

Run it with UDP 8443 published:

```bash
docker run -d --name gost-mc --restart unless-stopped \
  -p 8443:8443/udp \
  -v "$PWD/config.yaml:/etc/gost/config.yaml:ro" \
  gogost/gost:3.3.3 -C /etc/gost/config.yaml
```

Also:

- Open UDP 8443 in the host firewall and rate-limit UDP; the KCP key is not
  authentication.
- Restrict the Minecraft server port to the GOST container's source address so
  PROXY v2 source addresses cannot be spoofed.
- If you change the key or other KCP values, update both `kcp.config` and the
  flat `kcp.*` fields to match.

### PROXY v2 UDP-to-TCP companion app

GOST's KCP listener uses UDP addresses, so its `forward` handler emits PROXY v2
headers with `DGRAM` transport addresses. TCP-only consumers such as mc-router
may reject those or fail to write their own downstream PROXY header.

`proxyprotov2udp-to-tcp` is a tiny companion TCP proxy that accepts GOST's
PROXY v2 header, rewrites the transport byte from UDP (`DGRAM`) to TCP
(`STREAM`) while preserving the address block, and forwards the stream.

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

## Doctor

```bash
mc-gost doctor mc.example.com
```

The doctor checks the hostname, A/AAAA answers, TXT, HTTPS config validation and
redirects, that the tunnel endpoint resolves to a public address, and whether
the system resolver returns loopback for well-known test names. Output is
redacted. Server-side deployment is the operator's responsibility.

On Windows the release binary uses the GUI subsystem. The `doctor` command
attaches to the launching console automatically; if no console is available,
use the Doctor panel in the app.

## Security notes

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

## Tests

```bash
go test ./internal/... ./e2e/... ./cmd/proxyprotov2udp-to-tcp
go test -race ./internal/... ./cmd/proxyprotov2udp-to-tcp
go vet ./...
```

E2E tests are self-contained: real DNS packets, a TLS config server, a GOST
`forward` + `kcp` fixture, PROXY v2 assertions, and mock Minecraft clients.

## Performance harness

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
