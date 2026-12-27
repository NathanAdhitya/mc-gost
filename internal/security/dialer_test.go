package security

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

type stubConn struct{}

func (stubConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (stubConn) Write(p []byte) (int, error)      { return len(p), nil }
func (stubConn) Close() error                     { return nil }
func (stubConn) LocalAddr() net.Addr              { return stubAddr("local") }
func (stubConn) RemoteAddr() net.Addr             { return stubAddr("remote") }
func (stubConn) SetDeadline(time.Time) error      { return nil }
func (stubConn) SetReadDeadline(time.Time) error  { return nil }
func (stubConn) SetWriteDeadline(time.Time) error { return nil }

type stubAddr string

func (a stubAddr) Network() string { return "stub" }
func (a stubAddr) String() string  { return string(a) }

func TestDialerTCPFallsBackAfterCandidateTimeout(t *testing.T) {
	first := netip.MustParseAddr("1.1.1.1")
	second := netip.MustParseAddr("8.8.8.8")
	addrs := []netip.Addr{first, second}
	var calls []string
	var firstDeadline time.Duration
	d := &Dialer{
		Lookup:  func(context.Context, string) ([]netip.Addr, error) { return addrs, nil },
		Label:   "config host",
		Timeout: 400 * time.Millisecond,
		dial: func(ctx context.Context, network string, ip netip.Addr, port int) (net.Conn, error) {
			if network != "tcp" {
				t.Errorf("dial network = %q, want tcp", network)
			}
			if port != 443 {
				t.Errorf("dial port = %d, want 443", port)
			}
			calls = append(calls, ip.String())
			if ip == first {
				if deadline, ok := ctx.Deadline(); ok {
					firstDeadline = time.Until(deadline)
				}
				<-ctx.Done()
				return nil, ctx.Err()
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return stubConn{}, nil
		},
	}

	start := time.Now()
	conn, err := d.DialContext(context.Background(), "tcp", "config.example.com:443")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("DialContext: %v", err)
	}
	conn.Close()
	if got := strings.Join(calls, ","); got != "1.1.1.1,8.8.8.8" {
		t.Errorf("dialed %s, want 1.1.1.1,8.8.8.8", got)
	}
	if firstDeadline <= 0 || firstDeadline > 300*time.Millisecond {
		t.Errorf("first candidate deadline = %s, want a fair share below full %s timeout", firstDeadline, d.Timeout)
	}
	if elapsed >= d.Timeout {
		t.Errorf("dial took %s, want less than overall timeout %s", elapsed, d.Timeout)
	}
}

func TestDialerHonorsAddressFamily(t *testing.T) {
	public4 := netip.MustParseAddr("1.1.1.1")
	other4 := netip.MustParseAddr("8.8.8.8")
	otherPublic4 := netip.MustParseAddr("9.9.9.9")
	public6 := netip.MustParseAddr("2606:4700:4700::1111")
	tests := []struct {
		name    string
		network string
		addrs   []netip.Addr
		wantNet string
		wantIP  string
	}{
		{"tcp4", "tcp4", []netip.Addr{public6, public4, other4, otherPublic4}, "tcp4", public4.String()},
		{"tcp6", "tcp6", []netip.Addr{public4, otherPublic4, public6}, "tcp6", public6.String()},
		{"udp4", "udp4", []netip.Addr{public6, public4, other4, otherPublic4}, "udp4", public4.String()},
		{"udp6", "udp6", []netip.Addr{public4, otherPublic4, public6}, "udp6", public6.String()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls []string
			d := &Dialer{
				Lookup: func(context.Context, string) ([]netip.Addr, error) { return tt.addrs, nil },
				dial: func(_ context.Context, network string, ip netip.Addr, _ int) (net.Conn, error) {
					calls = append(calls, network+" "+ip.String())
					return stubConn{}, nil
				},
			}
			conn, err := d.DialContext(context.Background(), tt.network, "endpoint.example.com:443")
			if err != nil {
				t.Fatalf("DialContext: %v", err)
			}
			conn.Close()
			want := tt.wantNet + " " + tt.wantIP
			if got := strings.Join(calls, "|"); got != want {
				t.Fatalf("dials = %q, want %q", got, want)
			}
		})
	}

	for _, tt := range []struct {
		name       string
		network    string
		addrs      []netip.Addr
		wantDetail string
	}{
		{"no IPv4 candidates", "tcp4", []netip.Addr{public6}, "IPv4"},
		{"no IPv6 candidates", "udp6", []netip.Addr{public4}, "IPv6"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dialed := false
			d := &Dialer{
				Lookup: func(context.Context, string) ([]netip.Addr, error) { return tt.addrs, nil },
				dial: func(context.Context, string, netip.Addr, int) (net.Conn, error) {
					dialed = true
					return stubConn{}, nil
				},
			}
			_, err := d.DialContext(context.Background(), tt.network, "endpoint.example.com:443")
			if err == nil || !strings.Contains(err.Error(), tt.wantDetail) {
				t.Fatalf("DialContext error = %v, want mention of %s", err, tt.wantDetail)
			}
			if dialed {
				t.Fatal("dialed an address outside the requested family")
			}
		})
	}
}

func TestDialerRejectsMixedPublicAndNonPublicAnswers(t *testing.T) {
	public := netip.MustParseAddr("1.1.1.1")
	loopback := netip.MustParseAddr("127.0.0.1")
	private := netip.MustParseAddr("10.0.0.5")
	mappedLoopback := netip.MustParseAddr("::ffff:127.0.0.1")
	private6 := netip.MustParseAddr("fd00::1")

	tests := []struct {
		name    string
		network string
		addrs   []netip.Addr
		want    []string
	}{
		{
			name:    "public and loopback",
			network: "tcp",
			addrs:   []netip.Addr{public, loopback},
			want:    []string{"mix", "127.0.0.1", "wildcard A"},
		},
		{
			name:    "public and private",
			network: "tcp",
			addrs:   []netip.Addr{private, public},
			want:    []string{"mix", "10.0.0.5"},
		},
		{
			name:    "mapped loopback answer",
			network: "tcp",
			addrs:   []netip.Addr{public, mappedLoopback},
			want:    []string{"mix", "127.0.0.1"},
		},
		{
			name:    "private IPv6 answer with IPv4 request",
			network: "tcp4",
			addrs:   []netip.Addr{public, private6},
			want:    []string{"mix", "fd00::1"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dialed := false
			d := &Dialer{
				Lookup: func(context.Context, string) ([]netip.Addr, error) { return tt.addrs, nil },
				Label:  "config host",
				dial: func(context.Context, string, netip.Addr, int) (net.Conn, error) {
					dialed = true
					return stubConn{}, nil
				},
			}
			_, err := d.DialContext(context.Background(), tt.network, "config.example.com:443")
			if err == nil {
				t.Fatal("DialContext succeeded for a mixed answer set")
			}
			if dialed {
				t.Fatal("dialed a candidate from a mixed public/non-public answer set")
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
		})
	}
}

func TestDeveloperPolicyWarnsAndAllowsMixedAnswers(t *testing.T) {
	public := netip.MustParseAddr("1.1.1.1")
	private := netip.MustParseAddr("10.0.0.5")
	var warnings []string
	p := NewPolicy(func(format string, args ...any) {
		warnings = append(warnings, fmt.Sprintf(format, args...))
	})
	p.SetDeveloperMode(true)
	var calls []string
	d := &Dialer{
		Lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{public, private}, nil
		},
		Label:  "config host",
		Policy: p,
		dial: func(_ context.Context, _ string, ip netip.Addr, _ int) (net.Conn, error) {
			calls = append(calls, ip.String())
			return stubConn{}, nil
		},
	}
	conn, err := d.DialContext(context.Background(), "tcp", "config.example.com:443")
	if err != nil {
		t.Fatalf("DialContext: %v", err)
	}
	conn.Close()
	if len(calls) != 1 || calls[0] != public.String() {
		t.Fatalf("dialed %v, want only first candidate %s", calls, public)
	}
	joined := strings.Join(warnings, "\n")
	for _, want := range []string{"developer mode:", "10.0.0.5", "config.example.com"} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings %q lack %q", joined, want)
		}
	}
}

func TestDialerUDPRespectsContextDeadline(t *testing.T) {
	public4 := []netip.Addr{netip.MustParseAddr("1.1.1.1")}
	tests := []struct {
		name   string
		parent func() (context.Context, context.CancelFunc)
		lookup LookupFunc
	}{
		{
			name: "already expired",
			parent: func() (context.Context, context.CancelFunc) {
				return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			},
			lookup: func(context.Context, string) ([]netip.Addr, error) {
				return public4, nil
			},
		},
		{
			name: "expires during lookup",
			parent: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), 25*time.Millisecond)
			},
			lookup: func(ctx context.Context, _ string) ([]netip.Addr, error) {
				<-ctx.Done()
				return public4, nil
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent, cancel := tt.parent()
			defer cancel()
			dialed := false
			d := &Dialer{
				Lookup:  tt.lookup,
				Label:   "tunnel endpoint",
				Timeout: time.Second,
				dial: func(context.Context, string, netip.Addr, int) (net.Conn, error) {
					dialed = true
					return stubConn{}, nil
				},
			}
			_, err := d.DialContext(parent, "udp", "tunnel.example.com:8443")
			if err == nil {
				t.Fatal("UDP dial succeeded on an expired context")
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("error = %v, want context deadline exceeded", err)
			}
			if dialed {
				t.Fatal("dialed a UDP candidate despite the expired context")
			}
		})
	}
}

func TestDialerLiteralIPFamilyMismatch(t *testing.T) {
	public4 := netip.MustParseAddr("1.1.1.1")
	public6 := netip.MustParseAddr("2606:4700:4700::1111")
	tests := []struct {
		name       string
		network    string
		addr       string
		wantDialed bool
		wantNet    string
		wantIP     netip.Addr
		wantDetail string
	}{
		{
			name:       "tcp6 rejects IPv4 literal",
			network:    "tcp6",
			addr:       net.JoinHostPort(public4.String(), "443"),
			wantDetail: "IPv6",
		},
		{
			name:       "tcp4 rejects IPv6 literal",
			network:    "tcp4",
			addr:       net.JoinHostPort(public6.String(), "443"),
			wantDetail: "IPv4",
		},
		{
			name:       "udp4 rejects IPv6 literal",
			network:    "udp4",
			addr:       net.JoinHostPort(public6.String(), "443"),
			wantDetail: "IPv4",
		},
		{
			name:       "tcp6 accepts IPv6 literal",
			network:    "tcp6",
			addr:       net.JoinHostPort(public6.String(), "443"),
			wantDialed: true,
			wantNet:    "tcp6",
			wantIP:     public6,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookedUp := false
			dialed := false
			var gotNet string
			var gotIP netip.Addr
			d := &Dialer{
				Lookup: func(context.Context, string) ([]netip.Addr, error) {
					lookedUp = true
					return nil, errors.New("literal IP triggered lookup")
				},
				dial: func(_ context.Context, network string, ip netip.Addr, _ int) (net.Conn, error) {
					dialed = true
					gotNet = network
					gotIP = ip
					return stubConn{}, nil
				},
			}
			conn, err := d.DialContext(context.Background(), tt.network, tt.addr)
			if lookedUp {
				t.Error("literal IP dial consulted the resolver")
			}
			if tt.wantDialed {
				if err != nil {
					t.Fatalf("DialContext: %v", err)
				}
				conn.Close()
				if !dialed || gotNet != tt.wantNet || gotIP != tt.wantIP {
					t.Errorf("dial = %v %s %s, want %s %s", dialed, gotNet, gotIP, tt.wantNet, tt.wantIP)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantDetail) {
				t.Fatalf("DialContext error = %v, want mention of %s", err, tt.wantDetail)
			}
			if dialed {
				t.Fatal("dialed an address of the wrong family")
			}
		})
	}
}

func TestDialerUnknownNetworkDefaultsToTCP(t *testing.T) {
	var gotNet string
	var gotIP netip.Addr
	d := &Dialer{
		dial: func(_ context.Context, network string, ip netip.Addr, _ int) (net.Conn, error) {
			gotNet = network
			gotIP = ip
			return stubConn{}, nil
		},
	}
	conn, err := d.DialContext(context.Background(), "sctp", "1.1.1.1:443")
	if err != nil {
		t.Fatalf("DialContext: %v", err)
	}
	conn.Close()
	if gotNet != "tcp" || gotIP != netip.MustParseAddr("1.1.1.1") {
		t.Errorf("dial = %q %s, want tcp 1.1.1.1", gotNet, gotIP)
	}
}

func TestDialerDeduplicatesResolvedAddresses(t *testing.T) {
	t.Run("tcp fallback", func(t *testing.T) {
		first := netip.MustParseAddr("8.8.8.8")
		firstErr := errors.New("first candidate failed")
		addrs := []netip.Addr{
			first,
			netip.MustParseAddr("1.1.1.1"),
			first,
			netip.MustParseAddr("::ffff:1.1.1.1"),
		}
		var calls []string
		d := &Dialer{
			Lookup: func(context.Context, string) ([]netip.Addr, error) { return addrs, nil },
			Label:  "config host",
			dial: func(_ context.Context, _ string, ip netip.Addr, _ int) (net.Conn, error) {
				calls = append(calls, ip.String())
				if ip == first {
					return nil, firstErr
				}
				return stubConn{}, nil
			},
		}
		conn, err := d.DialContext(context.Background(), "tcp", "config.example.com:443")
		if err != nil {
			t.Fatalf("DialContext: %v", err)
		}
		conn.Close()
		if got := strings.Join(calls, ","); got != "8.8.8.8,1.1.1.1" {
			t.Errorf("dialed %s, want 8.8.8.8,1.1.1.1", got)
		}
	})

	t.Run("udp failures", func(t *testing.T) {
		second := netip.MustParseAddr("8.8.8.8")
		lastErr := errors.New("udp socket 8.8.8.8 failed")
		addrs := []netip.Addr{
			netip.MustParseAddr("1.1.1.1"),
			netip.MustParseAddr("1.1.1.1"),
			second,
			netip.MustParseAddr("::ffff:8.8.8.8"),
		}
		var calls []string
		d := &Dialer{
			Lookup: func(context.Context, string) ([]netip.Addr, error) { return addrs, nil },
			Label:  "config host",
			dial: func(_ context.Context, _ string, ip netip.Addr, _ int) (net.Conn, error) {
				calls = append(calls, ip.String())
				if ip == second {
					return nil, lastErr
				}
				return nil, errors.New("udp first candidate failed")
			},
		}
		_, err := d.DialContext(context.Background(), "udp", "config.example.com:443")
		if err == nil || !errors.Is(err, lastErr) {
			t.Fatalf("DialContext error = %v, want %v", err, lastErr)
		}
		if got := strings.Join(calls, ","); got != "1.1.1.1,8.8.8.8" {
			t.Errorf("dialed %s, want 1.1.1.1,8.8.8.8", got)
		}
	})
}

func TestDialerReportsLastDialError(t *testing.T) {
	firstErr := errors.New("first dial failed")
	lastErr := errors.New("last dial failed")
	first := netip.MustParseAddr("1.1.1.1")
	last := netip.MustParseAddr("8.8.8.8")
	addrs := []netip.Addr{first, last}
	var calls []string
	d := &Dialer{
		Lookup:  func(context.Context, string) ([]netip.Addr, error) { return addrs, nil },
		Label:   "tunnel endpoint",
		Timeout: time.Second,
		dial: func(_ context.Context, _ string, ip netip.Addr, _ int) (net.Conn, error) {
			calls = append(calls, ip.String())
			if ip == first {
				return nil, firstErr
			}
			return nil, lastErr
		},
	}
	_, err := d.DialContext(context.Background(), "tcp", "tunnel.example.com:8443")
	if err == nil {
		t.Fatal("DialContext succeeded when every candidate failed")
	}
	if !errors.Is(err, lastErr) {
		t.Errorf("error %v does not wrap last dial error %v", err, lastErr)
	}
	if errors.Is(err, firstErr) {
		t.Errorf("error %v wraps first dial error %v, want only the last", err, firstErr)
	}
	for _, want := range []string{"dial tunnel endpoint", "tunnel.example.com"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	if got := strings.Join(calls, ","); got != "1.1.1.1,8.8.8.8" {
		t.Errorf("dialed %s, want 1.1.1.1,8.8.8.8", got)
	}
}
