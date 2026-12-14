# mc-gost performance harness

This is a self-contained, synthetic comparison of:

- **plain** — a Minecraft-style TCP client directly to a mock server, and
- **kcp** — the real `internal/proxy` + `internal/gosttunnel` client through the
  real GOST `forward` + `kcp` fixture to the same mock server.

It emulates WAN conditions with Linux `tc netem`, exercises keepalive-style RTT
and bidirectional gameplay/chunk traffic, measures wire bytes, and writes SVG
charts plus a Markdown report.

It is intentionally **not** part of the GitHub-hosted CI. It needs privileged
container capabilities for network namespaces and netem, and may be noisy on
shared runners. Run it on a dedicated Linux host or a self-hosted runner.

## Quick start (Podman)

Requirements:

- Linux with Podman and `podman-compose`
- rootless or rootful Podman
- a host kernel with `netem` available (standard for modern distros)

The service is privileged because nested network namespaces, veth pairs, and
netem require it. It uses `network_mode: none` and only bind-mounts the results
directory. Run it only against trusted repository code.

```bash
./perf/run.sh
```

This builds the image and runs all current conditions, three repetitions each.
The
results are written to `perf/results/`.

Quick smoke run:

```bash
PERF_REPS=1 PERF_DURATION=3s PERF_SCENARIOS=S1 ./perf/run.sh
```

Serial, lowest-noise run:

```bash
PERF_PARALLEL=1 ./perf/run.sh
```

`PERF_PARALLEL` defaults to 0 (all selected scenarios at once).

For a local functional check without Podman or root (no netem, loopback only):

```bash
go run ./perf/cmd/perf run -netem=false -reps 1 -duration 2s -scenarios S1 -out /tmp/mc-gost-perf-smoke
```

On a dedicated Linux host, the harness can also run directly as root:

```bash
go build -o bin/mc-gost-perf ./perf/cmd/perf
sudo bin/mc-gost-perf run -out perf/results
```

Or without the wrapper:

```bash
cd perf
podman-compose up --build --force-recreate --abort-on-container-exit
```

Artifacts:

```text
perf/results/
  report.md              full report with tables and chart links
  summary.md             compact CI/job-summary table
  data.json              raw per-run client + wire results
  rtt-median.svg         grouped median RTT
  rtt-p95.svg            grouped p95 RTT
  rtt-s1.svg ... rtt-s6.svg
  traffic-wire.svg       wire MiB per run
  traffic-overhead.svg   wire/app ratio
  throughput.svg         application KiB/s
  logs/                  per-role logs and raw client JSON
```

Each grouped bar has its value printed above it; exact medians/p95 and full
precision remain in `report.md` and `data.json`.

## Test points

`ping` is the target round-trip latency. Netem applies `ping/2` in each
direction. Loss is split as half per direction. Jitter is applied per direction.

| ID | Loss | Ping | Jitter | Label |
|---|---:|---:|---:|---|
| S1 | 0% | 30 ms | 0 ms | ideal |
| S2 | 1% | 30 ms | 5 ms | minor loss |
| S3 | 0% | 60 ms | 10 ms | same country |
| S4 | 2% | 60 ms | 30 ms | same country minor loss |
| S5 | 8% | 60 ms | 30 ms | same country lossy |
| S6 | 3% | 150 ms | 50 ms | you're on a plane (air to ground) |
| S7 | 8% | 250 ms | 30 ms | down under simulator |
| S8 | 10% | 300 ms | 100 ms | someone is chopping down the cell tower |

The `Label` strings, IDs, loss, ping, and jitter live in `perf.go`
(`Conditions`) and are shown in charts and reports.

## TCP congestion control

The plain path runs twice by default:

- **Cubic TCP**
- **BBR TCP**
- **GOST KCP** — included as the transport comparison; KCP is UDP, so TCP
  congestion control does not apply to it.

Select algorithms with:

```bash
PERF_TCP_CC=cubic,bbr ./perf/run.sh   # default
PERF_TCP_CC=cubic ./perf/run.sh      # one plain series
```

BBR must be available in the kernel:

```bash
cat /proc/sys/net/ipv4/tcp_available_congestion_control
sudo modprobe tcp_bbr   # if bbr is missing
```

## Loss patterns

`bursty` is the default: netem loss correlation clusters drops into bursts
instead of independent losses. Set `random` for constant statistical loss:

```bash
PERF_LOSS_MODEL=bursty PERF_LOSS_CORRELATION=75 ./perf/run.sh   # default
PERF_LOSS_MODEL=random ./perf/run.sh
```

The configured loss percentage is still split per direction, and the
correlation is applied per direction. The model and correlation are recorded in
every chart and report.

## Topology

```text
             client-side namespace A                  server-side namespace B
 ┌─────────────────────────────────────┐   ┌────────────────────────────────────┐
 │  plain: mock client ────────────────┼───┼─► mock server                      │
 │                                     │   │                                    │
 │  kcp:  mock client ─► mc-gost proxy │   │  GOST forward+kcp ─► mock upstream │
 │                         │           │   │          ▲                         │
 │                         └─ KCP UDP ─┼───┼──────────┘                         │
 └─────────────────────────────────────┘   └────────────────────────────────────┘
                         veth + tc netem on both directions
```

The client/proxy and GOST/upstream local hops are loopback inside their
namespaces. Only the WAN path crosses the impaired veth pair, which keeps the
comparison meaningful.

The GOST fixture sends PROXY v2; the mock upstream consumes and validates the
header before reading Minecraft frames.

## Workload

- Modern handshake + Login Start (state 2), protocol 763.
- Keepalive-style ping/pong every 250 ms. RTT is measured at the client around
  the full application round trip, which is the closest synthetic analogue to
  the latency number a Minecraft client shows.
- Bidirectional framed traffic at a constant **2 Mbps total**: 0.5 Mbps
  client→server and 1.5 Mbps server→client. Minecraft chunk loading can burst
  well above this (up to ~5 Mbps for one client); 2 Mbps is a sustained
  interactive/chunkload load. Data payloads are pseudo-random so KCP stream
  compression cannot game the traffic comparison.
- Default duration 10 s; three repetitions per condition and mode.
- Scenarios run in parallel by default: one isolated network-namespace pair per
  worker. Use `-parallel 1` for the lowest-noise release numbers. The report
  records the actual parallelism.

Every SVG chart and the Markdown report includes the short commit hash, commit
datetime, workload rates, duration, repetitions, parallelism, TCP algorithms,
loss model/correlation, FEC, nocomp, MTU, and whether netem was active.

Tune with environment variables:

```bash
PERF_REPS=5 PERF_DURATION=20s PERF_SCENARIOS=S1,S3,S6 ./perf/run.sh
PERF_TCP_CC=cubic,bbr ./perf/run.sh
PERF_LOSS_MODEL=bursty PERF_LOSS_CORRELATION=75 ./perf/run.sh
PERF_LOSS_MODEL=random ./perf/run.sh
```

`PERF_PARALLEL=0` (the default) runs all selected scenarios at once;
`PERF_PARALLEL=1` is serial.

For custom KCP/FEC flags, run the container directly:

```bash
cd perf
podman-compose build
podman-compose run --rm perf run -out /out -scenarios S1 -reps 1 -duration 5s \
  -fec-data 10 -fec-parity 3
```

## Metrics and caveats

- **RTT**: client-measured application ping/pong; median and p95 across samples
  and repetitions. Missed pings are counted separately.
- **app**: framed payload bytes at the client, both directions.
- **wire**: sum of `tx_bytes` on both veth interfaces. This includes TCP/UDP/IP,
  retransmissions, KCP FEC, and KCP/smux overhead.
- **overhead**: wire/app.
- **throughput**: application bytes divided by workload duration.

This is a synthetic workload, not a real Minecraft client. Netem is a
statistical model and does not reproduce every carrier, middlebox, or Wi-Fi
failure. Discovery/TLS config setup is excluded (the proxy uses a static
config), so the numbers measure the connection/tunnel data path. Use the output
for relative comparisons and regression tracking, not as an absolute promise.
Run on an otherwise idle host and keep the Podman version, kernel, KCP FEC, and
workload settings fixed when comparing runs.

KCP defaults: `mode: fast`, AES, FEC 10/3, smux v1, MTU 1350, `nocomp: true`
(perf-only, so repetitive synthetic frames are not compressed), and pseudo-random
data payloads. Plain uses the same workload over TCP. The server-side KCP key is
a public perf-only value.

## CI integration (optional)

The harness does not modify the repository's GitHub workflows. On a separate
self-hosted Linux machine or CI runner, run the wrapper and publish the files.
See `perf/ci-example.yml` (example only; self-hosted runner required):

```yaml
- run: ./perf/run.sh
- uses: actions/upload-artifact@v4
  with:
    name: mc-gost-perf
    path: perf/results/
- run: cat perf/results/summary.md >> "$GITHUB_STEP_SUMMARY"
```

`summary.md` is also appended automatically when `GITHUB_STEP_SUMMARY` is set
inside the harness process, but the wrapper/shell example above is the simplest
way to surface it.

Do not run this job on GitHub-hosted runners; it requires privileged networking
and is intentionally isolated from the normal CI billing path.

## Troubleshooting

- `netem mode needs root` — the compose service must be privileged; check
  Podman's `privileged` support.
- `mount of /sys failed` from `ip netns exec` — the harness uses `nsenter`
  instead; make sure the runtime image has `util-linux`.
- No output / permission denied on results — ensure `perf/results` exists and
  the Podman user can write it. SELinux users get the `:Z` mount flag in the
  Compose file. Rootful Podman may leave root-owned result files; rootless
  Podman is recommended.
- High variance — pin CPU frequency where possible, close other workloads, and
  use more repetitions. Cgroup CPU limits affect both paths.
