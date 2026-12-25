package gosttunnel

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"

	gostdialer "github.com/go-gost/core/dialer"
	gostmetadata "github.com/go-gost/core/metadata"
	"github.com/xtaci/kcp-go/v5"
)

// pipeDialer returns one end of an in-memory pipe for each Dial, exposing the
// peer end to the test so payload bytes can flow both ways.
type pipeDialer struct {
	mu    sync.Mutex
	peers []net.Conn
}

func (d *pipeDialer) Init(gostmetadata.Metadata) error { return nil }

func (d *pipeDialer) Dial(ctx context.Context, _ string, _ ...gostdialer.DialOption) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	client, server := net.Pipe()
	d.mu.Lock()
	d.peers = append(d.peers, server)
	d.mu.Unlock()
	return client, nil
}

func (d *pipeDialer) peer(t *testing.T, i int) net.Conn {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	if i >= len(d.peers) {
		t.Fatalf("pipeDialer has %d peers, want index %d", len(d.peers), i)
	}
	return d.peers[i]
}

func TestStatsStreamsBytesAndSessions(t *testing.T) {
	r := newRig(t, Options{})
	pd := &pipeDialer{}
	r.m.newDialer = func(gostmetadata.Metadata) (gostdialer.Dialer, error) { return pd, nil }
	cfg := testConfig(t, "stats.example.com")

	initial := r.m.Stats()
	if initial.Generations != 0 || initial.Healthy != 0 || initial.ActiveStreams != 0 ||
		initial.TotalStreams != 0 || initial.DialAttempts != 0 || len(initial.Sessions) != 0 {
		t.Fatalf("initial stats = %+v, want zero values", initial)
	}
	if initial.Sessions == nil {
		t.Fatal("initial Sessions is nil, want non-nil slice")
	}

	conn, err := r.m.Dial(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}

	st := r.m.Stats()
	if st.Generations != 1 || st.Healthy != 1 || st.Opening != 0 || st.Tainted != 0 {
		t.Fatalf("generation stats = %+v", st)
	}
	if st.ActiveStreams != 1 || st.TotalStreams != 1 || st.TotalGenerations != 1 {
		t.Fatalf("stream/generation totals = %+v", st)
	}
	if st.DialAttempts != 1 || st.DialFailures != 0 {
		t.Fatalf("dial stats = %+v", st)
	}
	if st.LastDialMs < 0 || st.AvgDialMs < 0 {
		t.Fatalf("dial latency = last %v avg %v", st.LastDialMs, st.AvgDialMs)
	}
	if len(st.Sessions) != 1 {
		t.Fatalf("sessions = %+v, want 1", st.Sessions)
	}
	sess := st.Sessions[0]
	if sess.Generation != 1 || sess.Endpoint != net.JoinHostPort(cfg.Host, "8443") ||
		sess.State != "healthy" || sess.Streams != 1 {
		t.Fatalf("session = %+v", sess)
	}

	peer := pd.peer(t, 0)
	writeDone := make(chan error, 1)
	go func() {
		_, err := peer.Write([]byte("hello"))
		writeDone <- err
	}()
	down := make([]byte, 5)
	if _, err := io.ReadFull(conn, down); err != nil {
		t.Fatalf("read down: %v", err)
	}
	if err := <-writeDone; err != nil {
		t.Fatalf("peer write: %v", err)
	}

	readDone := make(chan error, 1)
	go func() {
		buf := make([]byte, 3)
		_, err := io.ReadFull(peer, buf)
		readDone <- err
	}()
	if _, err := conn.Write([]byte("abc")); err != nil {
		t.Fatalf("write up: %v", err)
	}
	if err := <-readDone; err != nil {
		t.Fatalf("peer read: %v", err)
	}

	st = r.m.Stats()
	if st.UpBytes != 3 || st.DownBytes != 5 {
		t.Fatalf("payload bytes = up %d down %d, want 3/5", st.UpBytes, st.DownBytes)
	}
	if st.Sessions[0].UpBytes != 3 || st.Sessions[0].DownBytes != 5 {
		t.Fatalf("session bytes = %+v", st.Sessions[0])
	}

	if err := conn.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	st = r.m.Stats()
	if st.ActiveStreams != 0 {
		t.Fatalf("active streams after Close = %d, want 0", st.ActiveStreams)
	}
	if st.UpBytes != 3 || st.DownBytes != 5 {
		t.Fatalf("totals lost after Close: up %d down %d", st.UpBytes, st.DownBytes)
	}
	// A healthy idle generation stays cached with zero active streams.
	if st.Generations != 1 || len(st.Sessions) != 1 || st.Sessions[0].Streams != 0 {
		t.Fatalf("cached generation after Close = %+v", st)
	}
}

func TestStatsTaintsAndDialFailures(t *testing.T) {
	r := newRig(t, Options{})
	cfg := testConfig(t, "stats-taint.example.com")

	r.factory.plans = []fakePlan{{fail: true}, {fail: true}}
	if _, err := r.m.Dial(context.Background(), cfg); err == nil {
		t.Fatal("Dial succeeded with both attempts failing")
	}
	st := r.m.Stats()
	if st.DialAttempts != 1 || st.DialFailures != 1 {
		t.Fatalf("dial stats after failure = %+v", st)
	}
	if st.Generations != 0 || st.TotalGenerations != 2 || len(st.Sessions) != 0 {
		t.Fatalf("generation stats after failure = %+v", st)
	}
	if st.Taints != 0 {
		t.Fatalf("taints after init failure = %d, want 0", st.Taints)
	}

	r.factory.plans = []fakePlan{{}}
	conn, err := r.m.Dial(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	stream := r.factory.dialer(t, r.factory.count()-1).lastStream(t)
	stream.setReadError(errors.New("simulated NAT blackhole"))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("expected read error")
	}

	st = r.m.Stats()
	if st.Tainted != 1 || st.Healthy != 0 || st.Taints != 1 {
		t.Fatalf("tainted stats = %+v", st)
	}
	if st.ActiveStreams != 1 {
		t.Fatalf("active streams while tainted stream drains = %d, want 1", st.ActiveStreams)
	}
	if len(st.Sessions) != 1 || st.Sessions[0].State != "tainted" {
		t.Fatalf("tainted session = %+v", st.Sessions)
	}

	conn.Close()
	st = r.m.Stats()
	if st.Generations != 0 || st.Tainted != 0 || st.ActiveStreams != 0 {
		t.Fatalf("stats after draining tainted stream = %+v", st)
	}
	if st.Taints != 1 || st.DialAttempts != 2 || st.DialFailures != 1 {
		t.Fatalf("cumulative stats after drain = %+v", st)
	}
}

func TestKCPStatsCopy(t *testing.T) {
	in := &kcp.Snmp{
		BytesSent:        1,
		BytesReceived:    2,
		InBytes:          3,
		OutBytes:         4,
		InPkts:           5,
		OutPkts:          6,
		InSegs:           7,
		OutSegs:          8,
		RetransSegs:      9,
		FastRetransSegs:  10,
		EarlyRetransSegs: 11,
		LostSegs:         12,
		RepeatSegs:       13,
		FECRecovered:     14,
		FECErrs:          15,
		CurrEstab:        16,
		ActiveOpens:      17,
		InErrs:           18,
		KCPInErrors:      19,
		InCsumErrors:     20,
	}
	want := KCPStats{
		BytesSent:        1,
		BytesReceived:    2,
		InBytes:          3,
		OutBytes:         4,
		InPkts:           5,
		OutPkts:          6,
		InSegs:           7,
		OutSegs:          8,
		RetransSegs:      9,
		FastRetransSegs:  10,
		EarlyRetransSegs: 11,
		LostSegs:         12,
		RepeatSegs:       13,
		FECRecovered:     14,
		FECErrs:          15,
		CurrEstab:        16,
		ActiveOpens:      17,
		InErrs:           18,
		KCPInErrors:      19,
		InCsumErrors:     20,
	}
	if got := kcpStatsFrom(in); got != want {
		t.Fatalf("kcpStatsFrom = %+v, want %+v", got, want)
	}
	if got := kcpStatsFrom(nil); got != (KCPStats{}) {
		t.Fatalf("kcpStatsFrom(nil) = %+v, want zero", got)
	}
}
