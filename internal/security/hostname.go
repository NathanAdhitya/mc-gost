// Package security owns hostname normalization, URL policy, and public-IP
// filtering. Every hostname that reaches routing or dialing passes through
// this package exactly once.
package security

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

// Host is a routing result derived from a Minecraft handshake host string.
type Host struct {
	// Name is the normalized primary routing hostname.
	Name string
	// Fallback is the normalized Minecraft 26.4 "_o" hostname when it shares
	// the primary's registrable domain. It is only a TXT fallback, never the
	// sole routing key.
	Fallback string
}

// ParseHost normalizes a raw handshake host. The input may contain Forge or
// BungeeCord NUL data, TCPShield suffix data, Minecraft 26.4 query
// properties, an "id@host" prefix, a trailing dot, and IDN characters.
func ParseHost(raw string) (Host, error) {
	// Forge, BungeeCord, and other forwarding data live after the first NUL.
	host := raw
	if i := strings.IndexByte(host, 0); i >= 0 {
		host = host[:i]
	}

	// TCPShield: host///ip:port///timestamp///signature, plus the older
	// leading-/// variant.
	host = strings.TrimPrefix(host, "///")
	if i := strings.Index(host, "///"); i >= 0 {
		host = host[:i]
	}

	// Minecraft 26.4 properties follow the first '?'.
	var fallback string
	if i := strings.IndexByte(host, '?'); i >= 0 {
		fallback = propertyValue(host[i+1:], "_o")
		host = host[:i]
	}
	// Tolerate the pre-26.4 "id@host" form.
	if i := strings.LastIndexByte(host, '@'); i >= 0 {
		host = host[i+1:]
	}

	name, err := NormalizeDomain(host)
	if err != nil {
		return Host{}, err
	}
	h := Host{Name: name}

	if fallback != "" {
		if alt, err := NormalizeDomain(fallback); err == nil && SameSite(name, alt) {
			h.Fallback = alt
		}
	}
	return h, nil
}

// NormalizeHost is ParseHost for callers that do not need the _o fallback.
func NormalizeHost(raw string) (string, error) {
	h, err := ParseHost(raw)
	return h.Name, err
}

// NormalizeDomain validates and normalizes a public DNS hostname. It does not
// accept NUL, query, TCPShield, or "id@host" decorations.
func NormalizeDomain(raw string) (string, error) {
	return normalizeDomain(raw, true)
}

// normalizeDomain validates and normalizes raw. When requirePublic is false,
// localhost and names without a public suffix are accepted for developer mode,
// but the structural DNS-name checks still apply.
func normalizeDomain(raw string, requirePublic bool) (string, error) {
	host := raw
	if host == "" {
		return "", errors.New("empty hostname")
	}
	if len(host) > 1024 {
		return "", errors.New("hostname too long")
	}
	for _, r := range host {
		if r == 0 || unicode.IsControl(r) || unicode.IsSpace(r) || r == '\\' || r == '%' {
			return "", fmt.Errorf("hostname contains invalid character %q", r)
		}
	}
	if strings.ContainsAny(host, ":/?#[]@") {
		return "", fmt.Errorf("hostname %q is not a DNS name", host)
	}
	host = strings.TrimSuffix(host, ".")
	host = strings.ToLower(host)

	ascii, err := idna.Lookup.ToASCII(host)
	if err != nil {
		return "", fmt.Errorf("invalid international hostname: %w", err)
	}
	ascii = strings.ToLower(ascii)
	if _, err := netip.ParseAddr(ascii); err == nil {
		return "", errors.New("IP literals are not allowed")
	}
	if isNumericHost(ascii) {
		return "", errors.New("IP literals are not allowed")
	}
	if err := validateDNSName(ascii, requirePublic); err != nil {
		return "", err
	}
	return ascii, nil
}

func isNumericHost(name string) bool {
	// netip only accepts canonical addresses. Reject all-numeric dotted
	// forms such as 127.1, 127.0.1, and 0x7f.0.0.1, which getaddrinfo would
	// resolve as IPv4.
	for _, label := range strings.Split(name, ".") {
		if _, err := strconv.ParseUint(label, 0, 32); err != nil {
			return false
		}
	}
	return true
}

func validateDNSName(name string, requirePublic bool) error {
	if name == "" {
		return errors.New("empty hostname")
	}
	if len(name) > 253 {
		return errors.New("hostname longer than 253 characters")
	}
	labels := strings.Split(name, ".")
	for _, label := range labels {
		if label == "" {
			return errors.New("hostname contains an empty label")
		}
		if len(label) > 63 {
			return errors.New("hostname label longer than 63 characters")
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
				continue
			}
			return fmt.Errorf("hostname contains invalid label %q", label)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("hostname label %q starts or ends with a hyphen", label)
		}
	}
	if !requirePublic {
		return nil
	}
	if name == "localhost" || strings.HasSuffix(name, ".localhost") {
		return errors.New("localhost is not a public hostname")
	}
	if _, err := publicsuffix.EffectiveTLDPlusOne(name); err != nil {
		return fmt.Errorf("hostname has no registrable domain: %w", err)
	}
	return nil
}

// isPublicName reports whether name satisfies the public-hostname policy.
func isPublicName(name string) bool {
	if name == "localhost" || strings.HasSuffix(name, ".localhost") {
		return false
	}
	_, err := publicsuffix.EffectiveTLDPlusOne(name)
	return err == nil
}

// NormalizeEndpointHost validates a config or tunnel endpoint host. Without
// developer mode it accepts only a public IP literal or public DNS name. In
// developer mode private IPs, localhost, and internal DNS names are accepted
// with a warning.
func NormalizeEndpointHost(raw string, policy *Policy) (string, error) {
	trimmed := strings.Trim(raw, "[]")
	if ip, err := netip.ParseAddr(trimmed); err == nil {
		if !IsPublicIP(ip) {
			if !policy.allowedUnsafe("allowing non-public endpoint IP %s", ip) {
				return "", errors.New("IP literal must be public")
			}
			return ip.String(), nil
		}
		if policy.DeveloperMode() {
			policy.Warnf("allowing endpoint IP literal %s", ip)
		}
		return ip.String(), nil
	}
	if policy.DeveloperMode() {
		host, err := normalizeDomain(raw, false)
		if err != nil {
			return "", err
		}
		if !isPublicName(host) {
			policy.Warnf("allowing non-public endpoint hostname %q", host)
		}
		return host, nil
	}
	return NormalizeDomain(raw)
}

// SameSite reports whether two normalized hostnames share a registrable
// domain. The public suffix list includes private suffixes, so
// foo.github.io and bar.github.io do not match.
func SameSite(a, b string) bool {
	ea, err := publicsuffix.EffectiveTLDPlusOne(strings.TrimSuffix(a, "."))
	if err != nil {
		return false
	}
	eb, err := publicsuffix.EffectiveTLDPlusOne(strings.TrimSuffix(b, "."))
	if err != nil {
		return false
	}
	return strings.EqualFold(ea, eb)
}

// ValidateConfigURL enforces the strict config URL policy. handshakeHost must
// already be normalized. Every redirect hop is validated with the same
// function.
func ValidateConfigURL(raw, handshakeHost string) (*url.URL, error) {
	return ValidateConfigURLWithPolicy(raw, handshakeHost, nil)
}

// ValidateConfigURLWithPolicy enforces the config URL policy using policy.
// Without developer mode it is identical to ValidateConfigURL. In developer
// mode scheme, port, host-scope, userinfo, and fragment deviations are logged
// as warnings and allowed; malformed URLs and resource bounds still fail.
func ValidateConfigURLWithPolicy(raw, handshakeHost string, policy *Policy) (*url.URL, error) {
	dev := policy.DeveloperMode()
	if len(raw) > 2048 {
		return nil, errors.New("config URL longer than 2048 characters")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid config URL: %w", err)
	}
	if !u.IsAbs() || u.Opaque != "" {
		return nil, errors.New("config URL must be absolute")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
	case "http":
		if !dev {
			return nil, errors.New("config URL must use https")
		}
		policy.Warnf("allowing non-HTTPS config URL")
	default:
		return nil, errors.New("config URL must use http or https")
	}
	if u.User != nil {
		if !dev {
			return nil, errors.New("config URL must not contain userinfo")
		}
		policy.Warnf("allowing config URL with userinfo")
	}
	if u.Fragment != "" || strings.Contains(u.RawQuery, "#") {
		if !dev {
			return nil, errors.New("config URL must not contain a fragment")
		}
		policy.Warnf("allowing config URL with a fragment")
	}
	if u.Host == "" || strings.Contains(u.Host, "%") {
		return nil, errors.New("config URL has an invalid host")
	}
	port := u.Port()
	if port != "" && port != "443" {
		portNum, err := strconv.Atoi(port)
		if err != nil || portNum < 1 || portNum > 65535 {
			return nil, errors.New("config URL has an invalid port")
		}
		if !dev {
			return nil, errors.New("config URL must use port 443")
		}
		policy.Warnf("allowing config URL on port %d", portNum)
	}

	hostRaw := u.Hostname()
	var host string
	if ip, err := netip.ParseAddr(strings.Trim(hostRaw, "[]")); err == nil {
		if !dev {
			return nil, errors.New("config URL host: IP literals are not allowed")
		}
		policy.Warnf("allowing IP-literal config host %s", ip)
		if !IsPublicIP(ip) {
			policy.Warnf("allowing non-public config host IP %s", ip)
		}
		policy.Warnf("skipping same-site check for config host IP %s", ip)
		host = ip.String()
	} else {
		if dev {
			host, err = normalizeDomain(hostRaw, false)
		} else {
			host, err = NormalizeDomain(hostRaw)
		}
		if err != nil {
			return nil, fmt.Errorf("config URL host: %w", err)
		}
		if !SameSite(host, handshakeHost) {
			if !dev {
				return nil, fmt.Errorf("config host %q is not on the same domain as %q", host, handshakeHost)
			}
			policy.Warnf("allowing config host %q outside handshake domain %q", host, handshakeHost)
		}
		if dev && !isPublicName(host) {
			policy.Warnf("allowing non-public config hostname %q", host)
		}
	}

	if port != "" && port != "443" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	} else {
		u.Host = host
	}
	u.Scheme = scheme
	u.Fragment = ""
	return u, nil
}

func propertyValue(query, key string) string {
	for _, part := range strings.Split(query, "&") {
		k, v, ok := strings.Cut(part, "=")
		if ok && k == key {
			decoded, err := url.PathUnescape(v)
			if err != nil {
				return ""
			}
			return decoded
		}
	}
	return ""
}
