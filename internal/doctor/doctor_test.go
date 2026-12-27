package doctor

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"mc-gost/internal/config"
)

const testKey = "0123456789abcdef"

type fakeResolver struct {
	mu        sync.Mutex
	addrs     map[string][]netip.Addr
	errs      map[string]error
	calls     []string
	deadlines []time.Time
}

func (f *fakeResolver) LookupNetIP(ctx context.Context, _, host string) ([]netip.Addr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, host)
	if deadline, ok := ctx.Deadline(); ok {
		f.deadlines = append(f.deadlines, deadline)
	}
	if err := f.errs[host]; err != nil {
		return nil, err
	}
	return f.addrs[host], nil
}

type fakeDiscoverer struct {
	cfg   config.Config
	err   error
	calls int
}

func (f *fakeDiscoverer) Get(context.Context, string, string) (config.Config, error) {
	f.calls++
	return f.cfg, f.err
}

func testConfig() config.Config {
	return config.Config{
		Version: 1,
		Host:    "tunnel.example.com",
		Port:    8443,
		Crypt:   "aes",
		Key:     testKey,
		Mode:    "fast",
		MTU:     1350,
	}
}

func publicResolver() *fakeResolver {
	return &fakeResolver{addrs: map[string][]netip.Addr{
		"mc.example.com":     {netip.MustParseAddr("127.0.0.1")},
		"tunnel.example.com": {netip.MustParseAddr("93.184.216.34")},
	}}
}

func findCheck(t *testing.T, res Result, name string) Check {
	t.Helper()
	for _, c := range res.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("check %q not found in %+v", name, res.Checks)
	return Check{}
}

func TestSharedDoctorDefaults(t *testing.T) {
	if DefaultTimeout != 30*time.Second {
		t.Errorf("DefaultTimeout = %s, want 30s", DefaultTimeout)
	}
	if !DefaultOptions().CheckDNSFilter {
		t.Error("DefaultOptions().CheckDNSFilter = false, want true")
	}

	res, err := RunWithDefaults(context.Background(), "bad host")
	if err == nil {
		t.Fatal("RunWithDefaults accepted an invalid domain")
	}
	if res.OK || res.Summary == "" {
		t.Errorf("RunWithDefaults invalid domain result = %+v", res)
	}
}

func TestRunWithTimeoutAppliesTimeoutAndOptions(t *testing.T) {
	resolver := publicResolver()
	discoverer := &fakeDiscoverer{cfg: testConfig()}
	const (
		timeout   = time.Second
		tolerance = 100 * time.Millisecond
	)

	before := time.Now()
	res, err := runWithTimeout(context.Background(), "mc.example.com", timeout, Options{
		Resolver:       resolver,
		Discoverer:     discoverer,
		CheckDNSFilter: true,
	})
	if err != nil {
		t.Fatalf("runWithTimeout: %v", err)
	}
	if !res.OK {
		t.Fatalf("result not OK: %+v", res)
	}
	if check := findCheck(t, res, "DNS filter"); !check.Warning {
		t.Errorf("DNS filter check = %+v, want warning from enabled option", check)
	}

	resolver.mu.Lock()
	deadlines := append([]time.Time(nil), resolver.deadlines...)
	resolver.mu.Unlock()
	if len(deadlines) == 0 {
		t.Fatal("resolver saw no bounded context deadline")
	}
	upper := before.Add(timeout + tolerance)
	for _, deadline := range deadlines {
		if deadline.After(upper) {
			t.Errorf("resolver deadline %s exceeds %s timeout bound %s", deadline, timeout, upper)
		}
	}
}

func TestRunOK(t *testing.T) {
	resolver := publicResolver()
	discoverer := &fakeDiscoverer{cfg: testConfig()}

	res, err := Run(context.Background(), "MC.Example.COM.", Options{
		Resolver:   resolver,
		Discoverer: discoverer,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.OK {
		t.Fatalf("result not OK: %+v", res)
	}
	if res.Domain != "mc.example.com" {
		t.Errorf("domain = %q, want mc.example.com", res.Domain)
	}
	if res.Tunnel != "tunnel.example.com:8443" {
		t.Errorf("tunnel = %q", res.Tunnel)
	}
	if res.Crypt != "aes" || res.Mode != "fast" || res.MTU != 1350 {
		t.Errorf("config summary = %+v", res)
	}
	if res.Key != "********" {
		t.Errorf("key = %q, want redacted", res.Key)
	}
	if res.Key == testKey {
		t.Error("result contains the literal key")
	}
	if res.Summary != "all client-side checks passed" {
		t.Errorf("summary = %q", res.Summary)
	}
	if len(res.Checks) != 5 {
		t.Fatalf("checks = %d, want 5: %+v", len(res.Checks), res.Checks)
	}
	for _, c := range res.Checks {
		if !c.OK {
			t.Errorf("check %q failed: %s", c.Name, c.Detail)
		}
	}
	if got := findCheck(t, res, "game host A/AAAA"); !strings.Contains(got.Detail, "loopback") {
		t.Errorf("game host detail = %q", got.Detail)
	}
	if len(resolver.calls) != 2 {
		t.Errorf("resolver calls = %v, want game host and tunnel endpoint", resolver.calls)
	}
	if discoverer.calls != 1 {
		t.Errorf("discoverer calls = %d, want 1", discoverer.calls)
	}
}

func TestRunPrivateTunnelEndpointFails(t *testing.T) {
	resolver := publicResolver()
	resolver.addrs["tunnel.example.com"] = []netip.Addr{netip.MustParseAddr("10.0.0.5")}
	discoverer := &fakeDiscoverer{cfg: testConfig()}

	res, err := Run(context.Background(), "mc.example.com", Options{
		Resolver:   resolver,
		Discoverer: discoverer,
	})
	if err == nil {
		t.Fatal("Run succeeded with a private tunnel endpoint")
	}
	if res.OK {
		t.Error("result marked OK")
	}
	if res.Summary != "one or more checks failed" {
		t.Errorf("summary = %q", res.Summary)
	}
	check := findCheck(t, res, "tunnel endpoint")
	if check.OK {
		t.Error("tunnel endpoint check passed")
	}
	if !strings.Contains(check.Detail, "private/reserved") {
		t.Errorf("tunnel endpoint detail = %q", check.Detail)
	}
	if !strings.Contains(err.Error(), "checks failed") {
		t.Errorf("error = %v", err)
	}
	for _, name := range []string{"hostname", "game host A/AAAA", "TXT + HTTPS config", "config schema", "tunnel endpoint"} {
		findCheck(t, res, name)
	}
}

func TestRunMixedTunnelEndpointFails(t *testing.T) {
	resolver := publicResolver()
	resolver.addrs["tunnel.example.com"] = []netip.Addr{
		netip.MustParseAddr("93.184.216.34"),
		netip.MustParseAddr("10.0.0.5"),
	}
	discoverer := &fakeDiscoverer{cfg: testConfig()}

	res, err := Run(context.Background(), "mc.example.com", Options{
		Resolver:   resolver,
		Discoverer: discoverer,
	})
	if err == nil {
		t.Fatal("Run succeeded with a mixed public/non-public tunnel endpoint")
	}
	check := findCheck(t, res, "tunnel endpoint")
	if check.OK || !strings.Contains(check.Detail, "mix") || !strings.Contains(check.Detail, "10.0.0.5") {
		t.Errorf("tunnel endpoint check = %+v", check)
	}
}

func TestRunAAAAOnGameHostWarns(t *testing.T) {
	resolver := publicResolver()
	resolver.addrs["mc.example.com"] = []netip.Addr{
		netip.MustParseAddr("127.0.0.1"),
		netip.MustParseAddr("::1"),
	}
	discoverer := &fakeDiscoverer{cfg: testConfig()}

	res, err := Run(context.Background(), "mc.example.com", Options{
		Resolver:   resolver,
		Discoverer: discoverer,
	})
	if err != nil {
		t.Fatalf("AAAA warning should not fail the doctor: %v", err)
	}
	check := findCheck(t, res, "game host A/AAAA")
	if check.OK || !check.Warning || !strings.Contains(check.Detail, "AAAA") {
		t.Errorf("game host check = %+v, want AAAA warning", check)
	}
}

func TestRunNonLoopbackGameHostWarns(t *testing.T) {
	resolver := publicResolver()
	resolver.addrs["mc.example.com"] = []netip.Addr{netip.MustParseAddr("93.184.216.34")}
	discoverer := &fakeDiscoverer{cfg: testConfig()}

	res, err := Run(context.Background(), "mc.example.com", Options{
		Resolver:   resolver,
		Discoverer: discoverer,
	})
	if err != nil {
		t.Fatalf("warning should not fail the doctor: %v", err)
	}
	if !res.OK {
		t.Error("warning made the result not OK")
	}
	check := findCheck(t, res, "game host A/AAAA")
	if check.OK {
		t.Error("game host check passed")
	}
	if !check.Warning {
		t.Error("game host check is not marked as a warning")
	}
	if !strings.Contains(check.Detail, "not loopback") {
		t.Errorf("game host detail = %q", check.Detail)
	}
	if !strings.Contains(res.Summary, "warning") {
		t.Errorf("summary = %q", res.Summary)
	}
}

func TestRunDNSFilterWarning(t *testing.T) {
	resolver := publicResolver()
	// The fake resolver returns no loopback names, so every diagnostic lookup
	// fails and the doctor must warn without failing.
	discoverer := &fakeDiscoverer{cfg: testConfig()}
	res, err := Run(context.Background(), "mc.example.com", Options{
		Resolver:       resolver,
		Discoverer:     discoverer,
		CheckDNSFilter: true,
	})
	if err != nil {
		t.Fatalf("DNS warning should not fail the doctor: %v", err)
	}
	if !res.OK {
		t.Error("warning made the result not OK")
	}
	check := findCheck(t, res, "DNS filter")
	if check.OK || !check.Warning {
		t.Errorf("DNS filter check = %+v, want warning", check)
	}
	if !strings.Contains(check.Detail, "hosts-file") {
		t.Errorf("DNS filter detail = %q", check.Detail)
	}
}

func TestRunRejectsInvalidDomain(t *testing.T) {
	tests := []string{
		"",
		"127.0.0.1",
		"localhost",
		"bad host.example.com",
		"http://mc.example.com",
	}
	for _, domain := range tests {
		t.Run(domain, func(t *testing.T) {
			resolver := &fakeResolver{}
			discoverer := &fakeDiscoverer{}
			res, err := Run(context.Background(), domain, Options{
				Resolver:   resolver,
				Discoverer: discoverer,
			})
			if err == nil {
				t.Fatalf("Run(%q) succeeded", domain)
			}
			if res.OK {
				t.Error("result marked OK")
			}
			if res.Summary == "" {
				t.Error("summary is empty")
			}
			if len(resolver.calls) != 0 {
				t.Errorf("resolver calls = %v, want none", resolver.calls)
			}
			if discoverer.calls != 0 {
				t.Errorf("discoverer calls = %d, want 0", discoverer.calls)
			}
		})
	}
}

func TestRunDiscoveryError(t *testing.T) {
	resolver := &fakeResolver{addrs: map[string][]netip.Addr{
		"mc.example.com": {netip.MustParseAddr("127.0.0.1")},
	}}
	discoverer := &fakeDiscoverer{err: errors.New("TXT lookup failed")}

	res, err := Run(context.Background(), "mc.example.com", Options{
		Resolver:   resolver,
		Discoverer: discoverer,
	})
	if err == nil {
		t.Fatal("Run succeeded despite a discovery error")
	}
	if res.OK {
		t.Error("result marked OK")
	}
	if res.Summary != "config discovery failed" {
		t.Errorf("summary = %q", res.Summary)
	}
	check := findCheck(t, res, "TXT + HTTPS config")
	if check.OK {
		t.Error("discovery check passed")
	}
	if !strings.Contains(check.Detail, "TXT lookup failed") {
		t.Errorf("discovery detail = %q", check.Detail)
	}
	if len(resolver.calls) != 1 {
		t.Errorf("resolver calls = %v, want only the game host lookup", resolver.calls)
	}
	if discoverer.calls != 1 {
		t.Errorf("discoverer calls = %d, want 1", discoverer.calls)
	}
}

func TestPrintNeverContainsKey(t *testing.T) {
	res, err := Run(context.Background(), "mc.example.com", Options{
		Resolver:   publicResolver(),
		Discoverer: &fakeDiscoverer{cfg: testConfig()},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	out := Print(res)
	if strings.Contains(out, testKey) {
		t.Fatalf("Print output contains the literal key:\n%s", out)
	}
	if !strings.Contains(out, "********") {
		t.Errorf("Print output does not show the masked key:\n%s", out)
	}
}
