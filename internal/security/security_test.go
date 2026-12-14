package security

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
)

func TestParseHost(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		want     string
		fallback string
		wantErr  bool
	}{
		{"plain", "mc.example.com", "mc.example.com", "", false},
		{"trailing dot", "mc.example.com.", "mc.example.com", "", false},
		{"uppercase", "MC.Example.COM", "mc.example.com", "", false},
		{"forge fml", "mc.example.com\x00FML\x00", "mc.example.com", "", false},
		{"forge fml2", "mc.example.com\x00FML2\x00", "mc.example.com", "", false},
		{"forge fml3", "mc.example.com\x00FML3\x00", "mc.example.com", "", false},
		{"lexforge", "mc.example.com\x00FORGE", "mc.example.com", "", false},
		{"bungee", "mc.example.com\x00192.0.2.1\x00uuid\x00[]", "mc.example.com", "", false},
		{"tcpshield", "mc.example.com///203.0.113.5:51234///1700000000///sig", "mc.example.com", "", false},
		{"tcpshield leading", "///mc.example.com///203.0.113.5:51234///s", "mc.example.com", "", false},
		{"26.4 properties", "mc.example.com?_id=abc&_o=other.example.com", "mc.example.com", "other.example.com", false},
		{"26.4 cross-site _o ignored", "mc.example.com?_o=example.net", "mc.example.com", "", false},
		{"id@host", "abc@mc.example.com", "mc.example.com", "", false},
		{"idn", "münchen.example.com", "xn--mnchen-3ya.example.com", "", false},
		{"empty", "", "", "", true},
		{"localhost", "localhost", "", "", true},
		{"ip literal", "127.0.0.1", "", "", true},
		{"short ip literal", "127.1", "", "", true},
		{"hex ip literal", "0x7f.0.0.1", "", "", true},
		{"integer ip literal", "2130706433", "", "", true},
		{"fullwidth ip literal", "１２７.１", "", "", true},
		{"ipv6 literal", "[::1]", "", "", true},
		{"port embedded", "mc.example.com:25565", "", "", true},
		{"single label", "example", "", "", true},
		{"empty label", "mc..example.com", "", "", true},
		{"space", "mc .example.com", "", "", true},
		{"backslash", `mc\example.com`, "", "", true},
		{"percent", "mc%2eexample.com", "", "", true},
		{"nul only", "\x00", "", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseHost(tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ParseHost(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if got.Name != tt.want {
				t.Errorf("ParseHost(%q) = %q, want %q", tt.in, got.Name, tt.want)
			}
			if got.Fallback != tt.fallback {
				t.Errorf("ParseHost(%q) fallback = %q, want %q", tt.in, got.Fallback, tt.fallback)
			}
		})
	}
}

func TestParseHostLong(t *testing.T) {
	valid := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 40) + ".com"
	if len(valid) > 253 {
		t.Fatalf("fixture too long: %d", len(valid))
	}
	if _, err := ParseHost(valid); err != nil {
		t.Fatalf("valid long host rejected: %v", err)
	}
	invalid := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 63) + ".com"
	if len(invalid) <= 253 {
		t.Fatalf("fixture not long enough: %d", len(invalid))
	}
	if _, err := ParseHost(invalid); err == nil {
		t.Fatal("254+ byte host accepted")
	}
}

func TestSameSite(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"mc.example.com", "config.example.com", true},
		{"mc.example.com", "example.net", false},
		{"foo.github.io", "bar.github.io", false},
		{"foo.github.io", "config.foo.github.io", true},
		{"a.example.co.uk", "b.example.co.uk", true},
		{"a.co.uk", "b.co.uk", false},
		{"a.co.uk", "b.co.jp", false},
	}
	for _, tt := range tests {
		if got := SameSite(tt.a, tt.b); got != tt.want {
			t.Errorf("SameSite(%q,%q) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestValidateConfigURL(t *testing.T) {
	const hs = "mc.example.com"
	ok := []string{
		"https://config.example.com/mc-gost/config.json",
		"https://config.example.com:443/mc-gost/config.json",
		"https://config.example.com/mc-gost/config.json?x=1",
	}
	for _, raw := range ok {
		if _, err := ValidateConfigURL(raw, hs); err != nil {
			t.Errorf("ValidateConfigURL(%q) rejected: %v", raw, err)
		}
	}
	bad := []string{
		"http://config.example.com/config.json",
		"https://config.example.com:8443/config.json",
		"https://user:pass@config.example.com/config.json",
		"https://config.example.com/config.json#frag",
		"https://config.example.com/%zz",
		"https://config.example.net/config.json",
		"https://127.0.0.1/config.json",
		"https://config.example.com.evil.net/config.json",
		"https://config.example.com:443@evil.example.net/config.json",
	}
	for _, raw := range bad {
		if _, err := ValidateConfigURL(raw, hs); err == nil {
			t.Errorf("ValidateConfigURL(%q) accepted", raw)
		}
	}
}

func TestIsPublicIP(t *testing.T) {
	public := []string{
		"1.1.1.1", "8.8.8.8", "93.184.216.34", "2606:4700:4700::1111",
	}
	for _, s := range public {
		if !IsPublicIP(netip.MustParseAddr(s)) {
			t.Errorf("IsPublicIP(%s) = false", s)
		}
	}
	private := []string{
		"0.0.0.0", "10.0.0.1", "100.64.0.1", "127.0.0.1", "169.254.169.254",
		"172.16.0.1", "192.168.1.1", "192.0.2.1", "198.18.0.1",
		"198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "255.255.255.255",
		"::1", "::", "fc00::1", "fe80::1", "ff02::1", "2001:db8::1",
		"2001::1", "64:ff9b::1",
	}
	for _, s := range private {
		if IsPublicIP(netip.MustParseAddr(s)) {
			t.Errorf("IsPublicIP(%s) = true", s)
		}
	}
}

func TestDialerRejectsPrivate(t *testing.T) {
	d := &Dialer{Lookup: func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}, Label: "tunnel endpoint"}
	_, err := d.DialContext(context.Background(), "tcp", "tunnel.example.com:8443")
	if err == nil {
		t.Fatal("private endpoint dialed")
	}
	if !strings.Contains(err.Error(), "points at this app") {
		t.Errorf("error lacks self-connect hint: %v", err)
	}

	configDialer := &Dialer{Lookup: func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}, Label: "config host"}
	_, err = configDialer.DialContext(context.Background(), "tcp", "config.example.com:443")
	if err == nil || !strings.Contains(err.Error(), "wildcard A") {
		t.Errorf("config error lacks wildcard hint: %v", err)
	}
}

func TestDialerRejectsRebinding(t *testing.T) {
	calls := 0
	d := &Dialer{Lookup: func(context.Context, string) ([]netip.Addr, error) {
		calls++
		return []netip.Addr{netip.MustParseAddr("192.168.1.1")}, nil
	}}
	_, err := d.DialContext(context.Background(), "tcp", "config.example.com:443")
	if err == nil {
		t.Fatal("rebound address dialed")
	}
	if calls != 1 {
		t.Fatalf("lookup called %d times, want 1", calls)
	}
}

func TestCheckDNSFilter(t *testing.T) {
	ok := CheckDNSFilter(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "localtest.me" {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
		return nil, errors.New("blocked")
	})
	if !ok.OK {
		t.Fatalf("expected OK diagnostic: %+v", ok)
	}

	blocked := CheckDNSFilter(context.Background(), func(context.Context, string) ([]netip.Addr, error) {
		return nil, errors.New("blocked")
	})
	if blocked.OK || blocked.Detail == "" {
		t.Fatalf("expected blocked diagnostic with detail: %+v", blocked)
	}

	rewritten := CheckDNSFilter(context.Background(), func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("203.0.113.9")}, nil
	})
	if rewritten.OK {
		t.Fatalf("expected non-loopback diagnostic: %+v", rewritten)
	}

	partial := CheckDNSFilter(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "localtest.me" {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
		if host == "lvh.me" {
			return []netip.Addr{netip.MustParseAddr("203.0.113.9")}, nil
		}
		return nil, errors.New("blocked")
	})
	if partial.OK {
		t.Fatalf("expected partial-rewrite diagnostic: %+v", partial)
	}
}
