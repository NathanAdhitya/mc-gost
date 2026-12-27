package discovery

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mc-gost/internal/config"
	"mc-gost/internal/security"
)

const testConfigBody = `{"version":1,"host":"tunnel.example.com","port":8443,"crypt":"aes","key":"0123456789abcdef","mode":"fast"}`

type fakeResolver struct {
	mu      sync.Mutex
	records map[string][]string
	errs    map[string]error
	calls   map[string]int
	hook    func(name string)
}

func newFakeResolver() *fakeResolver {
	return &fakeResolver{
		records: make(map[string][]string),
		errs:    make(map[string]error),
		calls:   make(map[string]int),
	}
}

func (r *fakeResolver) set(name string, records ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records[name] = records
}

func (r *fakeResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	r.mu.Lock()
	r.calls[name]++
	hook := r.hook
	records := append([]string(nil), r.records[name]...)
	err := r.errs[name]
	r.mu.Unlock()

	if hook != nil {
		hook(name)
	}
	if err != nil {
		return nil, err
	}
	return records, nil
}

func (r *fakeResolver) callCount(name string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[name]
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Unix(1700000000, 0).UTC()}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type testEnv struct {
	server *httptest.Server
	roots  *x509.CertPool
	dial   func(ctx context.Context, network, addr string) (net.Conn, error)
	http   atomic.Int64
}

func newTestEnv(t *testing.T, handler http.HandlerFunc) *testEnv {
	t.Helper()
	roots, cert := newTestCertificate(t)
	env := &testEnv{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.http.Add(1)
		handler(w, r)
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	env.server = srv
	env.roots = roots
	target := srv.Listener.Addr().String()
	env.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "config.example.com:443" {
			return nil, fmt.Errorf("unexpected dial target %q", addr)
		}
		var d net.Dialer
		return d.DialContext(ctx, network, target)
	}
	return env
}

func newTestCertificate(t *testing.T) (*x509.CertPool, tls.Certificate) {
	t.Helper()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "mc-gost discovery test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA certificate: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse CA certificate: %v", err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "config.example.com"},
		DNSNames:     []string{"config.example.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create leaf certificate: %v", err)
	}

	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return pool, tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}
}

func writeTestConfig(w http.ResponseWriter, _ *http.Request) {
	_, _ = io.WriteString(w, testConfigBody)
}

func testOptions(r TXTResolver, env *testEnv) Options {
	return Options{
		Resolver:      r,
		Dial:          env.dial,
		TLSRootCAs:    env.roots,
		RatePerSecond: 1_000_000,
	}
}

func TestDeveloperModeFetchesOverHTTPFromLoopback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(writeTestConfig))
	defer server.Close()

	r := newFakeResolver()
	r.set("play.example.com", "gost="+server.URL+"/config.json;")
	if _, err := New(Options{Resolver: r, RatePerSecond: 1_000_000}).Get(context.Background(), "play.example.com", ""); err == nil {
		t.Fatal("strict discovery accepted an HTTP loopback config URL")
	}

	var warnings []string
	var mu sync.Mutex
	p := security.NewPolicy(func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		warnings = append(warnings, fmt.Sprintf(format, args...))
	})
	p.SetDeveloperMode(true)
	d := New(Options{Resolver: r, Policy: p, RatePerSecond: 1_000_000})
	cfg, err := d.Get(context.Background(), "play.example.com", "")
	if err != nil {
		t.Fatalf("developer discovery: %v", err)
	}
	if cfg.Key != "0123456789abcdef" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(warnings) == 0 {
		t.Fatal("developer discovery produced no warnings")
	}
}

func TestGetFetchesOverTLS(t *testing.T) {
	r := newFakeResolver()
	r.set("play.example.com", "gost=https://config.example.com/config.json;")
	env := newTestEnv(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/config.json" {
			t.Errorf("path = %q", req.URL.Path)
		}
		if got := req.Header.Get("Accept-Encoding"); got != "identity" {
			t.Errorf("Accept-Encoding = %q, want identity", got)
		}
		if got := req.Header.Get("Cookie"); got != "" {
			t.Errorf("unexpected cookie %q", got)
		}
		writeTestConfig(w, req)
	})

	d := New(testOptions(r, env))
	cfg, err := d.Get(context.Background(), "play.example.com", "")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if cfg.Key != "0123456789abcdef" || cfg.Host != "tunnel.example.com" || cfg.Port != 8443 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if got := env.http.Load(); got != 1 {
		t.Fatalf("HTTP requests = %d, want 1", got)
	}
	if got := r.callCount("play.example.com"); got != 1 {
		t.Fatalf("TXT lookups = %d, want 1", got)
	}
}

func TestGetInvalidHost(t *testing.T) {
	cases := []string{"", "bad host", "127.0.0.1", "foo..example.com", "localhost"}
	for _, host := range cases {
		t.Run(host, func(t *testing.T) {
			d := New(Options{Resolver: newFakeResolver(), RatePerSecond: 1_000_000})
			_, err := d.Get(context.Background(), host, "")
			if err == nil {
				t.Fatalf("accepted host %q", host)
			}
			if !strings.Contains(err.Error(), "invalid host") {
				t.Fatalf("error %q does not mention invalid host", err)
			}
		})
	}
}

func TestGetRejectsUnsafeConfigURLs(t *testing.T) {
	cases := []struct {
		name string
		url  string
		want string
	}{
		{"cross domain", "https://config.example.net/config.json", "not on the same domain"},
		{"http downgrade", "http://config.example.com/config.json", "must use https"},
		{"non-443 port", "https://config.example.com:8443/config.json", "port 443"},
		{"userinfo", "https://user:pass@config.example.com/config.json", "userinfo"},
		{"fragment", "https://config.example.com/config.json#frag", "fragment"},
		{"ip literal", "https://127.0.0.1/config.json", "IP literals"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newFakeResolver()
			r.set("play.example.com", "gost="+tc.url+";")
			var dialed atomic.Bool
			d := New(Options{
				Resolver: r,
				Dial: func(context.Context, string, string) (net.Conn, error) {
					dialed.Store(true)
					return nil, errors.New("unexpected dial")
				},
				RatePerSecond: 1_000_000,
			})
			_, err := d.Get(context.Background(), "play.example.com", "")
			if err == nil {
				t.Fatal("accepted unsafe config URL")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err, tc.want)
			}
			if dialed.Load() {
				t.Fatal("dialed a rejected config URL")
			}
		})
	}
}

func TestRedirectPolicy(t *testing.T) {
	base := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/config.json" {
			writeTestConfig(w, r)
			return
		}
		http.NotFound(w, r)
	}
	redirect := func(location string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/start" {
				base(w, r)
				return
			}
			http.Redirect(w, r, location, http.StatusFound)
		}
	}
	mux := func(extra map[string]string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if loc, ok := extra[r.URL.Path]; ok {
				http.Redirect(w, r, loc, http.StatusFound)
				return
			}
			base(w, r)
		}
	}

	cases := []struct {
		name    string
		handler http.HandlerFunc
		wantErr string
	}{
		{
			name:    "relative location allowed",
			handler: redirect("/config.json"),
		},
		{
			name:    "same domain absolute location allowed",
			handler: redirect("https://config.example.com/config.json"),
		},
		{
			name:    "cross domain rejected",
			handler: redirect("https://evil.example.net/config.json"),
			wantErr: "not on the same domain",
		},
		{
			name:    "http downgrade rejected",
			handler: redirect("http://config.example.com/config.json"),
			wantErr: "must use https",
		},
		{
			name:    "loopback redirect rejected",
			handler: redirect("https://127.0.0.1/config.json"),
			wantErr: "IP literals",
		},
		{
			name:    "non-443 redirect rejected",
			handler: redirect("https://config.example.com:8443/config.json"),
			wantErr: "port 443",
		},
		{
			name:    "fragment redirect rejected",
			handler: redirect("/config.json#frag"),
			wantErr: "fragment",
		},
		{
			name: "too many redirects rejected",
			handler: mux(map[string]string{
				"/start": "/r1",
				"/r1":    "/r2",
				"/r2":    "/r3",
				"/r3":    "/r4",
			}),
			wantErr: "too many redirects",
		},
		{
			name: "redirect loop rejected",
			handler: mux(map[string]string{
				"/start": "/a",
				"/a":     "/b",
				"/b":     "/a",
			}),
			wantErr: "too many redirects",
		},
		{
			name:    "redirect without location fails closed",
			handler: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusFound) },
			wantErr: "unexpected HTTP status",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t, tc.handler)
			r := newFakeResolver()
			r.set("play.example.com", "gost=https://config.example.com/start;")
			d := New(testOptions(r, env))

			cfg, err := d.Get(context.Background(), "play.example.com", "")
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("accepted redirect, config = %+v", cfg)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %q does not contain %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			if cfg.Key != "0123456789abcdef" {
				t.Fatalf("unexpected config: %+v", cfg)
			}
		})
	}
}

func TestRedirectToPrivateAddressRejected(t *testing.T) {
	env := newTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "https://private.example.com/config.json", http.StatusFound)
			return
		}
		writeTestConfig(w, r)
	})
	r := newFakeResolver()
	r.set("play.example.com", "gost=https://config.example.com/start;")

	privateDialer := &security.Dialer{
		Label: "config host",
		Lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
		},
	}
	opts := testOptions(r, env)
	opts.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "config.example.com:443" {
			return env.dial(ctx, network, addr)
		}
		return privateDialer.DialContext(ctx, network, addr)
	}
	d := New(opts)

	_, err := d.Get(context.Background(), "play.example.com", "")
	if err == nil {
		t.Fatal("followed a redirect to a private address")
	}
	for _, want := range []string{"private or reserved", "private.example.com"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not contain %q", err, want)
		}
	}
}

func TestFetchRejectsBadResponses(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		want    string
	}{
		{
			name: "non-200 status",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "nope", http.StatusInternalServerError)
			},
			want: "unexpected HTTP status",
		},
		{
			name: "oversized body",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, strings.Repeat("x", config.MaxBody+1))
			},
			want: "exceeds",
		},
		{
			name: "invalid json",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{`)
			},
			want: "invalid config JSON",
		},
		{
			name: "unknown field",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"version":1,"host":"tunnel.example.com","port":8443,"crypt":"aes","key":"0123456789abcdef","target":"evil"}`)
			},
			want: "unknown field",
		},
		{
			name: "out of range",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"version":2,"host":"tunnel.example.com","port":8443,"crypt":"aes","key":"0123456789abcdef"}`)
			},
			want: "unsupported version",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t, tc.handler)
			r := newFakeResolver()
			r.set("play.example.com", "gost=https://config.example.com/config.json;")
			d := New(testOptions(r, env))

			_, err := d.Get(context.Background(), "play.example.com", "")
			if err == nil {
				t.Fatal("accepted bad response")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}

func TestInjectedDialRejectionPropagates(t *testing.T) {
	r := newFakeResolver()
	r.set("play.example.com", "gost=https://config.example.com/config.json;")
	d := New(Options{
		Resolver: r,
		Dial: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("blocked by test dialer")
		},
		RatePerSecond: 1_000_000,
	})

	_, err := d.Get(context.Background(), "play.example.com", "")
	if err == nil {
		t.Fatal("expected dial failure")
	}
	for _, want := range []string{"blocked by test dialer", "play.example.com"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not contain %q", err, want)
		}
	}
}

func TestSecurityDialerRejectsPrivateConfigAddress(t *testing.T) {
	r := newFakeResolver()
	r.set("play.example.com", "gost=https://config.example.com/config.json;")
	dialer := &security.Dialer{
		Label: "config host",
		Lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
	}
	d := New(Options{
		Resolver:      r,
		Dial:          dialer.DialContext,
		RatePerSecond: 1_000_000,
	})

	_, err := d.Get(context.Background(), "play.example.com", "")
	if err == nil {
		t.Fatal("expected private-address rejection")
	}
	for _, want := range []string{"private or reserved", "127.0.0.1"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not contain %q", err, want)
		}
	}
}

func TestFallbackTXTUsed(t *testing.T) {
	r := newFakeResolver()
	r.set("b.example.com", "gost=https://config.example.com/config.json;")
	env := newTestEnv(t, writeTestConfig)
	d := New(testOptions(r, env))

	cfg, err := d.Get(context.Background(), "a.example.com", "b.example.com")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if cfg.Key != "0123456789abcdef" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if r.callCount("a.example.com") != 1 || r.callCount("b.example.com") != 1 {
		t.Fatalf("calls: a=%d b=%d", r.callCount("a.example.com"), r.callCount("b.example.com"))
	}
}

func TestFallbackRequiresSameSite(t *testing.T) {
	r := newFakeResolver()
	r.set("b.other.net", "gost=https://config.example.com/config.json;")
	var dialed atomic.Bool
	d := New(Options{
		Resolver: r,
		Dial: func(context.Context, string, string) (net.Conn, error) {
			dialed.Store(true)
			return nil, errors.New("unexpected dial")
		},
		RatePerSecond: 1_000_000,
	})

	_, err := d.Get(context.Background(), "a.example.com", "b.other.net")
	if err == nil {
		t.Fatal("expected missing TXT error")
	}
	if !strings.Contains(err.Error(), "no gost=") {
		t.Fatalf("error = %v", err)
	}
	if r.callCount("b.other.net") != 0 {
		t.Fatal("cross-site fallback was queried")
	}
	if dialed.Load() {
		t.Fatal("cross-site fallback reached the network")
	}
}

func TestFallbackURLUsesPrimaryTrustDomain(t *testing.T) {
	r := newFakeResolver()
	r.set("b.example.com", "gost=https://config.other.net/config.json;")
	var dialed atomic.Bool
	d := New(Options{
		Resolver: r,
		Dial: func(context.Context, string, string) (net.Conn, error) {
			dialed.Store(true)
			return nil, errors.New("unexpected dial")
		},
		RatePerSecond: 1_000_000,
	})

	_, err := d.Get(context.Background(), "a.example.com", "b.example.com")
	if err == nil {
		t.Fatal("accepted config URL outside the primary domain")
	}
	if !strings.Contains(err.Error(), "not on the same domain") || !strings.Contains(err.Error(), "a.example.com") {
		t.Fatalf("error = %v", err)
	}
	if dialed.Load() {
		t.Fatal("rejected URL reached the network")
	}
}

func TestPrimaryTXTBeatsFallback(t *testing.T) {
	r := newFakeResolver()
	r.set("a.example.com", "gost=https://config.example.com/primary.json;")
	r.set("b.example.com", "gost=https://config.example.com/fallback.json;")
	env := newTestEnv(t, writeTestConfig)
	d := New(testOptions(r, env))

	if _, err := d.Get(context.Background(), "a.example.com", "b.example.com"); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if r.callCount("b.example.com") != 0 {
		t.Fatal("fallback was queried while the primary TXT was usable")
	}
}

func TestPositiveCache(t *testing.T) {
	clock := newFakeClock()
	r := newFakeResolver()
	r.set("play.example.com", "gost=https://config.example.com/config.json;")
	env := newTestEnv(t, writeTestConfig)
	opts := testOptions(r, env)
	opts.Now = clock.Now
	d := New(opts)

	for i := 0; i < 2; i++ {
		if _, err := d.Get(context.Background(), "play.example.com", ""); err != nil {
			t.Fatalf("Get %d: %v", i, err)
		}
	}
	if got := r.callCount("play.example.com"); got != 1 {
		t.Fatalf("TXT lookups = %d, want 1", got)
	}
	if got := env.http.Load(); got != 1 {
		t.Fatalf("HTTP requests = %d, want 1", got)
	}
	if _, ok := d.Cached("play.example.com"); !ok {
		t.Fatal("Cached missed a fresh positive entry")
	}

	clock.Advance(defaultPositiveTTL + time.Second)
	if _, ok := d.Cached("play.example.com"); ok {
		t.Fatal("Cached returned an expired entry")
	}
	if _, err := d.Get(context.Background(), "play.example.com", ""); err != nil {
		t.Fatalf("Get after expiry: %v", err)
	}
	if got := env.http.Load(); got != 2 {
		t.Fatalf("HTTP requests = %d, want 2", got)
	}
}

func TestNegativeCache(t *testing.T) {
	clock := newFakeClock()
	r := newFakeResolver() // no TXT records for the host
	env := newTestEnv(t, writeTestConfig)
	opts := testOptions(r, env)
	opts.Now = clock.Now
	d := New(opts)

	for i := 0; i < 2; i++ {
		if _, err := d.Get(context.Background(), "play.example.com", ""); err == nil {
			t.Fatalf("Get %d succeeded without gost= TXT", i)
		}
	}
	if got := r.callCount("play.example.com"); got != 1 {
		t.Fatalf("TXT lookups = %d, want 1", got)
	}
	if got := env.http.Load(); got != 0 {
		t.Fatalf("HTTP requests = %d, want 0", got)
	}

	clock.Advance(defaultNegativeTTL + time.Second)
	if _, err := d.Get(context.Background(), "play.example.com", ""); err == nil {
		t.Fatal("expected failure after negative TTL")
	}
	if got := r.callCount("play.example.com"); got != 2 {
		t.Fatalf("TXT lookups = %d, want 2", got)
	}
}

func TestSingleflightCollapsesConcurrentGets(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once

	r := newFakeResolver()
	r.set("play.example.com", "gost=https://config.example.com/config.json;")
	r.hook = func(string) {
		once.Do(func() { close(started) })
		<-release
	}
	env := newTestEnv(t, writeTestConfig)
	d := New(testOptions(r, env))

	const callers = 10
	joined := make(chan int, callers)
	d.onFlightWait = func(host string, waiters int) {
		if host == "play.example.com" {
			joined <- waiters
		}
	}
	cfgs := make([]config.Config, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		cfgs[0], errs[0] = d.Get(context.Background(), "play.example.com", "")
	}()
	<-started

	for i := 1; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cfgs[i], errs[i] = d.Get(context.Background(), "play.example.com", "")
		}(i)
	}
	// Wait deterministically until every caller has joined the in-flight
	// fetch before releasing it.
	deadline := time.After(2 * time.Second)
joinedLoop:
	for {
		select {
		case n := <-joined:
			if n == callers {
				break joinedLoop
			}
		case <-deadline:
			t.Fatalf("only joined waiters observed; want %d", callers)
		}
	}
	close(release)
	wg.Wait()

	for i := 0; i < callers; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d: %v", i, errs[i])
		}
		if cfgs[i].Key != "0123456789abcdef" {
			t.Fatalf("caller %d got unexpected config: %+v", i, cfgs[i])
		}
	}
	if got := r.callCount("play.example.com"); got != 1 {
		t.Fatalf("TXT lookups = %d, want 1", got)
	}
	if got := env.http.Load(); got != 1 {
		t.Fatalf("HTTP requests = %d, want 1", got)
	}
}

func TestWaiterHonorsContext(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once

	r := newFakeResolver()
	r.set("play.example.com", "gost=https://config.example.com/config.json;")
	r.hook = func(string) {
		once.Do(func() { close(started) })
		<-release
	}
	env := newTestEnv(t, writeTestConfig)
	d := New(testOptions(r, env))

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = d.Get(context.Background(), "play.example.com", "")
	}()
	<-started

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := d.Get(ctx, "play.example.com", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}

	close(release)
	wg.Wait()
}

func TestLRUCap(t *testing.T) {
	r := newFakeResolver()
	for _, name := range []string{"a", "b", "c"} {
		r.set(name+".example.com", "gost=https://config.example.com/"+name+".json;")
	}
	env := newTestEnv(t, writeTestConfig)
	opts := testOptions(r, env)
	opts.MaxEntries = 2
	d := New(opts)

	for _, name := range []string{"a.example.com", "b.example.com"} {
		if _, err := d.Get(context.Background(), name, ""); err != nil {
			t.Fatalf("Get %s: %v", name, err)
		}
	}
	// Make a the most recently used entry.
	if _, err := d.Get(context.Background(), "a.example.com", ""); err != nil {
		t.Fatalf("Get a: %v", err)
	}
	if _, err := d.Get(context.Background(), "c.example.com", ""); err != nil {
		t.Fatalf("Get c: %v", err)
	}

	if _, ok := d.Cached("a.example.com"); !ok {
		t.Fatal("a was evicted despite being recently used")
	}
	if _, ok := d.Cached("c.example.com"); !ok {
		t.Fatal("c missing from cache")
	}
	if _, ok := d.Cached("b.example.com"); ok {
		t.Fatal("b was not evicted by the LRU cap")
	}
}

func TestSetOverridesClearsCaches(t *testing.T) {
	r := newFakeResolver()
	r.set("play.example.com", "gost=https://config.example.com/config.json;")
	env := newTestEnv(t, writeTestConfig)
	d := New(testOptions(r, env))

	if _, err := d.Get(context.Background(), "play.example.com", ""); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if _, ok := d.Cached("play.example.com"); !ok {
		t.Fatal("positive entry missing")
	}

	mtu := 1200
	d.SetOverrides(config.Overrides{MTU: &mtu})
	if _, ok := d.Cached("play.example.com"); ok {
		t.Fatal("SetOverrides did not clear the positive cache")
	}

	cfg, err := d.Get(context.Background(), "play.example.com", "")
	if err != nil {
		t.Fatalf("Get after overrides: %v", err)
	}
	if cfg.MTU != 1200 {
		t.Fatalf("MTU = %d, want override 1200", cfg.MTU)
	}
	if got := env.http.Load(); got != 2 {
		t.Fatalf("HTTP requests = %d, want 2", got)
	}
}

func TestSetOverridesClearsNegativeCache(t *testing.T) {
	r := newFakeResolver()
	d := New(Options{Resolver: r, RatePerSecond: 1_000_000})

	if _, err := d.Get(context.Background(), "play.example.com", ""); err == nil {
		t.Fatal("expected missing TXT error")
	}
	d.SetOverrides(config.Overrides{})
	if _, err := d.Get(context.Background(), "play.example.com", ""); err == nil {
		t.Fatal("expected missing TXT error")
	}
	if got := r.callCount("play.example.com"); got != 2 {
		t.Fatalf("TXT lookups = %d, want 2", got)
	}
}

func TestSetOverridesDuringInFlightFetchIsNotCached(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once

	r := newFakeResolver()
	r.set("play.example.com", "gost=https://config.example.com/config.json;")
	r.hook = func(string) {
		first := false
		once.Do(func() {
			first = true
			close(started)
		})
		if first {
			<-release
		}
	}
	var served atomic.Int64
	env := newTestEnv(t, func(w http.ResponseWriter, _ *http.Request) {
		n := served.Add(1)
		mtu := 1300 + int(n-1)*100
		_, _ = fmt.Fprintf(w, `{"version":1,"host":"tunnel.example.com","port":8443,"crypt":"aes","key":"0123456789abcdef","mtu":%d}`, mtu)
	})
	d := New(testOptions(r, env))

	var wg sync.WaitGroup
	var firstCfg config.Config
	var firstErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		firstCfg, firstErr = d.Get(context.Background(), "play.example.com", "")
	}()
	<-started

	sndWnd := 512
	d.SetOverrides(config.Overrides{SndWnd: &sndWnd})
	if _, ok := d.Cached("play.example.com"); ok {
		t.Fatal("cache populated by a fetch that started before SetOverrides")
	}

	secondCfg, err := d.Get(context.Background(), "play.example.com", "")
	if err != nil {
		t.Fatalf("Get after SetOverrides: %v", err)
	}
	if secondCfg.SndWnd != 512 {
		t.Fatalf("SndWnd = %d, want override 512", secondCfg.SndWnd)
	}
	if secondCfg.MTU != 1300 {
		t.Fatalf("first completed fetch MTU = %d, want 1300", secondCfg.MTU)
	}

	close(release)
	wg.Wait()
	if firstErr != nil {
		t.Fatalf("in-flight Get: %v", firstErr)
	}
	if firstCfg.SndWnd != 512 {
		t.Fatalf("in-flight Get SndWnd = %d, want 512", firstCfg.SndWnd)
	}
	if firstCfg.MTU != 1400 {
		t.Fatalf("stale fetch MTU = %d, want 1400", firstCfg.MTU)
	}

	cached, ok := d.Cached("play.example.com")
	if !ok {
		t.Fatal("cache missing after the post-override fetch")
	}
	if cached.MTU != 1300 {
		t.Fatalf("stale fetch overwrote the cache: MTU = %d, want 1300", cached.MTU)
	}
	if cached.SndWnd != 512 {
		t.Fatalf("cached SndWnd = %d, want 512", cached.SndWnd)
	}
	if got := env.http.Load(); got != 2 {
		t.Fatalf("HTTP requests = %d, want 2", got)
	}
}

func TestClear(t *testing.T) {
	r := newFakeResolver()
	r.set("play.example.com", "gost=https://config.example.com/config.json;")
	env := newTestEnv(t, writeTestConfig)
	d := New(testOptions(r, env))

	if _, err := d.Get(context.Background(), "play.example.com", ""); err != nil {
		t.Fatalf("Get: %v", err)
	}
	d.Clear()
	if _, ok := d.Cached("play.example.com"); ok {
		t.Fatal("Clear left the positive cache populated")
	}
	if _, err := d.Get(context.Background(), "play.example.com", ""); err != nil {
		t.Fatalf("Get after Clear: %v", err)
	}
	if got := env.http.Load(); got != 2 {
		t.Fatalf("HTTP requests = %d, want 2", got)
	}
}

func TestCacheReturnsIndependentCopy(t *testing.T) {
	r := newFakeResolver()
	r.set("play.example.com", "gost=https://config.example.com/config.json;")
	env := newTestEnv(t, writeTestConfig)
	d := New(testOptions(r, env))

	first, err := d.Get(context.Background(), "play.example.com", "")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	first.Key = "tampered-key-123"
	first.Warnings = append(first.Warnings, "tampered")

	second, ok := d.Cached("play.example.com")
	if !ok {
		t.Fatal("Cached missed")
	}
	if second.Key != "0123456789abcdef" {
		t.Fatalf("cache was mutated through a returned config: key %q", second.Key)
	}
	if len(second.Warnings) != 0 {
		t.Fatalf("cache warnings were mutated: %v", second.Warnings)
	}
}

func TestUnexpectedDialAddress(t *testing.T) {
	env := newTestEnv(t, writeTestConfig)
	r := newFakeResolver()
	r.set("play.example.com", "gost=https://config.example.com/config.json;")
	opts := testOptions(r, env)
	opts.Dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return env.dial(ctx, network, "wrong.example.com:443")
	}
	d := New(opts)

	_, err := d.Get(context.Background(), "play.example.com", "")
	if err == nil || !strings.Contains(err.Error(), "unexpected dial target") {
		t.Fatalf("error = %v", err)
	}
}

func TestTokenBucketRate(t *testing.T) {
	clock := newFakeClock()
	b := newTokenBucket(1, clock.Now)
	var sleeps []time.Duration
	b.sleep = func(_ context.Context, d time.Duration) error {
		sleeps = append(sleeps, d)
		clock.Advance(d)
		return nil
	}
	if err := b.wait(context.Background()); err != nil {
		t.Fatalf("seeded token wait: %v", err)
	}
	if len(sleeps) != 0 {
		t.Fatalf("seeded token slept for %v", sleeps)
	}
	if err := b.wait(context.Background()); err != nil {
		t.Fatalf("refill wait: %v", err)
	}
	if len(sleeps) != 1 || sleeps[0] != time.Second {
		t.Fatalf("refill sleeps = %v, want [1s]", sleeps)
	}

	emptyClock := newFakeClock()
	empty := newTokenBucket(1, emptyClock.Now)
	if err := empty.wait(context.Background()); err != nil {
		t.Fatalf("initial wait: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	empty.sleep = func(ctx context.Context, _ time.Duration) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	done := make(chan error, 1)
	go func() { done <- empty.wait(ctx) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("rate limiter did not enter wait")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("wait error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("rate limiter did not observe cancellation")
	}
}

func TestDiscovererRateLimitUsesInjectedClock(t *testing.T) {
	clock := newFakeClock()
	r := newFakeResolver()
	d := New(Options{
		Resolver:      r,
		RatePerSecond: 1,
		Now:           clock.Now,
	})
	var sleeps []time.Duration
	d.limiter.sleep = func(_ context.Context, dur time.Duration) error {
		sleeps = append(sleeps, dur)
		clock.Advance(dur)
		return nil
	}
	if _, err := d.Get(context.Background(), "a.example.com", ""); err == nil {
		t.Fatal("expected missing TXT error for a.example.com")
	}
	if _, err := d.Get(context.Background(), "b.example.com", ""); err == nil {
		t.Fatal("expected missing TXT error for b.example.com")
	}
	if len(sleeps) != 1 || sleeps[0] != time.Second {
		t.Fatalf("rate limit sleeps = %v, want [1s]", sleeps)
	}
	if got := r.callCount("a.example.com") + r.callCount("b.example.com"); got != 2 {
		t.Fatalf("TXT lookups = %d, want 2", got)
	}
}

func TestParseErrorDoesNotLeakBody(t *testing.T) {
	// A body that fails parsing must not be echoed into the error.
	secret := "super-secret-key-value"
	r := newFakeResolver()
	r.set("play.example.com", "gost=https://config.example.com/config.json;")
	env := newTestEnv(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"version":1,"host":"tunnel.example.com","port":8443,"crypt":"aes","key":"`+secret+`","extra":"`+strings.Repeat("x", 32)+`"}`)
	})
	d := New(testOptions(r, env))

	_, err := d.Get(context.Background(), "play.example.com", "")
	if err == nil {
		t.Fatal("expected parse error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked the config body: %v", err)
	}
}
