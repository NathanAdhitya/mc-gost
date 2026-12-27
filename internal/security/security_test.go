package security

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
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
		"::ffff:1.1.1.1", "2001:1:1::1", "2003::1",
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
		"2001::1", "64:ff9b::1", "2002::1", "2001:1::1", "::ffff:127.0.0.1",
	}
	for _, s := range private {
		if IsPublicIP(netip.MustParseAddr(s)) {
			t.Errorf("IsPublicIP(%s) = true", s)
		}
	}
	if IsPublicIP(netip.Addr{}) {
		t.Error("IsPublicIP(invalid) = true")
	}
}

func TestIsPublicIPSpecialUseBoundaries(t *testing.T) {
	tests := []struct {
		addr string
		want bool
	}{
		// 0.0.0.0/8
		{"0.0.0.0", false},
		{"0.255.255.255", false},
		{"1.0.0.0", true},
		// 10.0.0.0/8
		{"9.255.255.255", true},
		{"10.0.0.0", false},
		{"10.255.255.255", false},
		{"11.0.0.0", true},
		// 100.64.0.0/10
		{"100.63.255.255", true},
		{"100.64.0.0", false},
		{"100.127.255.255", false},
		{"100.128.0.0", true},
		// 127.0.0.0/8
		{"126.255.255.255", true},
		{"127.0.0.0", false},
		{"127.255.255.255", false},
		{"128.0.0.0", true},
		// 169.254.0.0/16
		{"169.253.255.255", true},
		{"169.254.0.0", false},
		{"169.254.255.255", false},
		{"169.255.0.0", true},
		// 172.16.0.0/12
		{"172.15.255.255", true},
		{"172.16.0.0", false},
		{"172.31.255.255", false},
		{"172.32.0.0", true},
		// 192.0.0.0/24
		{"191.255.255.255", true},
		{"192.0.0.0", false},
		{"192.0.0.255", false},
		{"192.0.1.0", true},
		// 192.0.2.0/24
		{"192.0.1.255", true},
		{"192.0.2.0", false},
		{"192.0.2.255", false},
		{"192.0.3.0", true},
		// 192.88.99.0/24
		{"192.88.98.255", true},
		{"192.88.99.0", false},
		{"192.88.99.255", false},
		{"192.88.100.0", true},
		// 192.168.0.0/16
		{"192.167.255.255", true},
		{"192.168.0.0", false},
		{"192.168.255.255", false},
		{"192.169.0.0", true},
		// 198.18.0.0/15
		{"198.17.255.255", true},
		{"198.18.0.0", false},
		{"198.19.255.255", false},
		{"198.20.0.0", true},
		// 198.51.100.0/24
		{"198.51.99.255", true},
		{"198.51.100.0", false},
		{"198.51.100.255", false},
		{"198.51.101.0", true},
		// 203.0.113.0/24
		{"203.0.112.255", true},
		{"203.0.113.0", false},
		{"203.0.113.255", false},
		{"203.0.114.0", true},
		// 224.0.0.0/4 and 240.0.0.0/4
		{"223.255.255.255", true},
		{"224.0.0.0", false},
		{"239.255.255.255", false},
		{"240.0.0.0", false},
		{"255.255.255.255", false},
		// 2000::/3 and special IPv6 boundaries
		{"1fff:ffff:ffff:ffff:ffff:ffff:ffff:ffff", false},
		{"2000::", true},
		{"2000::1", true},
		{"2001::", false},
		{"2001:0:ffff:ffff:ffff:ffff:ffff:ffff", false},
		{"2001:1::", false},
		{"2001:1:0:ffff:ffff:ffff:ffff:ffff", false},
		{"2001:1:1::1", true},
		{"2001:1:ffff:ffff:ffff:ffff:ffff:ffff", true},
		{"2001:2::", false},
		{"2001:2:1::1", true},
		{"2001:3::", false},
		{"2001:3:ffff:ffff:ffff:ffff:ffff:ffff", false},
		{"2001:4:112::", false},
		{"2001:4:113::", true},
		{"2001:10::", false},
		{"2001:1f:ffff:ffff:ffff:ffff:ffff:ffff", false},
		{"2001:20::", false},
		{"2001:2f:ffff:ffff:ffff:ffff:ffff:ffff", false},
		{"2001:30::", false},
		{"2001:3f:ffff:ffff:ffff:ffff:ffff:ffff", false},
		{"2001:40::1", true},
		{"2001:db7:ffff:ffff:ffff:ffff:ffff:ffff", true},
		{"2001:db8::", false},
		{"2001:db8:ffff:ffff:ffff:ffff:ffff:ffff", false},
		{"2001:db9::1", true},
		{"2002::", false},
		{"2002:ffff:ffff:ffff:ffff:ffff:ffff:ffff", false},
		{"2001:ffff::1", true},
		{"2003::1", true},
		{"3fff::", false},
		{"3fff:fff:ffff:ffff:ffff:ffff:ffff:ffff", false},
		{"3fff:1000::1", true},
		{"100::1", false},
		{"64:ff9b::1", false},
		{"::ffff:127.0.0.1", false},
		{"::ffff:1.1.1.1", true},
	}
	for _, tt := range tests {
		addr := netip.MustParseAddr(tt.addr)
		if got := IsPublicIP(addr); got != tt.want {
			t.Errorf("IsPublicIP(%s) = %v, want %v", tt.addr, got, tt.want)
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
	loopback := netip.MustParseAddr("127.0.0.1")
	rewritten := netip.MustParseAddr("203.0.113.9")
	probeNames := []string{
		"localtest.me",
		"lvh.me",
		"127.0.0.1.nip.io",
		"127-0-0-1.sslip.io",
		"localhost.direct",
	}
	var otherProbes sync.WaitGroup
	// Only the single "partial failures aggregate in probe order" case uses
	// this WaitGroup: its lvh.me probe blocks once while the other four probes
	// each call Done exactly once, balancing Add(len(probeNames)-1).
	otherProbes.Add(len(probeNames) - 1)
	tests := []struct {
		name       string
		answer     func(host string) ([]netip.Addr, error)
		wantOK     bool
		wantDetail []string
		wantOrder  []string
	}{
		{
			name: "all pass",
			answer: func(string) ([]netip.Addr, error) {
				return []netip.Addr{loopback}, nil
			},
			wantOK: true,
		},
		{
			name: "one lookup error",
			answer: func(host string) ([]netip.Addr, error) {
				if host == "lvh.me" {
					return nil, errors.New("resolver blocked")
				}
				return []netip.Addr{loopback}, nil
			},
			wantDetail: []string{"lvh.me", "resolver blocked"},
		},
		{
			name: "empty answer",
			answer: func(host string) ([]netip.Addr, error) {
				if host == "127.0.0.1.nip.io" {
					return nil, nil
				}
				return []netip.Addr{loopback}, nil
			},
			wantDetail: []string{"127.0.0.1.nip.io", "no addresses"},
		},
		{
			name: "non-loopback answer",
			answer: func(host string) ([]netip.Addr, error) {
				if host == "127-0-0-1.sslip.io" {
					return []netip.Addr{rewritten}, nil
				}
				return []netip.Addr{loopback}, nil
			},
			wantDetail: []string{"127-0-0-1.sslip.io", rewritten.String()},
		},
		{
			name: "loopback plus extra non-loopback",
			answer: func(host string) ([]netip.Addr, error) {
				if host == "localhost.direct" {
					return []netip.Addr{loopback, rewritten}, nil
				}
				return []netip.Addr{loopback}, nil
			},
			wantDetail: []string{"localhost.direct", rewritten.String()},
		},
		{
			name: "partial failures aggregate in probe order",
			answer: func(host string) ([]netip.Addr, error) {
				if host == "lvh.me" {
					// Let every other probe finish first so completion order
					// differs from probe order without a wall-clock sleep.
					otherProbes.Wait()
					return nil, errors.New("blocked")
				}
				otherProbes.Done()
				switch host {
				case "127.0.0.1.nip.io":
					return []netip.Addr{rewritten}, nil
				case "localhost.direct":
					return nil, nil
				default:
					return []netip.Addr{loopback}, nil
				}
			},
			wantDetail: []string{"lvh.me", "blocked", "127.0.0.1.nip.io", rewritten.String(), "localhost.direct", "no addresses"},
			wantOrder:  []string{"lvh.me", "127.0.0.1.nip.io", "localhost.direct"},
		},
		{
			name: "long detail is bounded",
			answer: func(host string) ([]netip.Addr, error) {
				if host == "localtest.me" {
					return nil, errors.New(strings.Repeat("x", 4096))
				}
				return []netip.Addr{loopback}, nil
			},
			wantDetail: []string{"localtest.me"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CheckDNSFilter(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
				return tt.answer(host)
			})
			if got.OK != tt.wantOK {
				t.Fatalf("CheckDNSFilter OK = %v, want %v; result=%+v", got.OK, tt.wantOK, got)
			}
			if got.OK {
				if got.Name != probeNames[0] {
					t.Errorf("Name = %q, want %q", got.Name, probeNames[0])
				}
				if got.Detail != "" {
					t.Errorf("Detail = %q, want empty on success", got.Detail)
				}
				return
			}
			if got.Detail == "" {
				t.Fatal("failed diagnostic has empty Detail")
			}
			if len(got.Detail) > maxDNSFilterDetail {
				t.Errorf("Detail length = %d, want <= %d", len(got.Detail), maxDNSFilterDetail)
			}
			for _, want := range tt.wantDetail {
				if !strings.Contains(got.Detail, want) {
					t.Errorf("Detail %q does not contain %q", got.Detail, want)
				}
			}
			for i := 1; i < len(tt.wantOrder); i++ {
				prev := strings.Index(got.Detail, tt.wantOrder[i-1])
				next := strings.Index(got.Detail, tt.wantOrder[i])
				if prev < 0 || next < 0 || prev >= next {
					t.Errorf("Detail %q order of %q before %q is not deterministic", got.Detail, tt.wantOrder[i-1], tt.wantOrder[i])
				}
			}
		})
	}
}

func TestCheckDNSFilterUsesSharedDeadline(t *testing.T) {
	loopback := netip.MustParseAddr("127.0.0.1")
	start := time.Now()
	var mu sync.Mutex
	deadlines := make(map[string]time.Time)
	res := CheckDNSFilter(context.Background(), func(ctx context.Context, host string) ([]netip.Addr, error) {
		deadline, ok := ctx.Deadline()
		if !ok {
			return nil, errors.New("missing deadline")
		}
		mu.Lock()
		deadlines[host] = deadline
		mu.Unlock()
		return []netip.Addr{loopback}, nil
	})
	if !res.OK {
		t.Fatalf("CheckDNSFilter failed: %+v", res)
	}
	if len(deadlines) != len(dnsFilterProbeNames) {
		t.Fatalf("lookup calls = %d, want %d", len(deadlines), len(dnsFilterProbeNames))
	}
	var shared time.Time
	for _, name := range dnsFilterProbeNames {
		dl, ok := deadlines[name]
		if !ok {
			t.Fatalf("no deadline recorded for %s", name)
		}
		if shared.IsZero() {
			shared = dl
		} else if !dl.Equal(shared) {
			t.Errorf("%s deadline = %v, want shared %v", name, dl, shared)
		}
	}
	if shared.Before(start.Add(1500*time.Millisecond)) || shared.After(start.Add(2*time.Second+200*time.Millisecond)) {
		t.Errorf("shared deadline = %v, want about 2s after %v", shared, start)
	}
}

func TestCheckDNSFilterTimeout(t *testing.T) {
	parent, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	res := CheckDNSFilter(parent, func(ctx context.Context, _ string) ([]netip.Addr, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	if res.OK {
		t.Fatalf("timed-out diagnostic OK: %+v", res)
	}
	if len(res.Detail) > maxDNSFilterDetail {
		t.Errorf("Detail length = %d, want <= %d", len(res.Detail), maxDNSFilterDetail)
	}
	for _, name := range dnsFilterProbeNames {
		if !strings.Contains(res.Detail, name) {
			t.Errorf("Detail %q does not name %s", res.Detail, name)
		}
	}
	if !strings.Contains(res.Detail, "deadline exceeded") {
		t.Errorf("Detail %q does not mention the deadline", res.Detail)
	}
}

func TestCheckDNSFilterReturnsAroundDeadlineWithBlockedLookup(t *testing.T) {
	loopback := netip.MustParseAddr("127.0.0.1")
	const deadline = 200 * time.Millisecond
	parent, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()

	release := make(chan struct{})
	blockedDone := make(chan struct{})
	defer func() {
		close(release)
		<-blockedDone
	}()

	start := time.Now()
	res := CheckDNSFilter(parent, func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "localtest.me" {
			defer close(blockedDone)
			select {
			case <-release:
			case <-time.After(2 * time.Second):
			}
			return []netip.Addr{loopback}, nil
		}
		return []netip.Addr{loopback}, nil
	})
	elapsed := time.Since(start)
	if res.OK {
		t.Fatalf("diagnostic OK despite blocked probe: %+v", res)
	}
	if elapsed > time.Second {
		t.Errorf("CheckDNSFilter returned after %s, want around %s deadline", elapsed, deadline)
	}
	if !strings.Contains(res.Detail, "localtest.me") || !strings.Contains(res.Detail, "deadline exceeded") {
		t.Errorf("Detail %q does not attribute localtest.me to deadline exceeded", res.Detail)
	}
}

func TestTruncateUTF8Multibyte(t *testing.T) {
	tests := []struct {
		in   string
		max  int
		want string
	}{
		{"abcdef", 6, "abcdef"},
		{"abcdef", 5, "ab..."},
		{"你好", 0, ""},
		{"你好", 1, "."},
		{"你好", 2, ".."},
		{"你好", 3, "..."},
		{"你好", 4, "..."},
		{"ééé", 5, "é..."},
		{"你好世界", 9, "你好..."},
		{"你好世界", 10, "你好..."},
	}
	for _, tt := range tests {
		got := truncateUTF8(tt.in, tt.max)
		if got != tt.want {
			t.Errorf("truncateUTF8(%q, %d) = %q, want %q", tt.in, tt.max, got, tt.want)
		}
		if len(got) > tt.max {
			t.Errorf("truncateUTF8(%q, %d) length = %d, want <= %d", tt.in, tt.max, len(got), tt.max)
		}
		if !utf8.ValidString(got) {
			t.Errorf("truncateUTF8(%q, %d) = %q is not valid UTF-8", tt.in, tt.max, got)
		}
	}
	sample := "a你b好c世d界e"
	for max := 0; max <= len(sample)+2; max++ {
		got := truncateUTF8(sample, max)
		if len(got) > max {
			t.Errorf("truncateUTF8(%q, %d) length = %d, want <= %d", sample, max, len(got), max)
		}
		if !utf8.ValidString(got) {
			t.Errorf("truncateUTF8(%q, %d) = %q is not valid UTF-8", sample, max, got)
		}
	}
}
