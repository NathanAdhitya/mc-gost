package proxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"mc-gost/internal/config"
	"mc-gost/internal/logging"
	"mc-gost/internal/mcproto"
	"mc-gost/internal/testutil"
)

func TestSyntheticStatusFirstPing(t *testing.T) {
	tests := []struct {
		name                 string
		protocol             int32
		wantMultiByteVarInts bool
	}{
		{name: "1.20.1", protocol: 763},
		{name: "1.21.5", protocol: 770},
		{name: "26.4", protocol: 778},
		{name: "max-int32", protocol: 2147483647, wantMultiByteVarInts: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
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

			conn := dialServer(t, s)
			defer conn.Close()
			br := bufio.NewReader(conn)

			preamble := append(testutil.Handshake("mc.example.com", tc.protocol, 1), testutil.StatusRequest()...)
			if _, err := conn.Write(preamble); err != nil {
				t.Fatal(err)
			}
			payload, raw, err := mcproto.ReadFrameWithRaw(br, 8<<10)
			if err != nil {
				t.Fatalf("read synthetic status frame: %v", err)
			}
			wantRaw := append(mcproto.AppendVarInt(nil, int32(len(payload))), payload...)
			if !bytes.Equal(raw, wantRaw) {
				t.Fatalf("raw status frame = %x, want %x", raw, wantRaw)
			}

			body, jsonHeaderBytes := testutil.StatusResponseBody(t, payload)
			if len(body) > 4<<10 {
				t.Fatalf("synthetic status JSON is %d bytes, want <= %d", len(body), 4<<10)
			}
			if tc.wantMultiByteVarInts {
				if jsonHeaderBytes < 2 {
					t.Errorf("JSON length VarInt used %d byte(s), want at least 2", jsonHeaderBytes)
				}
				if framePrefixBytes := len(raw) - len(payload); framePrefixBytes < 2 {
					t.Errorf("frame length VarInt used %d byte(s), want at least 2", framePrefixBytes)
				}
			}

			var status struct {
				Version struct {
					Name     string `json:"name"`
					Protocol int32  `json:"protocol"`
				} `json:"version"`
				Players struct {
					Max    int `json:"max"`
					Online int `json:"online"`
				} `json:"players"`
				Description struct {
					Text string `json:"text"`
				} `json:"description"`
			}
			if err := json.Unmarshal(body, &status); err != nil {
				t.Fatalf("decode synthetic status JSON: %v", err)
			}
			if status.Version.Name != "mc-gost" || status.Version.Protocol != tc.protocol {
				t.Fatalf("synthetic version = %+v, want name mc-gost protocol %d", status.Version, tc.protocol)
			}
			if status.Players.Max != 0 || status.Players.Online != 0 {
				t.Fatalf("synthetic players = %+v, want 0/0", status.Players)
			}
			if !strings.Contains(status.Description.Text, "mc-gost: connecting...") {
				t.Fatalf("synthetic description = %q", status.Description.Text)
			}

			ping := testutil.PingPayload()
			if err := mcproto.WriteFrame(conn, ping); err != nil {
				t.Fatal(err)
			}
			pong := testutil.ReadFrame(t, br, 1<<16)
			if !bytes.Equal(pong, ping) {
				t.Fatalf("pong = %x, want %x", pong, ping)
			}
			expectClosed(t, conn)

			if got := tun.dials.Load(); got != 0 {
				t.Fatalf("tunnel dials = %d, want 0", got)
			}
			select {
			case up := <-tun.queue:
				up.Close()
				t.Fatal("synthetic status forwarded to a tunnel")
			default:
			}
		})
	}
}

func TestLoginAndTransferNeverSynthetic(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state int32
	}{
		{name: "login", state: 2},
		{name: "transfer", state: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
			s := startTestServer(t, Options{
				Discovery: &fakeDiscovery{err: errors.New("no config")},
				Tunnels:   tun,
			})
			conn := dialServer(t, s)
			defer conn.Close()
			if _, err := conn.Write(testutil.Handshake("mc.example.com", 778, tc.state)); err != nil {
				t.Fatal(err)
			}
			expectClosed(t, conn)
			if got := tun.dials.Load(); got != 0 {
				t.Fatalf("tunnel dials = %d, want 0", got)
			}
		})
	}
}

func TestForwardsHandshakeAndReadAheadExactly(t *testing.T) {
	cfg := testConfig()
	disc := &fakeDiscovery{cached: &cfg}
	tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
	s := startTestServer(t, Options{Discovery: disc, Tunnels: tun})

	client := dialServer(t, s)
	defer client.Close()
	// Handshake, status request, and a follow-up ping in one write. The proxy
	// must replay the exact bytes it read and continue with the rest.
	handshake := testutil.Handshake("mc.example.com", 763, 2)
	login := []byte{0x10, 0x00, 0x07, 'C', 'r', 'e', 'e', 'p', 'e', 'r'}
	all := append(append([]byte{}, handshake...), login...)
	if _, err := client.Write(all); err != nil {
		t.Fatal(err)
	}
	var upstream net.Conn
	select {
	case upstream = <-tun.queue:
	case <-time.After(2 * time.Second):
		t.Fatal("tunnel not dialed")
	}
	defer upstream.Close()

	got := make([]byte, len(all))
	if _, err := io.ReadFull(upstream, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != string(all) {
		t.Fatalf("upstream bytes differ:\n got %x\nwant %x", got, all)
	}
	// No duplicate replay: a read-ahead byte must not be sent twice.
	_ = upstream.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if n, err := upstream.Read(make([]byte, 1)); n > 0 {
		t.Fatal("upstream received duplicated replay bytes")
	} else if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
		t.Fatalf("extra read returned %v, want timeout", err)
	}
	_ = upstream.SetReadDeadline(time.Time{})
	// Downstream flows back to the client.
	if _, err := upstream.Write([]byte("response")); err != nil {
		t.Fatal(err)
	}
	resp := make([]byte, len("response"))
	_ = client.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := io.ReadFull(client, resp); err != nil {
		t.Fatal(err)
	}
	if string(resp) != "response" {
		t.Fatalf("client got %q", resp)
	}
}

func TestMalformedHandshakeClosed(t *testing.T) {
	s := startTestServer(t, Options{Discovery: &fakeDiscovery{}, Tunnels: &fakeTunnels{}})
	conn := dialServer(t, s)
	defer conn.Close()
	conn.Write([]byte{0x05, 0x00, 0xff, 0xff, 0xff, 0xff})
	buf := make([]byte, 1)
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := conn.Read(buf); err == nil {
		t.Fatal("malformed handshake stayed open")
	}
}

func TestPauseResume(t *testing.T) {
	s := startTestServer(t, Options{Discovery: &fakeDiscovery{}, Tunnels: &fakeTunnels{}})
	addr := s.Snapshot().Listening
	if err := s.Rebind(addr); err != nil {
		t.Fatalf("rebind to %s: %v", addr, err)
	}
	s.Pause()
	if c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond); err == nil {
		c.Close()
		t.Fatal("paused listener still accepted")
	}
	if err := s.Resume(); err != nil {
		t.Fatal(err)
	}
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("resume did not listen: %v", err)
	}
	c.Close()
}

func TestRetryListenAfterPortFreed(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := busy.Addr().String()
	s := New(Options{
		ListenAddr: addr,
		Logger:     logging.New(logging.NewRing(100), nil),
		Discovery:  &fakeDiscovery{},
		Tunnels:    &fakeTunnels{},
	})
	if err := s.Start(); err == nil {
		t.Fatal("Start succeeded on a busy port")
	}
	busy.Close()
	if err := s.RetryListen(); err != nil {
		t.Fatalf("RetryListen: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	if got := s.Snapshot().State; got == "Error" {
		t.Fatalf("state after retry = %q", got)
	}
}

func TestBindFailureRecoversOnRebind(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()

	s := New(Options{
		ListenAddr: busy.Addr().String(),
		Logger:     logging.New(logging.NewRing(100), nil),
		Discovery:  &fakeDiscovery{},
		Tunnels:    &fakeTunnels{},
	})
	if err := s.Start(); err == nil {
		t.Fatal("Start succeeded on a busy port")
	}
	if got := s.Snapshot().State; got != "Error" {
		t.Fatalf("state = %q, want Error", got)
	}
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	freeAddr := free.Addr().String()
	free.Close()
	if err := s.Rebind(freeAddr); err != nil {
		t.Fatalf("Rebind: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	snap := s.Snapshot()
	if snap.State == "Error" || snap.Listening == "" {
		t.Fatalf("after rebind: %+v", snap)
	}
}

func TestDomainLimitBookkeeping(t *testing.T) {
	s := New(Options{PerDomainLimit: 1})
	if !s.limits.acquireDomain("mc.example.com") {
		t.Fatal("first domain slot denied")
	}
	if s.limits.acquireDomain("mc.example.com") {
		t.Fatal("second domain slot allowed")
	}
	s.limits.releaseDomain("mc.example.com")
	if !s.limits.acquireDomain("mc.example.com") {
		t.Fatal("domain slot was not released")
	}
	s.limits.releaseDomain("mc.example.com")
}

func TestAbortedConnectionsDoNotLeak(t *testing.T) {
	s := startTestServer(t, Options{Discovery: &fakeDiscovery{}, Tunnels: &fakeTunnels{}, HandshakeTimeout: 100 * time.Millisecond})
	addr := s.Snapshot().Listening

	// Warm up the accept loop and finish one aborted handler before sampling.
	warm, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = warm.Write([]byte{0x01, 0xff})
	_ = warm.Close()
	testutil.WaitFor(t, "warm-up connection cleanup", time.Second, func() bool {
		st := s.Stats()
		return st.Total == 1 && st.Active == 0
	})
	s.tracker.waitHandlers()
	before := runtime.NumGoroutine()

	for i := 0; i < 50; i++ {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.Write([]byte{0x01, 0xff})
		_ = c.Close()
	}
	testutil.WaitFor(t, "aborted connection cleanup", time.Second, func() bool {
		st := s.Stats()
		return st.Total == 51 && st.Active == 0
	})
	s.tracker.waitHandlers()
	if got := waitForGoroutineLimit(before+5, 2*time.Second); got > before+5 {
		t.Fatalf("goroutines grew from %d to %d", before, got)
	}
}

func TestCloseUnblocksActiveTunnel(t *testing.T) {
	cfg := testConfig()
	disc := &fakeDiscovery{cached: &cfg}
	tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
	s := startTestServer(t, Options{Discovery: disc, Tunnels: tun})
	client := dialServer(t, s)
	defer client.Close()
	if _, err := client.Write(testutil.Handshake("mc.example.com", 763, 2)); err != nil {
		t.Fatal(err)
	}
	select {
	case up := <-tun.queue:
		defer up.Close()
	case <-time.After(2 * time.Second):
		t.Fatal("tunnel not dialed")
	}
	start := time.Now()
	s.Close()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Close took %s with an active tunnel", elapsed)
	}
}

func TestBucket(t *testing.T) {
	b := &bucket{rate: 1, burst: 3, tokens: 3}
	now := time.Now()
	for i := 0; i < 3; i++ {
		if !b.allow(now) {
			t.Fatalf("token %d denied", i)
		}
	}
	if b.allow(now) {
		t.Fatal("fourth token allowed")
	}
	if !b.allow(now.Add(1100 * time.Millisecond)) {
		t.Fatal("refill did not produce a token")
	}
}

func TestTruncateUTF8Safe(t *testing.T) {
	tests := []struct {
		name string
		in   string
		n    int
		want string
	}{
		{name: "short", in: "abc", n: 5, want: "abc"},
		{name: "exact", in: "abcdef", n: 6, want: "abcdef"},
		{name: "ascii truncation", in: "abcdef", n: 3, want: "abc…"},
		{name: "multibyte boundary", in: "aébc", n: 3, want: "aé…"},
		{name: "multibyte split two byte rune", in: "aébc", n: 2, want: "a…"},
		{name: "multibyte split first rune", in: "éé", n: 1, want: "…"},
		{name: "multibyte split three byte rune", in: "€€", n: 4, want: "€…"},
		{name: "multibyte split four byte rune", in: "😀😀", n: 5, want: "😀…"},
		{name: "zero budget", in: "abc", n: 0, want: "…"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := truncate(tc.in, tc.n)
			if got != tc.want {
				t.Fatalf("truncate(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("truncate(%q, %d) produced invalid UTF-8: %q", tc.in, tc.n, got)
			}
		})
	}
}

type fakeDiscovery struct {
	get    func(ctx context.Context, host, fallback string) (config.Config, error)
	cached *config.Config
	err    error
}

func (f *fakeDiscovery) Get(ctx context.Context, host, fallback string) (config.Config, error) {
	if f.get != nil {
		return f.get(ctx, host, fallback)
	}
	if f.err != nil {
		return config.Config{}, f.err
	}
	if f.cached != nil {
		return *f.cached, nil
	}
	return config.Config{}, errors.New("not found")
}

func (f *fakeDiscovery) Cached(string) (config.Config, bool) {
	if f.cached == nil {
		return config.Config{}, false
	}
	return *f.cached, true
}

type fakeTunnels struct {
	queue chan net.Conn
	dials atomic.Int32
	wrap  func(net.Conn) net.Conn
}

func (f *fakeTunnels) Dial(context.Context, config.Config) (net.Conn, error) {
	f.dials.Add(1)
	client, server := net.Pipe()
	if f.queue != nil {
		f.queue <- server
	}
	if f.wrap != nil {
		return f.wrap(client), nil
	}
	return client, nil
}

func startTestServer(t *testing.T, opts Options) *Server {
	t.Helper()
	opts.ListenAddr = "127.0.0.1:0"
	opts.Logger = logging.New(logging.NewRing(100), nil)
	if opts.HandshakeTimeout == 0 {
		opts.HandshakeTimeout = time.Second
	}
	s := New(opts)
	if err := s.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	if s.Snapshot().Listening == "" {
		t.Fatal("listener did not bind")
	}
	return s
}

func dialServer(t *testing.T, s *Server) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", s.Snapshot().Listening, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func testConfig() config.Config {
	return config.Config{
		Version: 1, Host: "tunnel.example.com", Port: 443,
		Crypt: "aes", Key: "0123456789abcdef", MTU: 1350,
		SndWnd: 1024, RcvWnd: 1024, Interval: 30, Resend: 2, NC: 1, SmuxVer: 1,
	}
}

func TestStatsCountsConnections(t *testing.T) {
	cfg := testConfig()
	disc := &fakeDiscovery{cached: &cfg}
	tun := &fakeTunnels{queue: make(chan net.Conn, 2)}
	s := startTestServer(t, Options{Discovery: disc, Tunnels: tun})

	if st := s.Stats(); st != (Stats{}) {
		t.Fatalf("initial stats = %+v, want zero", st)
	}

	// Status connection forwarded through the tunnel.
	client := dialServer(t, s)
	if _, err := client.Write(append(testutil.Handshake("mc.example.com", 763, 1), testutil.StatusRequest()...)); err != nil {
		t.Fatal(err)
	}
	upstream := <-tun.queue
	testutil.WaitFor(t, "status connection stats", time.Second, func() bool {
		st := s.Stats()
		return st.Active == 1 && st.Connected == 1
	})
	st := s.Stats()
	if st.Total != 1 || st.Status != 1 || st.Login != 0 {
		t.Fatalf("stats after status conn = %+v", st)
	}
	client.Close()
	upstream.Close()
	testutil.WaitFor(t, "status connection close", time.Second, func() bool {
		st := s.Stats()
		return st.Active == 0 && st.Connected == 0
	})

	// Login connection.
	client = dialServer(t, s)
	if _, err := client.Write(testutil.Handshake("mc.example.com", 763, 2)); err != nil {
		t.Fatal(err)
	}
	upstream = <-tun.queue
	testutil.WaitFor(t, "login connection stats", time.Second, func() bool {
		st := s.Stats()
		return st.Active == 1 && st.Connected == 1
	})
	st = s.Stats()
	if st.Total != 2 || st.Status != 1 || st.Login != 1 {
		t.Fatalf("stats after login conn = %+v", st)
	}
	client.Close()
	upstream.Close()
	testutil.WaitFor(t, "login connection close", time.Second, func() bool {
		st := s.Stats()
		return st.Active == 0 && st.Connected == 0
	})

	if st := s.Stats(); st.Total != 2 || st.Status != 1 || st.Login != 1 {
		t.Fatalf("final cumulative stats = %+v", st)
	}
}
