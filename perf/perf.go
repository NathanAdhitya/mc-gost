// Package perf is a synthetic, self-hosted Linux performance harness for
// mc-gost. It compares a direct Minecraft-style TCP connection with the real
// mc-gost proxy + GOST KCP tunnel under controlled netem conditions.
//
// It is deliberately not part of the GitHub-hosted CI: it needs root, network
// namespaces, veth pairs, and tc/netem. Run it on a dedicated Linux host.
package perf

import (
	"fmt"
	"strings"
	"time"

	"mc-gost/internal/config"
)

// Mode is one side of the comparison. Plain modes embed the Linux TCP
// congestion-control algorithm; KCP is UDP and is unaffected by it.
type Mode string

const (
	ModeKCP Mode = "kcp"
)

// PlainMode returns the plain-TCP mode for a congestion-control algorithm.
func PlainMode(cc string) Mode { return Mode("plain-" + cc) }

// IsPlain reports whether the mode is a direct TCP comparison.
func (m Mode) IsPlain() bool { return strings.HasPrefix(string(m), "plain-") }

// TCPCC returns the congestion-control algorithm for a plain mode.
func (m Mode) TCPCC() string {
	return strings.TrimPrefix(string(m), "plain-")
}

// Label is the chart/table display name.
func (m Mode) Label() string {
	if m == ModeKCP {
		return "kcp"
	}
	return m.TCPCC() + " TCP"
}

// DefaultTCPCCs is the Cubic-vs-BBR comparison.
var DefaultTCPCCs = []string{"cubic", "bbr"}

const (
	defaultKey    = "mc-gost-perf-key"
	defaultTunnel = 18443
)

// Condition is one emulated WAN condition. RTTMs is the target round-trip
// latency. Netem applies RTT/2 in each direction. LossPct is split across the
// two directions. JitterMs is applied per direction. Label is the short
// human-readable name shown in charts and reports.
type Condition struct {
	ID       string  `json:"id"`
	Label    string  `json:"label"`
	LossPct  float64 `json:"lossPct"`
	RTTMs    int     `json:"rttMs"`
	JitterMs int     `json:"jitterMs"`
}

// Conditions are the editable test points. Add, remove, or change entries;
// IDs must be unique and labels are used directly in charts and reports.
var Conditions = []Condition{
	{ID: "S1", Label: "ideal", LossPct: 0, RTTMs: 30, JitterMs: 0},
	{ID: "S2", Label: "minor loss", LossPct: 1, RTTMs: 30, JitterMs: 5},
	{ID: "S3", Label: "same country", LossPct: 0, RTTMs: 60, JitterMs: 10},
	{ID: "S4", Label: "same country minor loss", LossPct: 2, RTTMs: 60, JitterMs: 30},
	{ID: "S5", Label: "same country lossy", LossPct: 8, RTTMs: 60, JitterMs: 30},
	{ID: "S6", Label: "you're on a plane (air to ground)", LossPct: 3, RTTMs: 150, JitterMs: 50},
	{ID: "S7", Label: "down under simulator", LossPct: 8, RTTMs: 250, JitterMs: 30},
	{ID: "S8", Label: "someone is chopping down the cell tower", LossPct: 10, RTTMs: 300, JitterMs: 100},
}

// Title is the full report label: ID, human label, and numeric conditions.
func (c Condition) Title() string {
	return fmt.Sprintf("%s · %s · %.3g%% / %dms / %dms", c.ID, c.Label, c.LossPct, c.RTTMs, c.JitterMs)
}

// ConditionByID returns the condition or false.
func ConditionByID(id string) (Condition, bool) {
	for _, c := range Conditions {
		if c.ID == id {
			return c, true
		}
	}
	return Condition{}, false
}

// ClientResult is written by the client child process.
type ClientResult struct {
	Condition    string    `json:"condition"`
	Mode         string    `json:"mode"`
	Repetition   int       `json:"repetition"`
	RTTsMs       []float64 `json:"rttsMs"`
	MissedPings  int       `json:"missedPings"`
	AppBytesSent int64     `json:"appBytesSent"`
	AppBytesRecv int64     `json:"appBytesRecv"`
	DurationMs   int64     `json:"durationMs"`
	Error        string    `json:"error,omitempty"`
}

// RunResult is one client result plus the veth wire bytes measured by the
// orchestrator.
type RunResult struct {
	ClientResult
	WireBytes int64 `json:"wireBytes"`
}

// Workload describes the synthetic Minecraft-style traffic.
type Workload struct {
	Duration       time.Duration
	PingInterval   time.Duration
	ClientChunk    int
	ServerChunk    int
	ClientBytesSec int
	ServerBytesSec int
}

// DefaultWorkload is a constant 2 Mbps total application load: 0.5 Mbps
// upstream and 1.5 Mbps downstream. Minecraft chunk loading can burst well
// above this; 2 Mbps is a deliberately sustained interactive/chunkload mix.
func DefaultWorkload() Workload {
	return Workload{
		Duration:       10 * time.Second,
		PingInterval:   250 * time.Millisecond,
		ClientChunk:    1024,
		ServerChunk:    4096,
		ClientBytesSec: 62_500,  // 500 kbit/s
		ServerBytesSec: 187_500, // 1.5 Mbit/s
	}
}

// Validate reports obviously bad workload values.
func (w Workload) Validate() error {
	if w.Duration < time.Second {
		return fmt.Errorf("duration must be at least 1s")
	}
	if w.PingInterval <= 0 || w.PingInterval > w.Duration {
		return fmt.Errorf("ping interval must be between 0 and duration")
	}
	if w.ClientChunk <= 0 || w.ServerChunk <= 0 {
		return fmt.Errorf("chunk sizes must be positive")
	}
	if w.ClientBytesSec < 0 || w.ServerBytesSec < 0 {
		return fmt.Errorf("byte rates must not be negative")
	}
	return nil
}

// KCPConfig builds a representative server-authoritative KCP config. Host is
// an IP literal so the child processes need no DNS; the perf harness bypasses
// the public-IP dialer with its test dial seam, as the real app does not.
func KCPConfig(host string, port int, key string, fecData, fecParity int) config.Config {
	if key == "" {
		key = defaultKey
	}
	return config.Config{
		Version:     1,
		Host:        host,
		Port:        port,
		Crypt:       "aes",
		Key:         key,
		DataShard:   fecData,
		ParityShard: fecParity,
		NoComp:      true,
		SmuxVer:     1,
		Mode:        "fast",
		MTU:         1350,
		SndWnd:      1024,
		RcvWnd:      1024,
		NoDelay:     0,
		Interval:    30,
		Resend:      2,
		NC:          1,
		AckNoDelay:  false,
		DSCP:        0,
	}
}
