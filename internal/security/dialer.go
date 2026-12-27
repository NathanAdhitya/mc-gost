package security

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// IsPublicIP reports whether ip is a globally routable address. Loopback,
// private, link-local, carrier-grade NAT, multicast, documentation,
// benchmarking, and reserved ranges are rejected.
func IsPublicIP(ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return false
	}

	if ip.Is4() {
		b := ip.As4()
		switch {
		case b[0] == 0: // 0.0.0.0/8
			return false
		case b[0] == 100 && b[1] >= 64 && b[1] <= 127: // 100.64.0.0/10
			return false
		case b[0] == 169 && b[1] == 254: // link-local (covered above, kept explicit)
			return false
		case b[0] == 192 && b[1] == 0 && b[2] == 0: // 192.0.0.0/24
			return false
		case b[0] == 192 && b[1] == 0 && b[2] == 2: // TEST-NET-1
			return false
		case b[0] == 192 && b[1] == 88 && b[2] == 99: // 6to4 relay anycast
			return false
		case b[0] == 198 && (b[1] == 18 || b[1] == 19): // benchmarking
			return false
		case b[0] == 198 && b[1] == 51 && b[2] == 100: // TEST-NET-2
			return false
		case b[0] == 203 && b[1] == 0 && b[2] == 113: // TEST-NET-3
			return false
		case b[0] >= 240: // 240.0.0.0/4 and broadcast
			return false
		}
		return true
	}

	// IPv6: accept only global unicast 2000::/3, and exclude well-known
	// transition, documentation, and reserved prefixes.
	if !ip.Is6() || ip.As16()[0]&0xe0 != 0x20 {
		return false
	}
	for _, prefix := range ipv6Blocked {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

var ipv6Blocked = mustPrefixes(
	"2001::/32",       // Teredo
	"2001:db8::/32",   // documentation
	"2001:10::/28",    // ORCHID
	"2001:20::/28",    // ORCHIDv2
	"2001:2::/48",     // benchmarking
	"2001:3::/32",     // AMT
	"2001:4:112::/48", // AS112
	"2001:30::/28",    // Drone remote ID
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

// DialContext resolves addr and dials the first reachable public address.
// network is "tcp" or "udp"; UDP returns a connected *net.UDPConn, which is
// also a net.PacketConn for KCP.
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

	dev := d.Policy.DeveloperMode()
	var allowed []netip.Addr
	var rejected []netip.Addr
	for _, ip := range addrs {
		ip = ip.Unmap()
		if IsPublicIP(ip) {
			allowed = append(allowed, ip)
			continue
		}
		if dev {
			d.Policy.Warnf("allowing non-public address %s for %s %q", ip, d.label(), host)
			allowed = append(allowed, ip)
			continue
		}
		rejected = append(rejected, ip)
	}
	if len(allowed) == 0 {
		loopbackOnly := true
		for _, ip := range rejected {
			if !ip.Unmap().IsLoopback() {
				loopbackOnly = false
				break
			}
		}
		if loopbackOnly && d.label() == "tunnel endpoint" {
			return nil, fmt.Errorf("%s %q resolves to loopback (%s): the tunnel endpoint points at this app; give it an explicit public record outside any wildcard A record",
				d.label(), host, joinAddrs(rejected))
		}
		return nil, fmt.Errorf("%s %q resolves only to private or reserved addresses (%s); a wildcard A record for the game host may be catching this name — give it an explicit public record",
			d.label(), host, joinAddrs(rejected))
	}

	var lastErr error
	for _, ip := range allowed {
		switch network {
		case "udp", "udp4", "udp6":
			conn, err := net.DialUDP(network, nil, &net.UDPAddr{IP: ip.AsSlice(), Port: portNum, Zone: ip.Zone()})
			if err == nil {
				return &connectedPacketConn{conn: conn}, nil
			}
			lastErr = err
		default:
			dialer := net.Dialer{Timeout: d.timeout()}
			conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
	}
	return nil, fmt.Errorf("dial %s %q: %w", d.label(), host, lastErr)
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

// CheckDNSFilter resolves well-known public names that should point at
// 127.0.0.1. A blocked or rewritten answer means the system resolver or router
// may also rewrite the bridge subdomain. This is a diagnostic only.
func CheckDNSFilter(ctx context.Context, lookup LookupFunc) DNSResult {
	if lookup == nil {
		lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	names := []string{
		"localtest.me",
		"lvh.me",
		"127.0.0.1.nip.io",
		"127-0-0-1.sslip.io",
		"localhost.direct",
	}
	var last string
	okName := ""
	sawLoopback, sawNonLoopback := false, false
	for _, name := range names {
		lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		addrs, err := lookup(lookupCtx, name)
		cancel()
		if err != nil {
			last = fmt.Sprintf("%s: %v", name, err)
			continue
		}
		foundLoopback := false
		for _, ip := range addrs {
			if ip.Unmap().Is4() && ip.Unmap() == netip.MustParseAddr("127.0.0.1") {
				foundLoopback = true
				break
			}
		}
		if foundLoopback {
			sawLoopback = true
			if okName == "" {
				okName = name
			}
			continue
		}
		if len(addrs) > 0 {
			sawNonLoopback = true
			last = fmt.Sprintf("%s resolved to %s", name, joinAddrs(addrs))
		}
	}
	if sawLoopback && !sawNonLoopback {
		return DNSResult{OK: true, Name: okName}
	}
	if last == "" {
		last = "no loopback test name resolved"
	}
	return DNSResult{OK: false, Detail: last}
}
