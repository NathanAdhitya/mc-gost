package proxy

import (
	"bufio"
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"mc-gost/internal/config"
	"mc-gost/internal/testutil"
)

func TestStatusThrottleStopsDiscovery(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	disc := &fakeDiscovery{get: func(ctx context.Context, _, _ string) (config.Config, error) {
		calls.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
			return config.Config{}, context.Canceled
		case <-ctx.Done():
			return config.Config{}, ctx.Err()
		}
	}}
	s := startTestServer(t, Options{
		Discovery:        disc,
		Tunnels:          &fakeTunnels{},
		HandshakeTimeout: 200 * time.Millisecond,
		StatusPerSecond:  0.001,
		StatusBurst:      1,
	})
	defer close(release)

	first := dialServer(t, s)
	br := bufio.NewReader(first)
	if _, err := first.Write(append(testutil.Handshake("mc.example.com", 763, 1), testutil.StatusRequest()...)); err != nil {
		t.Fatal(err)
	}
	_ = testutil.ReadFrame(t, br, 1<<16)
	first.Close()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("discovery did not start for the first status ping")
	}

	second := dialServer(t, s)
	defer second.Close()
	if _, err := second.Write(testutil.Handshake("mc.example.com", 763, 1)); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, second)
	if got := calls.Load(); got != 1 {
		t.Fatalf("discovery calls = %d, want 1", got)
	}
}

func TestLoginAndTransferBypassStatusThrottle(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state int32
		tail  []byte
	}{
		{name: "login", state: 2, tail: []byte("login-bypass")},
		{name: "transfer", state: 3, tail: []byte("transfer-bypass")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
			s := startTestServer(t, Options{
				Discovery:             &fakeDiscovery{cached: &cfg},
				Tunnels:               tun,
				StatusPerSecond:       0.001,
				StatusBurst:           1,
				GlobalStatusPerSecond: 0.001,
				GlobalStatusBurst:     2,
			})

			// Consume both the per-host token and the two global tokens.
			if !s.throttle.allow("mc.example.com") {
				t.Fatal("first status token denied")
			}
			if s.throttle.allow("mc.example.com") {
				t.Fatal("per-host status bucket was not exhausted")
			}
			if s.throttle.allow("other.example.com") {
				t.Fatal("global status bucket was not exhausted")
			}

			// A status ping is closed without touching discovery or the tunnel.
			statusConn := dialServer(t, s)
			if _, err := statusConn.Write(append(testutil.Handshake("mc.example.com", 778, 1), testutil.StatusRequest()...)); err != nil {
				statusConn.Close()
				t.Fatal(err)
			}
			expectClosed(t, statusConn)
			statusConn.Close()
			if got := tun.dials.Load(); got != 0 {
				t.Fatalf("throttled status dialed tunnel %d time(s)", got)
			}

			// Login and transfer are not governed by the status bucket.
			client := dialServer(t, s)
			defer client.Close()
			handshake := testutil.Handshake("mc.example.com", 778, tc.state)
			all := append(append([]byte{}, handshake...), tc.tail...)
			if _, err := client.Write(all); err != nil {
				t.Fatal(err)
			}
			upstream := waitTunnel(t, tun)
			readExact(t, upstream, all)
			if got := tun.dials.Load(); got != 1 {
				t.Fatalf("tunnel dials = %d, want 1", got)
			}
		})
	}
}
