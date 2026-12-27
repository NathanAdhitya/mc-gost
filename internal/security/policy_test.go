package security

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"
)

func TestDeveloperPolicyRelaxesURLAndEndpoint(t *testing.T) {
	var warnings []string
	p := NewPolicy(func(format string, args ...any) {
		warnings = append(warnings, fmt.Sprintf(format, args...))
	})

	if _, err := ValidateConfigURLWithPolicy("http://127.0.0.1:8080/config.json", "mc.example.com", p); err == nil {
		t.Fatal("strict policy accepted unsafe URL")
	}
	if _, err := NormalizeEndpointHost("127.0.0.1", p); err == nil {
		t.Fatal("strict policy accepted private endpoint IP")
	}
	if _, err := NormalizeEndpointHost("localhost", p); err == nil {
		t.Fatal("strict policy accepted localhost endpoint")
	}

	p.SetDeveloperMode(true)
	u, err := ValidateConfigURLWithPolicy("http://127.0.0.1:8080/config.json", "mc.example.com", p)
	if err != nil {
		t.Fatalf("developer URL rejected: %v", err)
	}
	if u.String() != "http://127.0.0.1:8080/config.json" {
		t.Fatalf("developer URL = %q", u.String())
	}
	for _, raw := range []string{"127.0.0.1", "localhost", "tunnel.local"} {
		if _, err := NormalizeEndpointHost(raw, p); err != nil {
			t.Errorf("developer endpoint %q rejected: %v", raw, err)
		}
	}
	if len(warnings) < 4 {
		t.Fatalf("expected developer-mode warnings, got %d", len(warnings))
	}

	if _, err := ValidateConfigURLWithPolicy("ftp://127.0.0.1/config.json", "mc.example.com", p); err == nil {
		t.Fatal("developer mode accepted unsupported scheme")
	}
	if _, err := ValidateConfigURLWithPolicy("https://config.example.com/%zz", "mc.example.com", p); err == nil {
		t.Fatal("developer mode accepted malformed URL")
	}
}

func TestDeveloperPolicyAllowsPrivateDial(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			conn.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	lookup := func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	var warnings int
	p := NewPolicy(func(string, ...any) { warnings++ })
	addr := net.JoinHostPort("tunnel.example.com", strconv.Itoa(port))
	strict := &Dialer{Lookup: lookup, Label: "tunnel endpoint"}
	if _, err := strict.DialContext(context.Background(), "tcp", addr); err == nil {
		t.Fatal("strict dialer reached loopback")
	}
	p.SetDeveloperMode(true)
	dev := &Dialer{Lookup: lookup, Label: "tunnel endpoint", Policy: p}
	conn, err := dev.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		t.Fatalf("developer dialer rejected loopback: %v", err)
	}
	conn.Close()
	if warnings == 0 {
		t.Fatal("developer mode dial produced no warning")
	}
}

func TestLoopbackDiagnosticNamesAtDialTime(t *testing.T) {
	names := []string{
		"localtest.me",
		"lvh.me",
		"127.0.0.1.nip.io",
		"127-0-0-1.sslip.io",
		"localhost.direct",
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	defer func() {
		ln.Close()
		<-acceptDone
	}()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	loopback := []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	lookup := func(context.Context, string) ([]netip.Addr, error) {
		return loopback, nil
	}
	labels := []string{"config host", "tunnel endpoint"}

	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			addr := net.JoinHostPort(name, port)
			var warnings []string
			p := NewPolicy(func(format string, args ...any) {
				warnings = append(warnings, fmt.Sprintf(format, args...))
			})

			for _, label := range labels {
				warnings = nil
				strict := &Dialer{Lookup: lookup, Label: label, Policy: p}
				_, err := strict.DialContext(context.Background(), "tcp", addr)
				if err == nil {
					t.Errorf("strict %s dial of %s succeeded", label, name)
					continue
				}
				if len(warnings) != 0 {
					t.Errorf("strict %s dial of %s emitted warnings: %v", label, name, warnings)
				}
				if !strings.Contains(err.Error(), name) {
					t.Errorf("strict %s error %q does not name %s", label, err, name)
				}
				var wants []string
				switch label {
				case "config host":
					wants = []string{"private or reserved", "wildcard A"}
				case "tunnel endpoint":
					wants = []string{"loopback", "points at this app"}
				}
				for _, want := range wants {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("strict %s error %q does not contain %q", label, err, want)
					}
				}
			}

			p.SetDeveloperMode(true)
			for _, label := range labels {
				warnings = nil
				dev := &Dialer{Lookup: lookup, Label: label, Policy: p}
				conn, err := dev.DialContext(context.Background(), "tcp", addr)
				if err != nil {
					t.Errorf("developer %s dial of %s rejected: %v", label, name, err)
					continue
				}
				conn.Close()
				joined := strings.Join(warnings, "\n")
				for _, want := range []string{"developer mode:", name, "127.0.0.1"} {
					if !strings.Contains(joined, want) {
						t.Errorf("developer %s warning %q lacks %q", label, joined, want)
					}
				}
			}
		})
	}
}

func TestDeveloperPolicyWarnsForEndpointIPLiterals(t *testing.T) {
	var warnings []string
	p := NewPolicy(func(format string, args ...any) {
		warnings = append(warnings, fmt.Sprintf(format, args...))
	})

	if host, err := NormalizeEndpointHost("1.1.1.1", p); err != nil || host != "1.1.1.1" {
		t.Fatalf("strict public endpoint host = %q, %v", host, err)
	}
	if len(warnings) != 0 {
		t.Fatalf("strict public endpoint emitted warnings: %v", warnings)
	}
	if _, err := NormalizeEndpointHost("127.0.0.1", p); err == nil {
		t.Fatal("strict policy accepted private endpoint IP")
	}
	if len(warnings) != 0 {
		t.Fatalf("strict rejection emitted warnings: %v", warnings)
	}

	p.SetDeveloperMode(true)
	for _, raw := range []string{"1.1.1.1", "127.0.0.1"} {
		warnings = nil
		if _, err := NormalizeEndpointHost(raw, p); err != nil {
			t.Errorf("developer endpoint %q rejected: %v", raw, err)
			continue
		}
		if len(warnings) == 0 {
			t.Errorf("developer endpoint %q produced no warning", raw)
			continue
		}
		if !strings.Contains(strings.Join(warnings, "\n"), raw) {
			t.Errorf("developer endpoint %q warnings lack address: %v", raw, warnings)
		}
	}
}

func TestDeveloperPolicyWarnsForConfigURLIPHosts(t *testing.T) {
	const handshake = "mc.example.com"
	var warnings []string
	p := NewPolicy(func(format string, args ...any) {
		warnings = append(warnings, fmt.Sprintf(format, args...))
	})

	urls := []string{
		"https://1.1.1.1/config.json",
		"https://127.0.0.1/config.json",
	}
	for _, raw := range urls {
		warnings = nil
		if _, err := ValidateConfigURLWithPolicy(raw, handshake, p); err == nil {
			t.Errorf("strict policy accepted IP-literal config URL %q", raw)
		}
		if len(warnings) != 0 {
			t.Errorf("strict rejection of %q emitted warnings: %v", raw, warnings)
		}
	}

	p.SetDeveloperMode(true)
	for _, raw := range urls {
		warnings = nil
		if _, err := ValidateConfigURLWithPolicy(raw, handshake, p); err != nil {
			t.Errorf("developer policy rejected IP-literal config URL %q: %v", raw, err)
			continue
		}
		joined := strings.Join(warnings, "\n")
		if !strings.Contains(joined, "IP-literal config host") {
			t.Errorf("developer config URL %q warnings lack IP-host warning: %v", raw, warnings)
		}
		if !strings.Contains(joined, "same-site") {
			t.Errorf("developer config URL %q warnings lack same-site warning: %v", raw, warnings)
		}
	}
	warnings = nil
	if _, err := ValidateConfigURLWithPolicy("https://127.0.0.1/config.json", handshake, p); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(warnings, "\n"), "non-public config host IP") {
		t.Errorf("developer private config IP warnings lack non-public warning: %v", warnings)
	}
}

func TestDeveloperPolicyWarningsArePrefixed(t *testing.T) {
	var got string
	p := NewPolicy(func(format string, args ...any) {
		got = fmt.Sprintf(format, args...)
	})
	p.SetDeveloperMode(true)
	_, _ = ValidateConfigURLWithPolicy("http://config.example.com/config.json", "mc.example.com", p)
	if !strings.HasPrefix(got, "developer mode: ") {
		t.Fatalf("warning = %q, want developer mode prefix", got)
	}
}
