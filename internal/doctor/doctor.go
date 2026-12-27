// Package doctor implements the client-side `mc-gost doctor` checks.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"

	"mc-gost/internal/config"
	"mc-gost/internal/discovery"
	"mc-gost/internal/security"
)

// Check is one diagnostic step.
type Check struct {
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Warning bool   `json:"warning"`
	Detail  string `json:"detail"`
}

// Result is the doctor output.
type Result struct {
	Domain  string  `json:"domain"`
	Tunnel  string  `json:"tunnel"`
	Crypt   string  `json:"crypt"`
	Mode    string  `json:"mode"`
	MTU     int     `json:"mtu"`
	Key     string  `json:"key"`
	Checks  []Check `json:"checks"`
	OK      bool    `json:"ok"`
	Summary string  `json:"summary"`
}

// DefaultTimeout bounds a default doctor run.
const DefaultTimeout = 30 * time.Second

// Options allows tests to inject a resolver and discovery.
type Options struct {
	Resolver interface {
		LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
	}
	Discoverer interface {
		Get(ctx context.Context, host, fallback string) (config.Config, error)
	}
	// CheckDNSFilter also runs the resolver/router loopback-name diagnostic.
	CheckDNSFilter bool
}

// DefaultOptions returns the default configuration for CLI and UI doctor runs.
func DefaultOptions() Options {
	return Options{CheckDNSFilter: true}
}

// RunWithDefaults runs the client-side checks with the shared timeout and
// default options used by the CLI and desktop UI.
func RunWithDefaults(ctx context.Context, domain string) (Result, error) {
	return runWithTimeout(ctx, domain, DefaultTimeout, DefaultOptions())
}

func runWithTimeout(ctx context.Context, domain string, timeout time.Duration, opts Options) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return Run(ctx, domain, opts)
}

// Run performs the client-side checks for domain.
func Run(ctx context.Context, domain string, opts Options) (Result, error) {
	host, err := security.NormalizeDomain(domain)
	if err != nil {
		return Result{OK: false, Summary: err.Error()}, err
	}
	res := Result{Domain: host, Key: ""}
	add := func(name string, ok bool, detail string) {
		res.Checks = append(res.Checks, Check{Name: name, OK: ok, Detail: detail})
	}
	addWarning := func(name, detail string) {
		res.Checks = append(res.Checks, Check{Name: name, OK: false, Warning: true, Detail: detail})
	}
	add("hostname", true, host)

	resolver := opts.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}

	lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	addrs, err := resolver.LookupNetIP(lookupCtx, "ip", host)
	cancel()
	if err != nil {
		add("game host A/AAAA", false, err.Error())
	} else {
		v4Loopback := false
		hasAAAA := false
		parts := make([]string, 0, len(addrs))
		for _, ip := range addrs {
			ip = ip.Unmap()
			parts = append(parts, ip.String())
			if ip.Is6() {
				hasAAAA = true
				continue
			}
			if ip.IsLoopback() {
				v4Loopback = true
			}
		}
		detail := strings.Join(parts, ", ")
		switch {
		case v4Loopback && !hasAAAA:
			add("game host A/AAAA", true, detail+" (loopback, as expected)")
		case v4Loopback:
			addWarning("game host A/AAAA", detail+" (warning: AAAA present; v1 game hosts are A-only with A = 127.0.0.1)")
		default:
			addWarning("game host A/AAAA", detail+" (warning: not loopback; wildcard A is expected to point at 127.0.0.1)")
		}
	}

	if opts.CheckDNSFilter {
		lookup := func(ctx context.Context, name string) ([]netip.Addr, error) {
			return resolver.LookupNetIP(ctx, "ip", name)
		}
		dnsRes := security.CheckDNSFilter(ctx, lookup)
		if dnsRes.OK {
			add("DNS filter", true, "loopback names resolve normally")
		} else {
			addWarning("DNS filter", "resolver/router may block loopback names ("+dnsRes.Detail+"); a hosts-file entry can work around this")
		}
	}

	d := opts.Discoverer
	if d == nil {
		d = discovery.New(discovery.Options{})
	}
	fetchCtx, fetchCancel := context.WithTimeout(ctx, 15*time.Second)
	cfg, fetchErr := d.Get(fetchCtx, host, "")
	fetchCancel()
	if fetchErr != nil {
		add("TXT + HTTPS config", false, fetchErr.Error())
		res.OK = false
		res.Summary = "config discovery failed"
		return res, fetchErr
	}
	add("TXT + HTTPS config", true, cfg.String())
	res.Tunnel = net.JoinHostPort(cfg.Host, fmt.Sprint(cfg.Port))
	res.Crypt = cfg.Crypt
	res.Mode = cfg.Mode
	res.MTU = cfg.MTU
	res.Key = config.RedactedKey(cfg.Key)
	add("config schema", true, fmt.Sprintf("version=%d crypt=%s mode=%s", cfg.Version, cfg.Crypt, cfg.Mode))

	endpointCtx, endpointCancel := context.WithTimeout(ctx, 2*time.Second)
	endpointAddrs, err := resolver.LookupNetIP(endpointCtx, "ip", cfg.Host)
	endpointCancel()
	if err != nil {
		add("tunnel endpoint", false, err.Error())
	} else {
		var public []string
		var rejected []string
		for _, ip := range endpointAddrs {
			if security.IsPublicIP(ip) {
				public = append(public, ip.String())
			} else {
				rejected = append(rejected, ip.String())
			}
		}
		switch {
		case len(rejected) == 0 && len(public) > 0:
			add("tunnel endpoint", true, strings.Join(public, ", "))
		case len(public) > 0:
			add("tunnel endpoint", false, "resolves to a mix of public and non-public addresses: "+strings.Join(rejected, ", ")+"; every answer must be public")
		case len(endpointAddrs) == 0:
			add("tunnel endpoint", false, "resolved to no addresses")
		default:
			add("tunnel endpoint", false, "resolves only to private/reserved addresses: "+strings.Join(rejected, ", "))
		}
	}

	res.OK = true
	warnings := 0
	for _, c := range res.Checks {
		if c.OK {
			continue
		}
		if c.Warning {
			warnings++
			continue
		}
		res.OK = false
	}
	switch {
	case !res.OK:
		res.Summary = "one or more checks failed"
	case warnings > 0:
		res.Summary = fmt.Sprintf("checks passed with %d warning(s)", warnings)
	default:
		res.Summary = "all client-side checks passed"
	}
	if !res.OK {
		return res, errors.New(res.Summary)
	}
	return res, nil
}

// Print renders a redacted human-readable report.
func Print(r Result) string {
	var b strings.Builder
	for _, c := range r.Checks {
		mark := "ok  "
		if !c.OK {
			mark = "FAIL"
			if c.Warning {
				mark = "warn"
			}
		}
		fmt.Fprintf(&b, "[%s] %-20s %s\n", mark, c.Name, c.Detail)
	}
	if r.Tunnel != "" {
		fmt.Fprintf(&b, "tunnel: %s crypt=%s mode=%s mtu=%d key=%s\n", r.Tunnel, r.Crypt, r.Mode, r.MTU, r.Key)
	}
	fmt.Fprintf(&b, "%s\n", r.Summary)
	return b.String()
}
