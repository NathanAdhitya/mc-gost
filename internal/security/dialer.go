package security

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// IsPublicIP reports whether ip is a globally routable address. Loopback,
// private, link-local, carrier-grade NAT, multicast, documentation,
// benchmarking, and reserved ranges are rejected.
func IsPublicIP(ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	if !ip.Is4() && (!ip.Is6() || !globalUnicastPrefix.Contains(ip)) {
		return false
	}
	for _, prefix := range specialUsePrefixes {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

var globalUnicastPrefix = netip.MustParsePrefix("2000::/3")

// specialUsePrefixes lists non-global IPv4 and IPv6 ranges from the IANA
// special-purpose address registries. IsPublicIP rejects IPv4 addresses in
// this table and accepts only IPv6 global unicast (2000::/3) addresses outside
// it.
var specialUsePrefixes = mustPrefixes(
	// IPv4 special-purpose ranges.
	"0.0.0.0/8",       // "this network"
	"10.0.0.0/8",      // private-use
	"100.64.0.0/10",   // carrier-grade NAT
	"127.0.0.0/8",     // loopback
	"169.254.0.0/16",  // link-local
	"172.16.0.0/12",   // private-use
	"192.0.0.0/24",    // IETF protocol assignments
	"192.0.2.0/24",    // TEST-NET-1
	"192.88.99.0/24",  // 6to4 relay anycast
	"192.168.0.0/16",  // private-use
	"198.18.0.0/15",   // benchmarking
	"198.51.100.0/24", // TEST-NET-2
	"203.0.113.0/24",  // TEST-NET-3
	"224.0.0.0/4",     // multicast
	"240.0.0.0/4",     // reserved and broadcast

	// IPv6 special-purpose ranges.
	"2001::/32",       // Teredo
	"2001:1::/48",     // IANA special-purpose
	"2001:2::/48",     // benchmarking
	"2001:3::/32",     // AMT
	"2001:4:112::/48", // AS112
	"2001:10::/28",    // ORCHID
	"2001:20::/28",    // ORCHIDv2
	"2001:30::/28",    // Drone remote ID
	"2001:db8::/32",   // documentation
	"2002::/16",       // 6to4
	"3fff::/20",       // documentation (RFC 9637)
	"100::/64",        // discard-only
	"64:ff9b::/96",    // NAT64
	"64:ff9b:1::/48",  // local-use NAT64
)

func mustPrefixes(ss ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(ss))
	for _, s := range ss {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

// LookupFunc resolves a hostname to addresses. It exists so tests can inject a
// deterministic resolver.
type LookupFunc func(ctx context.Context, host string) ([]netip.Addr, error)

// Dialer resolves a hostname and dials only addresses that pass IsPublicIP.
// Resolution happens at dial time, so a DNS answer cannot change between the
// check and the connection.
type Dialer struct {
	// Resolver is used when Lookup is nil. nil means net.DefaultResolver.
	Resolver *net.Resolver
	// Lookup overrides Resolver. Tests use it.
	Lookup LookupFunc
	// Timeout bounds DNS and dialing. Zero means 5 seconds.
	Timeout time.Duration
	// Label names the endpoint in diagnostics, for example "config host".
	Label string
	// Policy may enable developer mode. nil enforces the strict public-IP
	// policy.
	Policy *Policy
	// dial overrides socket creation in tests. nil uses net.Dialer/net.DialUDP.
	dial func(ctx context.Context, network string, ip netip.Addr, port int) (net.Conn, error)
}

func (d *Dialer) timeout() time.Duration {
	if d.Timeout > 0 {
		return d.Timeout
	}
	return 5 * time.Second
}

func (d *Dialer) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if d.Lookup != nil {
		return d.Lookup(ctx, host)
	}
	resolver := d.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	return resolver.LookupNetIP(ctx, "ip", host)
}

// DialContext resolves addr and dials the first reachable allowed address.
// network is tcp, tcp4, tcp6, udp, udp4, or udp6; UDP returns a connected
// *net.UDPConn, which is also a net.PacketConn for KCP. tcp4/udp4 and
// tcp6/udp6 only consider addresses of the requested family.
func (d *Dialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("invalid address %q: %w", addr, err)
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum < 1 || portNum > 65535 {
		return nil, fmt.Errorf("invalid port %q", port)
	}

	ctx, cancel := context.WithTimeout(ctx, d.timeout())
	defer cancel()
	dialNetwork, family := dialNetworkAndFamily(network)

	var addrs []netip.Addr
	if literal, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		addrs = []netip.Addr{literal}
	} else {
		addrs, err = d.lookup(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("resolve %s %q: %w", d.label(), host, err)
		}
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("%s %q resolved to no addresses", d.label(), host)
	}

	seen := make(map[netip.Addr]struct{}, len(addrs))
	resolved := make([]netip.Addr, 0, len(addrs))
	for _, ip := range addrs {
		ip = ip.Unmap()
		if _, ok := seen[ip]; ok {
			continue
		}
		seen[ip] = struct{}{}
		resolved = append(resolved, ip)
	}

	dev := d.Policy.DeveloperMode()
	var allowed []netip.Addr
	if dev {
		for _, ip := range resolved {
			if !IsPublicIP(ip) {
				d.Policy.Warnf("allowing non-public address %s for %s %q", ip, d.label(), host)
			}
			allowed = append(allowed, ip)
		}
	} else {
		var rejected []netip.Addr
		for _, ip := range resolved {
			if !IsPublicIP(ip) {
				rejected = append(rejected, ip)
			}
		}
		if len(rejected) > 0 {
			loopbackOnly := true
			for _, ip := range rejected {
				if !ip.IsLoopback() {
					loopbackOnly = false
					break
				}
			}
			if loopbackOnly && d.label() == "tunnel endpoint" && len(rejected) == len(resolved) {
				return nil, fmt.Errorf("%s %q resolves to loopback (%s): the tunnel endpoint points at this app; give it an explicit public record outside any wildcard A record",
					d.label(), host, joinAddrs(rejected))
			}
			if len(rejected) == len(resolved) {
				return nil, fmt.Errorf("%s %q resolves only to private or reserved addresses (%s); a wildcard A record for the game host may be catching this name — give it an explicit public record",
					d.label(), host, joinAddrs(rejected))
			}
			return nil, fmt.Errorf("%s %q resolves to a mix of public and non-public addresses (%s); every answer must be public — remove the non-public record and keep this name outside any wildcard A record",
				d.label(), host, joinAddrs(rejected))
		}
		allowed = resolved
	}

	candidates := make([]netip.Addr, 0, len(allowed))
	for _, ip := range allowed {
		if family == 4 && !ip.Is4() {
			continue
		}
		if family == 6 && !ip.Is6() {
			continue
		}
		candidates = append(candidates, ip)
	}
	if len(candidates) == 0 {
		if family != 0 {
			return nil, fmt.Errorf("%s %q resolved to no IPv%d addresses", d.label(), host, family)
		}
		return nil, fmt.Errorf("%s %q resolved to no addresses", d.label(), host)
	}
	allowed = candidates

	if dialNetwork == "udp" || dialNetwork == "udp4" || dialNetwork == "udp6" {
		var lastErr error
		for _, ip := range allowed {
			if err := ctx.Err(); err != nil {
				lastErr = err
				break
			}
			conn, err := d.dialAddress(ctx, dialNetwork, ip, portNum)
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, fmt.Errorf("dial %s %q: %w", d.label(), host, lastErr)
	}

	var lastErr error
	for i, ip := range allowed {
		candidateCtx := ctx
		cancelCandidate := func() {}
		if deadline, ok := ctx.Deadline(); ok {
			remaining := time.Until(deadline)
			if remaining > 0 {
				slice := remaining / time.Duration(len(allowed)-i)
				if slice <= 0 {
					slice = time.Nanosecond
				}
				candidateCtx, cancelCandidate = context.WithTimeout(ctx, slice)
			}
		}
		conn, err := d.dialAddress(candidateCtx, dialNetwork, ip, portNum)
		cancelCandidate()
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, fmt.Errorf("dial %s %q: %w", d.label(), host, lastErr)
}

func dialNetworkAndFamily(network string) (string, int) {
	switch network {
	case "tcp4":
		return "tcp4", 4
	case "tcp6":
		return "tcp6", 6
	case "udp":
		return "udp", 0
	case "udp4":
		return "udp4", 4
	case "udp6":
		return "udp6", 6
	default:
		return "tcp", 0
	}
}

func (d *Dialer) dialAddress(ctx context.Context, network string, ip netip.Addr, port int) (net.Conn, error) {
	if d.dial != nil {
		return d.dial(ctx, network, ip, port)
	}
	dialer := net.Dialer{}
	switch network {
	case "udp", "udp4", "udp6":
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), strconv.Itoa(port)))
		if err != nil {
			return nil, err
		}
		udpConn, ok := conn.(*net.UDPConn)
		if !ok {
			conn.Close()
			return nil, fmt.Errorf("unexpected UDP connection type %T", conn)
		}
		return &connectedPacketConn{conn: udpConn}, nil
	default:
		return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), strconv.Itoa(port)))
	}
}

// connectedPacketConn adapts a connected UDP socket to the net.PacketConn
// behavior KCP expects. KCP calls WriteTo with its own resolved remote
// address; a connected socket rejects that, so WriteTo must use the connected
// Write path. The packet still goes only to the address validated at dial time.
//
// The wrapper deliberately does not expose SyscallConn or ReadMsgUDP. kcp-go's
// Linux fast path detects those methods and switches to sendmmsg/recvmmsg,
// which fails with EINVAL when the socket is already connected. Hiding them
// keeps KCP on its portable WriteTo/ReadFrom path.
type connectedPacketConn struct {
	conn *net.UDPConn
}

func (c *connectedPacketConn) Read(p []byte) (int, error)         { return c.conn.Read(p) }
func (c *connectedPacketConn) Write(p []byte) (int, error)        { return c.conn.Write(p) }
func (c *connectedPacketConn) Close() error                       { return c.conn.Close() }
func (c *connectedPacketConn) LocalAddr() net.Addr                { return c.conn.LocalAddr() }
func (c *connectedPacketConn) RemoteAddr() net.Addr               { return c.conn.RemoteAddr() }
func (c *connectedPacketConn) SetDeadline(t time.Time) error      { return c.conn.SetDeadline(t) }
func (c *connectedPacketConn) SetReadDeadline(t time.Time) error  { return c.conn.SetReadDeadline(t) }
func (c *connectedPacketConn) SetWriteDeadline(t time.Time) error { return c.conn.SetWriteDeadline(t) }

func (c *connectedPacketConn) SetReadBuffer(n int) error  { return c.conn.SetReadBuffer(n) }
func (c *connectedPacketConn) SetWriteBuffer(n int) error { return c.conn.SetWriteBuffer(n) }

func (c *connectedPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	return c.conn.ReadFrom(p)
}

func (c *connectedPacketConn) WriteTo(p []byte, _ net.Addr) (int, error) {
	return c.conn.Write(p)
}

// PacketConn is a connected UDP socket that also accepts KCP's WriteTo calls.
type PacketConn interface {
	net.Conn
	net.PacketConn
}

// WrapUDP makes a connected UDP socket usable by KCP. It exists for the E2E
// fixture, which dials its loopback server directly.
func WrapUDP(conn *net.UDPConn) PacketConn {
	return &connectedPacketConn{conn: conn}
}

func (d *Dialer) label() string {
	if d.Label != "" {
		return d.Label
	}
	return "endpoint"
}

func joinAddrs(addrs []netip.Addr) string {
	parts := make([]string, 0, len(addrs))
	for _, ip := range addrs {
		parts = append(parts, ip.String())
	}
	return strings.Join(parts, ", ")
}

// EndpointDialer adapts Dialer to the GOST dialer interface, which calls Dial
// with an empty address for KCP UDP sockets. It always dials Endpoint.
type EndpointDialer struct {
	Inner    *Dialer
	Endpoint string
}

func (d *EndpointDialer) Dial(ctx context.Context, network, _ string) (net.Conn, error) {
	return d.Inner.DialContext(ctx, network, d.Endpoint)
}

// DNSResult describes the startup DNS-rebinding diagnostic.
type DNSResult struct {
	OK     bool
	Name   string
	Detail string
}

// DNSFilterBanner explains a failed loopback-name diagnostic to desktop and
// headless users.
const DNSFilterBanner = "Your DNS resolver or router may block hostnames that resolve to 127.0.0.1. " +
	"Minecraft may not resolve the bridge subdomain. A hosts-file entry can work around this."

const (
	dnsFilterTimeout        = 2 * time.Second
	maxDNSFilterDetail      = 512
	maxDNSFilterFailurePart = 96
)

var dnsFilterProbeNames = [...]string{
	"localtest.me",
	"lvh.me",
	"127.0.0.1.nip.io",
	"127-0-0-1.sslip.io",
	"localhost.direct",
}

type dnsProbeResult struct {
	index int
	addrs []netip.Addr
	err   error
}

// CheckDNSFilter resolves well-known public names that should point at
// 127.0.0.1. All probes must resolve to 127.0.0.1 only. A lookup error, empty
// answer, or non-loopback answer means the system resolver or router may also
// rewrite the bridge subdomain. This is a diagnostic only.
func CheckDNSFilter(ctx context.Context, lookup LookupFunc) DNSResult {
	if lookup == nil {
		lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	names := dnsFilterProbeNames
	lookupCtx, cancel := context.WithTimeout(ctx, dnsFilterTimeout)
	defer cancel()

	results := make([]dnsProbeResult, len(names))
	seen := make([]bool, len(names))
	completed := make(chan dnsProbeResult, len(names))
	for i, name := range names {
		go func(i int, name string) {
			addrs, err := lookup(lookupCtx, name)
			completed <- dnsProbeResult{index: i, addrs: addrs, err: err}
		}(i, name)
	}

	seenCount := 0
collect:
	for seenCount < len(names) {
		select {
		case r := <-completed:
			if !seen[r.index] {
				results[r.index] = r
				seen[r.index] = true
				seenCount++
			}
		case <-lookupCtx.Done():
			for {
				select {
				case r := <-completed:
					if !seen[r.index] {
						results[r.index] = r
						seen[r.index] = true
						seenCount++
					}
				default:
					for i := range names {
						if !seen[i] {
							results[i] = dnsProbeResult{index: i, err: lookupCtx.Err()}
							seen[i] = true
						}
					}
					break collect
				}
			}
		}
	}

	loopback := netip.MustParseAddr("127.0.0.1")
	var failures []string
	for i, name := range names {
		r := results[i]
		var failure string
		switch {
		case r.err != nil:
			failure = fmt.Sprintf("%s: lookup failed: %v", name, r.err)
		case len(r.addrs) == 0:
			failure = fmt.Sprintf("%s: resolved to no addresses", name)
		default:
			onlyLoopback := true
			for _, ip := range r.addrs {
				if ip.Unmap() != loopback {
					onlyLoopback = false
					break
				}
			}
			if onlyLoopback {
				continue
			}
			failure = fmt.Sprintf("%s: resolved to %s", name, joinAddrs(r.addrs))
		}
		failures = append(failures, truncateUTF8(failure, maxDNSFilterFailurePart))
	}
	if len(failures) == 0 {
		return DNSResult{OK: true, Name: names[0]}
	}
	return DNSResult{OK: false, Detail: truncateUTF8(strings.Join(failures, "; "), maxDNSFilterDetail)}
}

const truncationEllipsis = "..."

func truncateUTF8(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	if max <= len(truncationEllipsis) {
		return truncationEllipsis[:max]
	}
	cut := max - len(truncationEllipsis)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + truncationEllipsis
}
