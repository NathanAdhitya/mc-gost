package proxy

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mc-gost/internal/config"
	"mc-gost/internal/mcproto"
	"mc-gost/internal/testutil"
)

func waitTunnel(t *testing.T, tun *fakeTunnels) net.Conn {
	t.Helper()
	select {
	case up := <-tun.queue:
		t.Cleanup(func() { _ = up.Close() })
		return up
	case <-time.After(2 * time.Second):
		t.Fatal("tunnel not dialed")
		return nil
	}
}

func readExact(t *testing.T, r io.Reader, want []byte) {
	t.Helper()
	_ = r.(net.Conn).SetReadDeadline(time.Now().Add(2 * time.Second))
	got := make([]byte, len(want))
	if _, err := io.ReadFull(r, got); err != nil {
		t.Fatalf("read %d bytes: %v", len(want), err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("bytes differ:\n got %x\nwant %x", got, want)
	}
}

func expectNoMoreData(t *testing.T, r io.Reader) {
	t.Helper()
	conn := r.(net.Conn)
	_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	var one [1]byte
	n, err := conn.Read(one[:])
	if n > 0 {
		t.Fatal("received duplicated replay bytes")
	}
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("extra read returned %v, want timeout", err)
	}
	_ = conn.SetReadDeadline(time.Time{})
}

func expectClosed(t *testing.T, conn net.Conn) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	var one [1]byte
	n, err := conn.Read(one[:])
	if n > 0 || err == nil {
		t.Fatalf("connection stayed open (n=%d, err=%v)", n, err)
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Fatal("connection was not closed")
	}
}

func writeFragmented(t *testing.T, w io.Writer, data []byte) {
	t.Helper()
	for i, b := range data {
		if _, err := w.Write([]byte{b}); err != nil {
			t.Fatalf("write byte %d: %v", i, err)
		}
		time.Sleep(250 * time.Microsecond)
	}
}

func TestStatusReplaysHandshakeAndRequestExactly(t *testing.T) {
	cfg := testConfig()
	disc := &fakeDiscovery{cached: &cfg}
	tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
	s := startTestServer(t, Options{Discovery: disc, Tunnels: tun})

	client := dialServer(t, s)
	defer client.Close()

	handshake := testutil.Handshake("mc.example.com", 778, 1)
	request := testutil.StatusRequest()
	marker := testutil.Frame([]byte{0x01, 9, 8, 7, 6, 5, 4, 3, 2})
	all := append(append(append([]byte{}, handshake...), request...), marker...)
	if _, err := client.Write(all); err != nil {
		t.Fatal(err)
	}

	upstream := waitTunnel(t, tun)
	readExact(t, upstream, all)
	expectNoMoreData(t, upstream)
}

func TestFragmentedWritesReplayExactly(t *testing.T) {
	marker := []byte("after-fragmented-handshake")
	for _, tc := range []struct {
		name  string
		state int32
		tail  []byte
	}{
		{
			name:  "login",
			state: 2,
			tail:  marker,
		},
		{
			name:  "status",
			state: 1,
			tail:  append(testutil.StatusRequest(), marker...),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			disc := &fakeDiscovery{cached: &cfg}
			tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
			s := startTestServer(t, Options{Discovery: disc, Tunnels: tun})

			client := dialServer(t, s)
			defer client.Close()

			handshake := testutil.Handshake("mc.example.com", 778, tc.state)
			all := append(append([]byte{}, handshake...), tc.tail...)
			writeFragmented(t, client, all)

			upstream := waitTunnel(t, tun)
			readExact(t, upstream, all)
			expectNoMoreData(t, upstream)
		})
	}
}

func TestTransferReplaysHandshakeExactly(t *testing.T) {
	cfg := testConfig()
	disc := &fakeDiscovery{cached: &cfg}
	tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
	s := startTestServer(t, Options{Discovery: disc, Tunnels: tun})

	client := dialServer(t, s)
	defer client.Close()

	handshake := testutil.Handshake("mc.example.com", 778, 3)
	marker := []byte("after-transfer-handshake")
	all := append(append([]byte{}, handshake...), marker...)
	if _, err := client.Write(all); err != nil {
		t.Fatal(err)
	}

	upstream := waitTunnel(t, tun)
	readExact(t, upstream, all)
	expectNoMoreData(t, upstream)
}

func Test254ByteFE01ModernHandshakeReplay(t *testing.T) {
	host := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." +
		strings.Repeat("c", 63) + "." + strings.Repeat("d", 50) + ".com"

	for _, tc := range []struct {
		name  string
		state int32
		tail  []byte
	}{
		{name: "login", state: 2, tail: []byte("after-fe01-login")},
		{name: "status", state: 1, tail: append(testutil.StatusRequest(), []byte("after-fe01-status")...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			disc := &fakeDiscovery{cached: &cfg}
			tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
			s := startTestServer(t, Options{Discovery: disc, Tunnels: tun})

			client := dialServer(t, s)
			defer client.Close()

			handshake := testutil.Handshake(host, 763, tc.state)
			if len(handshake) != 256 || handshake[0] != 0xfe || handshake[1] != 0x01 || handshake[2] != 0x00 {
				t.Fatalf("FE 01 fixture is %d bytes with prefix %x", len(handshake), handshake[:3])
			}
			all := append(append([]byte{}, handshake...), tc.tail...)
			if _, err := client.Write(all); err != nil {
				t.Fatal(err)
			}

			upstream := waitTunnel(t, tun)
			readExact(t, upstream, all)
			expectNoMoreData(t, upstream)
		})
	}
}

func TestHandshakeFrameAndVarIntFailures(t *testing.T) {
	tests := []struct {
		name string
		data []byte
	}{
		{name: "zero frame length", data: []byte{0x00, 0x00, 0x00}},
		{name: "negative frame length", data: mcproto.AppendVarInt(nil, -1)},
		{name: "frame length varint too long", data: []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0x01}},
		{name: "frame length above cap", data: append(mcproto.AppendVarInt(nil, mcproto.MaxFrame+1), 0x00)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
			s := startTestServer(t, Options{Discovery: &fakeDiscovery{cached: ptrConfig(testConfig())}, Tunnels: tun})
			client := dialServer(t, s)
			defer client.Close()

			if _, err := client.Write(tc.data); err != nil {
				t.Fatal(err)
			}
			expectClosed(t, client)
			if got := tun.dials.Load(); got != 0 {
				t.Fatalf("tunnel dials = %d, want 0", got)
			}
		})
	}
}

func TestStatusRequestFrameFailures(t *testing.T) {
	tests := []struct {
		name string
		data []byte
	}{
		{name: "zero frame length", data: []byte{0x00}},
		{name: "negative frame length", data: mcproto.AppendVarInt(nil, -1)},
		{name: "frame length varint too long", data: []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0x00}},
		{name: "frame length above limit", data: testutil.Frame(make([]byte, maxStatusRequestPayload+1))},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
			s := startTestServer(t, Options{Discovery: &fakeDiscovery{cached: ptrConfig(testConfig())}, Tunnels: tun})
			client := dialServer(t, s)
			defer client.Close()

			data := append(append([]byte{}, testutil.Handshake("mc.example.com", 778, 1)...), tc.data...)
			if _, err := client.Write(data); err != nil {
				t.Fatal(err)
			}
			expectClosed(t, client)
			if got := tun.dials.Load(); got != 0 {
				t.Fatalf("tunnel dials = %d, want 0", got)
			}
		})
	}
}

func TestBuildReplay(t *testing.T) {
	handshake := []byte("handshake-bytes")
	request := []byte("status-request")
	got, err := buildReplay(handshake, request)
	if err != nil {
		t.Fatalf("buildReplay: %v", err)
	}
	want := append(append([]byte{}, handshake...), request...)
	if !bytes.Equal(got, want) {
		t.Fatalf("buildReplay = %x, want %x", got, want)
	}

	got, err = buildReplay(handshake, nil)
	if err != nil || !bytes.Equal(got, handshake) {
		t.Fatalf("buildReplay without request = %x, %v", got, err)
	}

	full := make([]byte, maxReplayBytes)
	got, err = buildReplay(full[:mcproto.MaxHandshakeBytes], full[mcproto.MaxHandshakeBytes:])
	if err != nil {
		t.Fatalf("buildReplay at limit: %v", err)
	}
	if len(got) != maxReplayBytes || !bytes.Equal(got, full) {
		t.Fatalf("buildReplay at limit returned %d bytes", len(got))
	}

	over := make([]byte, maxReplayBytes+1)
	if replay, err := buildReplay(over[:mcproto.MaxHandshakeBytes], over[mcproto.MaxHandshakeBytes:]); err == nil || replay != nil {
		t.Fatalf("buildReplay over limit = %x, %v", replay, err)
	}
	if replay, err := buildReplay(over, nil); err == nil || replay != nil {
		t.Fatalf("buildReplay oversized handshake = %x, %v", replay, err)
	}
}

func TestSyntheticStatusAndPongNotForwarded(t *testing.T) {
	release := make(chan struct{})
	disc := &fakeDiscovery{
		get: func(ctx context.Context, _, _ string) (config.Config, error) {
			select {
			case <-release:
				return config.Config{}, errors.New("offline")
			case <-ctx.Done():
				return config.Config{}, ctx.Err()
			}
		},
	}
	tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
	s := startTestServer(t, Options{
		Discovery:        disc,
		Tunnels:          tun,
		HandshakeTimeout: time.Second,
	})
	defer close(release)

	client := dialServer(t, s)
	defer client.Close()
	br := bufio.NewReader(client)

	pingPayload := testutil.PingPayload()
	// Handshake, status request, and ping arrive in one write so the ping is
	// already buffered when the synthetic response is sent.
	preamble := append(append(testutil.Handshake("mc.example.com", 778, 1), testutil.StatusRequest()...), testutil.Frame(pingPayload)...)
	if _, err := client.Write(preamble); err != nil {
		t.Fatal(err)
	}

	status := testutil.ReadFrame(t, br, 1<<16)
	if len(status) == 0 || status[0] != 0x00 {
		t.Fatalf("synthetic status payload = %x", status)
	}
	pong := testutil.ReadFrame(t, br, 1<<16)
	if !bytes.Equal(pong, pingPayload) {
		t.Fatalf("synthetic pong = %x, want %x", pong, pingPayload)
	}
	expectClosed(t, client)

	if got := tun.dials.Load(); got != 0 {
		t.Fatalf("tunnel dials = %d, want 0", got)
	}
	select {
	case up := <-tun.queue:
		up.Close()
		t.Fatal("synthetic status forwarded to a tunnel")
	default:
	}
}

func ptrConfig(cfg config.Config) *config.Config { return &cfg }

type shortWriteConn struct {
	net.Conn
	chunk  int
	budget atomic.Int64
	calls  atomic.Int32
}

func (c *shortWriteConn) Write(p []byte) (int, error) {
	c.calls.Add(1)
	remaining := c.budget.Load()
	if remaining <= 0 {
		return c.Conn.Write(p)
	}
	limit := c.chunk
	if int64(limit) > remaining {
		limit = int(remaining)
	}
	if len(p) > limit {
		p = p[:limit]
	}
	n, err := c.Conn.Write(p)
	c.budget.Add(-int64(n))
	return n, err
}

func TestTunnelReplayHandlesShortWrites(t *testing.T) {
	cfg := testConfig()
	disc := &fakeDiscovery{cached: &cfg}
	handshake := testutil.Handshake("mc.example.com", 763, 2)
	marker := []byte("after-short-write-replay")
	all := append(append([]byte{}, handshake...), marker...)

	short := &shortWriteConn{chunk: 3}
	short.budget.Store(int64(len(handshake)))
	tun := &fakeTunnels{
		queue: make(chan net.Conn, 1),
		wrap: func(c net.Conn) net.Conn {
			short.Conn = c
			return short
		},
	}
	s := startTestServer(t, Options{Discovery: disc, Tunnels: tun})

	client := dialServer(t, s)
	defer client.Close()
	if _, err := client.Write(all); err != nil {
		t.Fatal(err)
	}

	upstream := waitTunnel(t, tun)
	readExact(t, upstream, all)
	expectNoMoreData(t, upstream)
	if calls := short.calls.Load(); calls <= 1 {
		t.Fatalf("tunnel writes = %d, want multiple short writes", calls)
	}
}

type failAfterConn struct {
	net.Conn
	allow int
	err   error
}

func (c *failAfterConn) Write(p []byte) (int, error) {
	if c.allow <= 0 {
		return 0, c.err
	}
	if len(p) > c.allow {
		p = p[:c.allow]
	}
	n, err := c.Conn.Write(p)
	c.allow -= n
	return n, err
}

func TestTunnelReplayWriteErrorClosesConnection(t *testing.T) {
	cfg := testConfig()
	disc := &fakeDiscovery{cached: &cfg}
	handshake := testutil.Handshake("mc.example.com", 763, 2)
	marker := []byte("never-forwarded")
	all := append(append([]byte{}, handshake...), marker...)

	const sentinel = "injected replay write failure"
	tun := &fakeTunnels{
		queue: make(chan net.Conn, 1),
		wrap: func(c net.Conn) net.Conn {
			return &failAfterConn{Conn: c, allow: 4, err: errors.New(sentinel)}
		},
	}
	s := startTestServer(t, Options{Discovery: disc, Tunnels: tun})

	client := dialServer(t, s)
	defer client.Close()
	if _, err := client.Write(all); err != nil {
		t.Fatal(err)
	}

	upstream := waitTunnel(t, tun)
	prefix := make([]byte, 4)
	_ = upstream.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(upstream, prefix); err != nil {
		t.Fatalf("read replay prefix: %v", err)
	}
	if !bytes.Equal(prefix, handshake[:4]) {
		t.Fatalf("replay prefix = %x, want %x", prefix, handshake[:4])
	}
	// The next write fails, so the tunnel must close without forwarding the
	// rest of the handshake or the read-ahead marker.
	_ = upstream.SetReadDeadline(time.Now().Add(time.Second))
	var one [1]byte
	if n, err := upstream.Read(one[:]); n != 0 || err == nil {
		t.Fatalf("upstream got data after replay write error (n=%d, err=%v)", n, err)
	}
	expectClosed(t, client)
}
