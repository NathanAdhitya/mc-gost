// Package discovery turns a Minecraft hostname into a validated mc-gost
// config by following the unauthenticated DNS TXT pointer to an HTTPS config
// URL on the same registrable domain.
//
// DNS TXT is only a pointer. HTTPS certificate verification is the trust
// anchor, and the config is parsed by the strict schema in internal/config.
package discovery

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"mc-gost/internal/config"
	"mc-gost/internal/security"
)

const (
	defaultPositiveTTL = 60 * time.Second
	defaultNegativeTTL = 15 * time.Second
	defaultMaxEntries  = 256
	defaultRatePerSec  = 10.0

	// fetchBudget is the total time a shared fetch may spend on DNS, TLS, and
	// HTTP, including redirects.
	fetchBudget = 10 * time.Second
	// dnsLookupTimeout bounds a single TXT lookup.
	dnsLookupTimeout = 2 * time.Second

	maxRedirects = 3
	// redirectDrainBytes bounds how much of a redirect body is read before it
	// is closed.
	redirectDrainBytes = 8 << 10
	maxHeaderBytes     = 16 << 10

	tlsHandshakeTimeout   = 3 * time.Second
	responseHeaderTimeout = 4 * time.Second

	tokenBucketBurst = 5.0
)

// TXTResolver is the DNS TXT lookup surface. *net.Resolver implements it.
type TXTResolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

// Options configures a Discoverer. The zero value uses the system resolver,
// the SSRF-filtering dialer, the system root CA pool, and the package defaults.
type Options struct {
	// Resolver performs DNS TXT lookups. nil means net.DefaultResolver.
	Resolver TXTResolver
	// Dial dials the config host. nil means a security.Dialer that resolves
	// and dials public addresses only.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// TLSRootCAs replaces the system root pool. Tests use it.
	TLSRootCAs *x509.CertPool
	// PositiveTTL is how long a validated config is cached. Zero means 60s.
	PositiveTTL time.Duration
	// NegativeTTL is how long a failed lookup is cached. Zero means 15s.
	NegativeTTL time.Duration
	// MaxEntries bounds the combined positive and negative caches. Zero means
	// 256.
	MaxEntries int
	// RatePerSecond is the global DNS lookup rate. Zero means 10.
	RatePerSecond float64
	// Now is the cache and rate-limiter clock. nil means time.Now.
	Now func() time.Time
	// Policy may enable GUI developer mode. nil enforces all URL and public-IP
	// protections.
	Policy *security.Policy
}

// Discoverer resolves, fetches, validates, and caches configs per normalized
// hostname. It is safe for concurrent use.
type Discoverer struct {
	resolver    TXTResolver
	dial        func(ctx context.Context, network, addr string) (net.Conn, error)
	roots       *x509.CertPool
	positiveTTL time.Duration
	negativeTTL time.Duration
	maxEntries  int
	now         func() time.Time
	policy      *security.Policy
	limiter     *tokenBucket

	// onFlightWait is an unexported test hook invoked after a caller joins or
	// creates a singleflight fetch, with the current waiter count.
	onFlightWait func(host string, waiters int)

	mu         sync.Mutex
	overrides  config.Overrides
	positive   map[string]*positiveEntry
	negative   map[string]*negativeEntry
	flights    map[string]*flight
	seq        uint64
	generation uint64
}

type positiveEntry struct {
	cfg      config.Config
	expires  time.Time
	lastUsed uint64
}

type negativeEntry struct {
	msg      string
	expires  time.Time
	lastUsed uint64
}

// flight is one in-progress fetch shared by all concurrent callers for a host.
type flight struct {
	done       chan struct{}
	generation uint64
	cfg        config.Config
	err        error
	waiters    int
}

// New returns a Discoverer. Options are copied, so later mutation of Options
// has no effect.
func New(opts Options) *Discoverer {
	d := &Discoverer{
		resolver:    opts.Resolver,
		dial:        opts.Dial,
		roots:       opts.TLSRootCAs,
		positiveTTL: opts.PositiveTTL,
		negativeTTL: opts.NegativeTTL,
		maxEntries:  opts.MaxEntries,
		now:         opts.Now,
		policy:      opts.Policy,
		positive:    make(map[string]*positiveEntry),
		negative:    make(map[string]*negativeEntry),
		flights:     make(map[string]*flight),
	}
	if d.resolver == nil {
		d.resolver = net.DefaultResolver
	}
	if d.dial == nil {
		dialer := &security.Dialer{Label: "config host", Policy: d.policy}
		d.dial = dialer.DialContext
	}
	if d.positiveTTL <= 0 {
		d.positiveTTL = defaultPositiveTTL
	}
	if d.negativeTTL <= 0 {
		d.negativeTTL = defaultNegativeTTL
	}
	if d.maxEntries <= 0 {
		d.maxEntries = defaultMaxEntries
	}
	if d.now == nil {
		d.now = time.Now
	}
	rate := opts.RatePerSecond
	if !(rate > 0) {
		rate = defaultRatePerSec
	}
	d.limiter = newTokenBucket(rate, d.now)
	return d
}

// SetOverrides replaces the user overrides and clears the caches, so the next
// fetch revalidates the config with the new values.
func (d *Discoverer) SetOverrides(ov config.Overrides) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.overrides = ov.Clone()
	d.invalidateLocked()
}

// Get returns the validated config for host, fetching it if necessary.
//
// fallback is the optional, already normalized Minecraft 26.4 "_o" hostname.
// It is used only as a second TXT lookup when the primary host has no usable
// gost= directive. The config URL is always validated against host, never
// against fallback.
func (d *Discoverer) Get(ctx context.Context, host, fallback string) (config.Config, error) {
	name, err := security.NormalizeDomain(host)
	if err != nil {
		return config.Config{}, fmt.Errorf("discovery: invalid host %q: %w", host, err)
	}
	fb := normalizeFallback(name, fallback)

	d.mu.Lock()
	if e := d.positive[name]; e != nil {
		if d.now().Before(e.expires) {
			e.lastUsed = d.nextSeqLocked()
			cfg := cloneConfig(e.cfg)
			d.mu.Unlock()
			return cfg, nil
		}
		delete(d.positive, name)
	}
	if n := d.negative[name]; n != nil {
		if d.now().Before(n.expires) {
			n.lastUsed = d.nextSeqLocked()
			msg := n.msg
			d.mu.Unlock()
			return config.Config{}, errors.New(msg)
		}
		delete(d.negative, name)
	}
	call := d.flights[name]
	if call == nil {
		call = &flight{done: make(chan struct{}), generation: d.generation, waiters: 1}
		d.flights[name] = call
		go d.runFetch(name, fb, call)
	} else {
		call.waiters++
	}
	waiters := call.waiters
	onWait := d.onFlightWait
	d.mu.Unlock()

	if onWait != nil {
		onWait(name, waiters)
	}
	defer func() {
		d.mu.Lock()
		if call.waiters > 0 {
			call.waiters--
		}
		d.mu.Unlock()
	}()

	select {
	case <-call.done:
		return cloneConfig(call.cfg), call.err
	case <-ctx.Done():
		return config.Config{}, fmt.Errorf("discovery for %q: %w", name, ctx.Err())
	}
}

// Cached returns a non-expired positive cache entry without network work.
func (d *Discoverer) Cached(host string) (config.Config, bool) {
	name, err := security.NormalizeDomain(host)
	if err != nil {
		return config.Config{}, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	e := d.positive[name]
	if e == nil {
		return config.Config{}, false
	}
	if !d.now().Before(e.expires) {
		delete(d.positive, name)
		return config.Config{}, false
	}
	e.lastUsed = d.nextSeqLocked()
	return cloneConfig(e.cfg), true
}

// Clear empties the positive and negative caches. In-flight fetches are not
// cancelled, but their results are not cached.
func (d *Discoverer) Clear() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.invalidateLocked()
}

// invalidateLocked drops both caches and detaches in-flight fetches so results
// from before the change cannot be cached afterwards.
func (d *Discoverer) invalidateLocked() {
	d.generation++
	d.positive = make(map[string]*positiveEntry)
	d.negative = make(map[string]*negativeEntry)
	d.flights = make(map[string]*flight)
}

func (d *Discoverer) runFetch(host, fallback string, call *flight) {
	defer close(call.done)

	// The shared fetch has its own budget and is not tied to any one caller's
	// context, so one caller disconnecting does not fail the other waiters.
	ctx, cancel := context.WithTimeout(context.Background(), fetchBudget)
	defer cancel()

	cfg, err := d.fetch(ctx, host, fallback)

	d.mu.Lock()
	call.cfg = cfg
	call.err = err
	if d.flights[host] == call {
		delete(d.flights, host)
	}
	if call.generation == d.generation {
		now := d.now()
		if err != nil {
			d.negative[host] = &negativeEntry{
				msg:      err.Error(),
				expires:  now.Add(d.negativeTTL),
				lastUsed: d.nextSeqLocked(),
			}
		} else {
			d.positive[host] = &positiveEntry{
				cfg:      cloneConfig(cfg),
				expires:  now.Add(d.positiveTTL),
				lastUsed: d.nextSeqLocked(),
			}
			delete(d.negative, host)
		}
		d.evictLocked()
	}
	d.mu.Unlock()
}

func (d *Discoverer) fetch(ctx context.Context, host, fallback string) (config.Config, error) {
	raw, err := d.lookupConfigURL(ctx, host, fallback)
	if err != nil {
		return config.Config{}, err
	}
	u, err := security.ValidateConfigURLWithPolicy(raw, host, d.policy)
	if err != nil {
		return config.Config{}, fmt.Errorf("config URL for %q rejected: %w", host, err)
	}
	return d.fetchConfig(ctx, host, u, d.overridesSnapshot())
}

// lookupConfigURL queries the primary host, then the same-site fallback when
// the primary yields no usable gost= directive.
func (d *Discoverer) lookupConfigURL(ctx context.Context, host, fallback string) (string, error) {
	names := []string{host}
	if fallback != "" && fallback != host {
		names = append(names, fallback)
	}

	var firstErr error
	for _, name := range names {
		if err := d.limiter.wait(ctx); err != nil {
			return "", fmt.Errorf("discovery for %q: %w", host, err)
		}
		records, err := d.lookupTXT(ctx, name)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("TXT lookup for %q failed: %w", name, err)
			}
			continue
		}
		raw, err := parseConfigURL(records)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("TXT for %q: %w", name, err)
			}
			continue
		}
		return raw, nil
	}
	if firstErr == nil {
		return "", fmt.Errorf("TXT for %q: no gost= directive", host)
	}
	return "", fmt.Errorf("discovery for %q: %w", host, firstErr)
}

func (d *Discoverer) lookupTXT(ctx context.Context, name string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, dnsLookupTimeout)
	defer cancel()
	return d.resolver.LookupTXT(ctx, name)
}

func (d *Discoverer) fetchConfig(ctx context.Context, host string, u *url.URL, ov config.Overrides) (config.Config, error) {
	client := d.newHTTPClient(host)
	defer client.CloseIdleConnections()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return config.Config{}, fmt.Errorf("config request for %q: %w", host, err)
	}
	req.Header.Set("Accept-Encoding", "identity")

	resp, err := client.Do(req)
	if err != nil {
		return config.Config{}, fmt.Errorf("config fetch for %q failed: %w", host, cleanHTTPError(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// Bound the amount read from an error response before closing it.
		_, _ = io.CopyN(io.Discard, resp.Body, redirectDrainBytes)
		return config.Config{}, fmt.Errorf("config fetch for %q: unexpected HTTP status %q", host, resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, config.MaxBody+1))
	if err != nil {
		return config.Config{}, fmt.Errorf("config fetch for %q: read body: %w", host, err)
	}
	if len(body) > config.MaxBody {
		return config.Config{}, fmt.Errorf("config fetch for %q: body exceeds %d bytes", host, config.MaxBody)
	}

	cfg, err := config.ParseWithOverridesAndPolicy(body, ov, d.policy)
	if err != nil {
		return config.Config{}, fmt.Errorf("config for %q: %w", host, err)
	}
	return cfg, nil
}

func (d *Discoverer) newHTTPClient(host string) *http.Client {
	insecureTLS := d.policy.DeveloperMode()
	if insecureTLS {
		d.policy.Warnf("disabling TLS certificate verification for config fetches")
	}
	transport := &http.Transport{
		// Never use environment proxies for the config fetch.
		Proxy:                  nil,
		DialContext:            d.dial,
		DisableCompression:     true,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: d.roots, InsecureSkipVerify: insecureTLS}, //nolint:gosec // explicit GUI developer mode
		TLSHandshakeTimeout:    tlsHandshakeTimeout,
		ResponseHeaderTimeout:  responseHeaderTimeout,
		MaxResponseHeaderBytes: maxHeaderBytes,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   fetchBudget,
		// No cookie jar, no auth, no client certificates.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			drainRedirectBody(req)
			if len(via) > maxRedirects {
				return fmt.Errorf("too many redirects (max %d) for %q", maxRedirects, host)
			}
			next, err := security.ValidateConfigURLWithPolicy(req.URL.String(), host, d.policy)
			if err != nil {
				return fmt.Errorf("redirect for %q rejected: %w", host, err)
			}
			req.URL = next
			req.Header.Del("Cookie")
			req.Header.Set("Accept-Encoding", "identity")
			return nil
		},
	}
}

// drainRedirectBody reads and closes the response that triggered a redirect.
// The body is bounded so an oversized redirect cannot stall the fetch.
func drainRedirectBody(req *http.Request) {
	resp := req.Response
	if resp == nil || resp.Body == nil || resp.Body == http.NoBody {
		return
	}
	_, _ = io.CopyN(io.Discard, resp.Body, redirectDrainBytes)
	_ = resp.Body.Close()
	resp.Body = http.NoBody
}

// cleanHTTPError removes the full request URL from *url.Error values so error
// messages keep hostnames and reasons but not query strings.
func cleanHTTPError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return ue.Err
	}
	return err
}

func (d *Discoverer) overridesSnapshot() config.Overrides {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.overrides.Clone()
}

func (d *Discoverer) nextSeqLocked() uint64 {
	d.seq++
	return d.seq
}

// evictLocked keeps the combined cache size within maxEntries, dropping the
// least recently used entry first.
func (d *Discoverer) evictLocked() {
	for len(d.positive)+len(d.negative) > d.maxEntries {
		const none = ^uint64(0)
		oldest := none
		pKey, nKey := "", ""
		for k, e := range d.positive {
			if e.lastUsed < oldest {
				oldest, pKey, nKey = e.lastUsed, k, ""
			}
		}
		for k, e := range d.negative {
			if e.lastUsed < oldest {
				oldest, pKey, nKey = e.lastUsed, "", k
			}
		}
		switch {
		case pKey != "":
			delete(d.positive, pKey)
		case nKey != "":
			delete(d.negative, nKey)
		default:
			return
		}
	}
}

func normalizeFallback(primary, fallback string) string {
	if fallback == "" {
		return ""
	}
	fb, err := security.NormalizeDomain(fallback)
	if err != nil || !security.SameSite(primary, fb) {
		return ""
	}
	return fb
}

func cloneConfig(c config.Config) config.Config {
	if len(c.Warnings) > 0 {
		c.Warnings = append([]string(nil), c.Warnings...)
	}
	return c
}

// tokenBucket is a simple global DNS lookup rate limiter.
type tokenBucket struct {
	mu     sync.Mutex
	tokens float64
	last   time.Time
	rate   float64
	burst  float64

	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

func newTokenBucket(rate float64, now func() time.Time) *tokenBucket {
	if now == nil {
		now = time.Now
	}
	burst := tokenBucketBurst
	if rate < burst {
		burst = rate
	}
	return &tokenBucket{
		tokens: burst,
		last:   now(),
		rate:   rate,
		burst:  burst,
		now:    now,
		sleep:  sleepContext,
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (b *tokenBucket) wait(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		b.mu.Lock()
		now := b.now()
		if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
			b.tokens += elapsed * b.rate
			if b.tokens > b.burst {
				b.tokens = b.burst
			}
			b.last = now
		}
		if b.tokens >= 1 {
			b.tokens--
			b.mu.Unlock()
			return nil
		}
		need := time.Duration((1 - b.tokens) / b.rate * float64(time.Second))
		b.mu.Unlock()
		if need < time.Millisecond {
			need = time.Millisecond
		}
		if err := b.sleep(ctx, need); err != nil {
			return err
		}
	}
}
