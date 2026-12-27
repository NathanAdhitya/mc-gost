// Package gosttunnel manages GOST KCP forward-connector streams with explicit
// session generations, health state, and tracked base UDP sockets.
//
// GOST's KCP dialer hides smux sessions in a private map, has no Close, and can
// keep a NAT-blackholed session looking open. A Manager therefore never trusts
// a single long-lived dialer. Each generation owns one tracked base dialer and
// one KCP dialer. A failed generation is tainted, excluded from new streams,
// and its sockets are closed only after its active streams drain.
package gosttunnel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	gostconnector "github.com/go-gost/core/connector"
	gostdialer "github.com/go-gost/core/dialer"
	gostmetadata "github.com/go-gost/core/metadata"
	"github.com/go-gost/x/connector/forward"
	"github.com/go-gost/x/dialer/kcp"
	xmetadata "github.com/go-gost/x/metadata"

	"mc-gost/internal/config"
	"mc-gost/internal/logging"
	"mc-gost/internal/security"
)

const (
	defaultIdleTTL       = 10 * time.Minute
	defaultMaxEntries    = 8
	defaultDialTimeout   = 5 * time.Second
	defaultStreamTimeout = 10 * time.Second
)

var (
	errClosed        = errors.New("gosttunnel: manager is closed")
	errStale         = errors.New("gosttunnel: session generation was invalidated")
	errBaseClosed    = errors.New("gosttunnel: base dialer is closed")
	errNoDialer      = errors.New("gosttunnel: dialer factory returned no dialer")
	errNoForwardConn = errors.New("gosttunnel: forward connector returned no connection")
)

// Options configures a Manager. Zero values select the documented defaults.
type Options struct {
	Logger        *logging.Logger
	IdleTTL       time.Duration // default 10m
	MaxEntries    int           // default 8
	DialTimeout   time.Duration // default 5s
	StreamTimeout time.Duration // default 10s
	// BaseDial replaces the public-IP UDP dialer. It exists for E2E tests
	// that run the GOST fixture on loopback. Production leaves it nil.
	BaseDial func(ctx context.Context, network, addr string) (net.Conn, error)
	// Policy may enable GUI developer mode. nil enforces the strict public-IP
	// policy for the tunnel endpoint.
	Policy *security.Policy
}

type health int

const (
	healthOpening health = iota
	healthHealthy
	healthTainted
)

func (h health) String() string {
	switch h {
	case healthOpening:
		return "opening"
	case healthHealthy:
		return "healthy"
	case healthTainted:
		return "tainted"
	default:
		return "unknown"
	}
}

// entry is one KCP generation. refs counts in-flight dial attempts plus active
// streams. An entry with refs > 0 is never evicted.
type entry struct {
	fingerprint string
	endpoint    string
	generation  uint64
	base        *trackedDialer
	dialer      gostdialer.Dialer
	creation    *creation

	refs     int
	health   health
	created  time.Time
	lastUsed time.Time

	// Stats counters for active streams and payload bytes on this generation.
	activeStreams atomic.Int64
	upBytes       atomic.Uint64
	downBytes     atomic.Uint64
}

type creation struct {
	done chan struct{}
}

// Manager caches at most one healthy KCP generation per config fingerprint and
// lets tainted generations drain.
type Manager struct {
	logger        *logging.Logger
	idleTTL       time.Duration
	maxEntries    int
	dialTimeout   time.Duration
	streamTimeout time.Duration

	// newDialer is the test seam for replacing GOST's KCP dialer.
	newDialer func(gostmetadata.Metadata) (gostdialer.Dialer, error)
	// newBase is the test seam for replacing the tracked public-IP base dialer.
	newBase func(endpoint string) *trackedDialer

	closedCh chan struct{}

	// Cumulative counters for local UI stats. They are never reset on Clear or
	// Close so rates remain meaningful for the lifetime of the process.
	upBytes       atomic.Uint64
	downBytes     atomic.Uint64
	activeStreams atomic.Int64
	totalStreams  atomic.Uint64
	dialAttempts  atomic.Uint64
	dialFailures  atomic.Uint64
	dialNanos     atomic.Int64
	lastDialNanos atomic.Int64
	taints        atomic.Uint64

	mu         sync.Mutex
	closed     bool
	generation uint64
	entries    map[*entry]struct{}
	creators   map[string]*creation
}

// New creates a Manager with the supplied options.
func New(opts Options) *Manager {
	if opts.IdleTTL <= 0 {
		opts.IdleTTL = defaultIdleTTL
	}
	if opts.MaxEntries <= 0 {
		opts.MaxEntries = defaultMaxEntries
	}
	if opts.DialTimeout <= 0 {
		opts.DialTimeout = defaultDialTimeout
	}
	if opts.StreamTimeout <= 0 {
		opts.StreamTimeout = defaultStreamTimeout
	}

	m := &Manager{
		logger:        opts.Logger,
		idleTTL:       opts.IdleTTL,
		maxEntries:    opts.MaxEntries,
		dialTimeout:   opts.DialTimeout,
		streamTimeout: opts.StreamTimeout,
		closedCh:      make(chan struct{}),
		entries:       make(map[*entry]struct{}),
		creators:      make(map[string]*creation),
	}
	m.newDialer = m.defaultDialer
	if opts.BaseDial != nil {
		m.newBase = func(string) *trackedDialer {
			return newTrackedDialer(dialFunc(opts.BaseDial))
		}
	} else {
		m.newBase = func(endpoint string) *trackedDialer {
			return newTrackedDialer(&security.EndpointDialer{
				Inner: &security.Dialer{
					Label:   "tunnel endpoint",
					Timeout: m.dialTimeout,
					Policy:  opts.Policy,
				},
				Endpoint: endpoint,
			})
		}
	}
	return m
}

type dialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

func (f dialFunc) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	return f(ctx, network, addr)
}

func (m *Manager) defaultDialer(md gostmetadata.Metadata) (gostdialer.Dialer, error) {
	d := kcp.NewDialer(gostdialer.LoggerOption(gostLogger{m.logger}))
	if err := d.Init(md); err != nil {
		return nil, err
	}
	return d, nil
}

// Dial returns one forward-connector stream over a healthy KCP generation.
// The caller owns the returned net.Conn and must Close it.
func (m *Manager) Dial(ctx context.Context, cfg config.Config) (net.Conn, error) {
	start := time.Now()
	m.dialAttempts.Add(1)
	conn, err := m.dial(ctx, cfg)
	elapsed := time.Since(start)
	m.dialNanos.Add(int64(elapsed))
	m.lastDialNanos.Store(int64(elapsed))
	if err != nil {
		m.dialFailures.Add(1)
	}
	return conn, err
}

func (m *Manager) dial(ctx context.Context, cfg config.Config) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	fingerprint := cfg.Fingerprint()
	endpoint := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		e, created, err := m.acquire(ctx, fingerprint, endpoint)
		if err != nil {
			return nil, err
		}
		conn, err := m.open(ctx, e, created, cfg)
		if err == nil {
			return conn, nil
		}
		lastErr = err
		if errors.Is(err, errClosed) || ctx.Err() != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("gosttunnel: dial %s: %w", endpoint, lastErr)
}

// acquire returns a pinned entry: either an existing healthy generation or a
// freshly created opening generation. Concurrent creates for one fingerprint
// are singleflighted.
func (m *Manager) acquire(ctx context.Context, fingerprint, endpoint string) (*entry, bool, error) {
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return nil, false, errClosed
		}
		m.trimLocked(time.Now())
		if e := m.healthyLocked(fingerprint); e != nil {
			e.refs++
			e.lastUsed = time.Now()
			m.mu.Unlock()
			return e, false, nil
		}
		if c := m.creators[fingerprint]; c != nil {
			done := c.done
			m.mu.Unlock()
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return nil, false, ctx.Err()
			case <-m.closedCh:
				return nil, false, errClosed
			}
		}

		c := &creation{done: make(chan struct{})}
		e, err := m.newEntryLocked(fingerprint, endpoint, c)
		if err != nil {
			m.mu.Unlock()
			return nil, false, err
		}
		m.creators[fingerprint] = c
		m.mu.Unlock()
		return e, true, nil
	}
}

func (m *Manager) healthyLocked(fingerprint string) *entry {
	for e := range m.entries {
		if e.fingerprint == fingerprint && e.health == healthHealthy {
			return e
		}
	}
	return nil
}

func (m *Manager) newEntryLocked(fingerprint, endpoint string, c *creation) (*entry, error) {
	m.trimLocked(time.Now())
	for len(m.entries) >= m.maxEntries {
		if !m.evictOneLocked(time.Now()) && !m.forceCloseOldestTaintedLocked() {
			return nil, fmt.Errorf("gosttunnel: tunnel cache full (%d active healthy generations)", m.maxEntries)
		}
	}
	m.generation++
	now := time.Now()
	e := &entry{
		fingerprint: fingerprint,
		endpoint:    endpoint,
		generation:  m.generation,
		base:        m.newBase(endpoint),
		creation:    c,
		refs:        1, // held by the dial attempt until the stream is returned
		health:      healthOpening,
		created:     now,
		lastUsed:    now,
	}
	m.entries[e] = struct{}{}
	return e, nil
}

// trimLocked removes idle zero-ref generations. It runs lazily from Dial and
// Clear; there is no reaper goroutine.
func (m *Manager) trimLocked(now time.Time) {
	for e := range m.entries {
		if e.refs != 0 || now.Sub(e.lastUsed) < m.idleTTL {
			continue
		}
		delete(m.entries, e)
		e.base.Close()
		m.logger.Debugf("tunnel: evicted idle generation %d for %s", e.generation, e.endpoint)
	}
}

// evictOneLocked removes one zero-ref entry. Tainted generations go first,
// then expired healthy generations, then the least-recently-used healthy one.
func (m *Manager) evictOneLocked(now time.Time) bool {
	var tainted, expired, healthy *entry
	for e := range m.entries {
		if e.refs != 0 {
			continue
		}
		switch e.health {
		case healthTainted:
			if tainted == nil || e.lastUsed.Before(tainted.lastUsed) {
				tainted = e
			}
		case healthHealthy:
			if now.Sub(e.lastUsed) >= m.idleTTL {
				if expired == nil || e.lastUsed.Before(expired.lastUsed) {
					expired = e
				}
			}
			if healthy == nil || e.lastUsed.Before(healthy.lastUsed) {
				healthy = e
			}
		}
	}
	victim := tainted
	if victim == nil {
		victim = expired
	}
	if victim == nil {
		victim = healthy
	}
	if victim == nil {
		return false
	}
	delete(m.entries, victim)
	victim.base.Close()
	m.logger.Debugf("tunnel: evicted generation %d (%s) for %s", victim.generation, victim.health, victim.endpoint)
	return true
}

// forceCloseOldestTaintedLocked drops the oldest tainted generation even when
// active streams still reference it. Closing its base sockets forces those
// streams to fail so the cache cannot stay pinned forever by dead sessions.
func (m *Manager) forceCloseOldestTaintedLocked() bool {
	var victim *entry
	for e := range m.entries {
		if e.health != healthTainted {
			continue
		}
		if victim == nil || e.generation < victim.generation {
			victim = e
		}
	}
	if victim == nil {
		return false
	}
	active := victim.activeStreams.Load()
	delete(m.entries, victim)
	victim.base.Close()
	m.logger.Warnf("tunnel: force-closed oldest tainted generation %d for %s with %d active stream(s) to make room",
		victim.generation, victim.endpoint, active)
	return true
}

func (m *Manager) open(ctx context.Context, e *entry, created bool, cfg config.Config) (net.Conn, error) {
	md := xmetadata.NewMetadata(cfg.Metadata())
	d := e.dialer
	if d == nil {
		var err error
		d, err = m.newDialer(md)
		if err != nil {
			m.fail(e, created, "dialer init", err)
			return nil, err
		}
		if d == nil {
			m.fail(e, created, "dialer init", errNoDialer)
			return nil, errNoDialer
		}
		e.dialer = d
	}

	connector := forward.NewConnector(gostconnector.LoggerOption(gostLogger{m.logger}))
	if err := connector.Init(md); err != nil {
		m.fail(e, created, "connector init", err)
		return nil, err
	}

	dialCtx, cancel := context.WithTimeout(ctx, m.dialTimeout)
	raw, err := d.Dial(dialCtx, e.endpoint, gostdialer.NetDialerDialOption(e.base))
	cancel()
	if err != nil {
		m.fail(e, created, "kcp dial", err)
		return nil, err
	}

	connCtx, cancelConnect := context.WithTimeout(ctx, m.streamTimeout)
	stream, err := connector.Connect(connCtx, raw, "tcp", "")
	cancelConnect()
	if err != nil {
		raw.Close()
		m.fail(e, created, "stream open", err)
		return nil, err
	}
	if stream == nil {
		raw.Close()
		m.fail(e, created, "stream open", errNoForwardConn)
		return nil, errNoForwardConn
	}
	if created {
		if err := m.publish(e); err != nil {
			stream.Close()
			m.fail(e, true, "publish", err)
			return nil, err
		}
	}
	e.activeStreams.Add(1)
	m.activeStreams.Add(1)
	m.totalStreams.Add(1)
	return &streamConn{Conn: stream, manager: m, entry: e}, nil
}

// publish makes a newly opened generation visible to other callers.
func (m *Manager) publish(e *entry) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errClosed
	}
	if e.health != healthOpening {
		m.mu.Unlock()
		return errStale
	}
	e.health = healthHealthy
	e.lastUsed = time.Now()
	m.finishCreationLocked(e)
	generation, endpoint := e.generation, e.endpoint
	m.mu.Unlock()

	m.logger.Infof("tunnel: new KCP generation %d for %s", generation, endpoint)
	return nil
}

// fail abandons a dial attempt. It releases the attempt's reference, taints
// the generation, and closes the base sockets if no stream still needs them.
func (m *Manager) fail(e *entry, created bool, phase string, cause error) {
	now := time.Now()

	m.mu.Lock()
	closed := m.closed
	wasTainted := e.health == healthTainted
	e.health = healthTainted
	e.lastUsed = now
	if created {
		m.finishCreationLocked(e)
	}
	if e.refs > 0 {
		e.refs--
	}
	closeBase := false
	if e.refs == 0 {
		delete(m.entries, e)
		closeBase = true
	}
	generation, endpoint := e.generation, e.endpoint
	m.mu.Unlock()

	if closeBase {
		e.base.Close()
	}
	if !wasTainted && !closed {
		m.logger.Warnf("tunnel: generation %d for %s tainted (%s): %v", generation, endpoint, phase, cause)
	}
}

// taint excludes an entry from new dials after an I/O error on a live stream.
// Active references keep its base sockets open until they drain.
func (m *Manager) taint(e *entry, op string, cause error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	wasTainted := e.health == healthTainted
	taintedNow := e.health == healthHealthy
	if taintedNow {
		e.health = healthTainted
	}
	e.lastUsed = time.Now()
	generation, endpoint := e.generation, e.endpoint
	m.mu.Unlock()

	if taintedNow {
		m.taints.Add(1)
	}
	if !wasTainted {
		m.logger.Warnf("tunnel: generation %d for %s tainted (%s): %v", generation, endpoint, op, cause)
	}
}

// release drops one stream reference and closes a tainted generation's base
// sockets when it reaches zero.
func (m *Manager) release(e *entry) {
	m.mu.Lock()
	if e.refs > 0 {
		e.refs--
	}
	e.lastUsed = time.Now()
	closeBase := false
	if e.refs == 0 && (e.health != healthHealthy || m.closed) {
		delete(m.entries, e)
		closeBase = true
	}
	generation, endpoint := e.generation, e.endpoint
	m.mu.Unlock()

	if closeBase {
		e.base.Close()
		m.logger.Debugf("tunnel: generation %d for %s drained", generation, endpoint)
	}
}

func (m *Manager) finishCreationLocked(e *entry) {
	c := e.creation
	if c == nil {
		return
	}
	e.creation = nil
	if m.creators[e.fingerprint] == c {
		delete(m.creators, e.fingerprint)
	}
	close(c.done)
}

// Close shuts down the manager. New Dial calls fail immediately. Existing
// generations, including active ones, have their base sockets closed so that
// blocked reads and writes return. Close is idempotent and safe to call
// concurrently with Dial.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	close(m.closedCh)
	entries := make([]*entry, 0, len(m.entries))
	for e := range m.entries {
		entries = append(entries, e)
		e.refs = 0
	}
	m.entries = make(map[*entry]struct{})
	m.mu.Unlock()

	for _, e := range entries {
		e.base.Close()
	}
	if len(entries) > 0 {
		m.logger.Infof("tunnel: closed %d session generation(s)", len(entries))
	} else {
		m.logger.Debugf("tunnel: closed with no cached sessions")
	}
}

// Clear drops the tunnel cache. Idle generations are closed immediately;
// active streams keep draining and close their own base sockets on release.
func (m *Manager) Clear() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	var closeBases []*trackedDialer
	cleared := 0
	for e := range m.entries {
		if e.health != healthTainted {
			e.health = healthTainted
			cleared++
		}
		if e.refs == 0 {
			delete(m.entries, e)
			closeBases = append(closeBases, e.base)
		}
	}
	m.mu.Unlock()

	for _, base := range closeBases {
		base.Close()
	}
	if cleared > 0 {
		m.logger.Infof("tunnel: cleared %d session generation(s)", cleared)
	}
}
