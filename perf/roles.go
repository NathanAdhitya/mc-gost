package perf

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"mc-gost/e2e/gostserver"
	"mc-gost/internal/config"
	"mc-gost/internal/gosttunnel"
	"mc-gost/internal/logging"
	"mc-gost/internal/proxy"
	"mc-gost/internal/security"
)

// ProxyOptions configures the real mc-gost proxy child used by the KCP path.
type ProxyOptions struct {
	Listen    string
	Tunnel    string
	Key       string
	FECData   int
	FECParity int
	Ready     string
}

// RunProxy starts the real proxy with a static config and a test-only UDP base
// dialer. The harness is not a security test; discovery and SSRF behavior are
// covered by the unit and E2E suites.
func RunProxy(ctx context.Context, opts ProxyOptions) error {
	host, portStr, err := net.SplitHostPort(opts.Tunnel)
	if err != nil {
		return fmt.Errorf("perf proxy tunnel: %w", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return fmt.Errorf("perf proxy tunnel port: %w", err)
	}
	cfg := KCPConfig(host, port, opts.Key, opts.FECData, opts.FECParity)

	target, err := net.ResolveUDPAddr("udp", opts.Tunnel)
	if err != nil {
		return fmt.Errorf("perf proxy resolve tunnel: %w", err)
	}
	baseDial := func(ctx context.Context, network, _ string) (net.Conn, error) {
		conn, err := net.DialUDP("udp", nil, target)
		if err != nil {
			return nil, err
		}
		return security.WrapUDP(conn), nil
	}

	log := logging.New(logging.NewRing(500), nil)
	mgr := gosttunnel.New(gosttunnel.Options{
		Logger:        log,
		DialTimeout:   5 * time.Second,
		StreamTimeout: 10 * time.Second,
		MaxEntries:    2,
		BaseDial:      baseDial,
	})
	defer mgr.Close()

	disc := &staticDiscovery{cfg: cfg}
	srv := proxy.New(proxy.Options{
		ListenAddr: opts.Listen,
		Logger:     log,
		Discovery:  disc,
		Tunnels:    mgr,
	})
	if err := srv.Start(); err != nil {
		return fmt.Errorf("perf proxy start: %w", err)
	}
	defer srv.Close()
	if err := writeReady(opts.Ready); err != nil {
		return err
	}
	<-ctx.Done()
	return nil
}

type staticDiscovery struct{ cfg config.Config }

func (d *staticDiscovery) Get(context.Context, string, string) (config.Config, error) {
	return d.cfg, nil
}

func (d *staticDiscovery) Cached(string) (config.Config, bool) { return d.cfg, true }

// GostOptions configures the server-side GOST forward+kcp fixture.
type GostOptions struct {
	Listen    string
	Upstream  string
	Key       string
	FECData   int
	FECParity int
	Ready     string
}

// RunGost starts the GOST fixture and waits for shutdown.
func RunGost(ctx context.Context, opts GostOptions) error {
	cfg := KCPConfig("127.0.0.1", defaultTunnel, opts.Key, opts.FECData, opts.FECParity)
	srv, err := gostserver.Start(cfg, opts.Upstream, gostserver.Options{Addr: opts.Listen})
	if err != nil {
		return err
	}
	defer srv.Close()
	if err := writeReady(opts.Ready); err != nil {
		return err
	}
	<-ctx.Done()
	return nil
}

// ParseScenarioList parses comma-separated scenario IDs, or returns all.
func ParseScenarioList(raw string) ([]Condition, error) {
	if strings.TrimSpace(raw) == "" || raw == "all" {
		return Conditions, nil
	}
	var out []Condition
	for _, id := range strings.Split(raw, ",") {
		c, ok := ConditionByID(strings.TrimSpace(id))
		if !ok {
			return nil, fmt.Errorf("unknown scenario %q", id)
		}
		out = append(out, c)
	}
	return out, nil
}
