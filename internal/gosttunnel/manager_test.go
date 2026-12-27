package gosttunnel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	gostdialer "github.com/go-gost/core/dialer"
	gostmetadata "github.com/go-gost/core/metadata"

	"mc-gost/internal/config"
	"mc-gost/internal/logging"
	"mc-gost/internal/testutil"
)

const testKey = "test-key-0123456789"

func testConfig(t *testing.T, host string) config.Config {
	t.Helper()
	body := fmt.Sprintf(`{"version":1,"host":%q,"port":8443,"crypt":"aes","key":%q}`, host, testKey)
	cfg, err := config.Parse([]byte(body), config.Overrides{}, nil)
	if err != nil {
		t.Fatalf("config.Parse(%s): %v", host, err)
	}
	return cfg
}

type fakePlan struct {
	fail bool
	hang bool
}

type fakeStream struct {
	net.Conn

	mu      sync.Mutex
	readErr error
}

func (s *fakeStream) Read(p []byte) (int, error) {
	s.mu.Lock()
	err := s.readErr
	s.mu.Unlock()
	if err != nil {
		return 0, err
	}
	return s.Conn.Read(p)
}

func (s *fakeStream) setReadError(err error) {
	s.mu.Lock()
	s.readErr = err
	s.mu.Unlock()
}

type fakeDialer struct {
	id   int
	plan fakePlan
	md   gostmetadata.Metadata

	mu       sync.Mutex
	streams  []*fakeStream
	dials    int
	started  chan struct{}
	startOne sync.Once
}

func (d *fakeDialer) Init(md gostmetadata.Metadata) error {
	d.md = md
	return nil
}

func (d *fakeDialer) Dial(ctx context.Context, _ string, opts ...gostdialer.DialOption) (net.Conn, error) {
	var options gostdialer.DialOptions
	for _, opt := range opts {
		opt(&options)
	}
	if options.Dialer == nil {
		return nil, errors.New("fake dialer: missing NetDialerDialOption")
	}

	base, err := options.Dialer.Dial(ctx, "udp", "")
	if err != nil {
		return nil, err
	}

	d.mu.Lock()
	d.dials++
	d.mu.Unlock()

	if d.plan.fail {
		base.Close()
		return nil, errors.New("fake kcp dial failure")
	}
	if d.plan.hang {
		d.startOne.Do(func() { close(d.started) })
		done := make(chan error, 1)
		go func() {
			buf := make([]byte, 1)
			_, readErr := base.Read(buf)
			done <- readErr
		}()
		select {
		case readErr := <-done:
			return nil, readErr
		case <-ctx.Done():
			base.Close()
			return nil, ctx.Err()
		}
	}

	client, server := net.Pipe()
	stream := &fakeStream{Conn: client}
	d.mu.Lock()
	d.streams = append(d.streams, stream)
	d.mu.Unlock()

	// Keep the peer alive until the test or the client closes it.
	go func() {
		buf := make([]byte, 1)
		_, _ = server.Read(buf)
		server.Close()
	}()

	return stream, nil
}

func (d *fakeDialer) lastStream(t *testing.T) *fakeStream {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.streams) == 0 {
		t.Fatal("fake dialer has no streams")
	}
	return d.streams[len(d.streams)-1]
}

type fakeFactory struct {
	mu       sync.Mutex
	plans    []fakePlan
	dialers  []*fakeDialer
	metadata []gostmetadata.Metadata
	err      error
}

func (f *fakeFactory) New(md gostmetadata.Metadata) (gostdialer.Dialer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	plan := fakePlan{}
	if len(f.plans) > 0 {
		plan = f.plans[0]
		f.plans = f.plans[1:]
	}
	d := &fakeDialer{
		id:      len(f.dialers) + 1,
		plan:    plan,
		md:      md,
		started: make(chan struct{}),
	}
	f.dialers = append(f.dialers, d)
	f.metadata = append(f.metadata, md)
	return d, nil
}

func (f *fakeFactory) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.dialers)
}

func (f *fakeFactory) dialer(t *testing.T, i int) *fakeDialer {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if i >= len(f.dialers) {
		t.Fatalf("factory has %d dialers, want index %d", len(f.dialers), i)
	}
	return f.dialers[i]
}

func (f *fakeFactory) metadataAt(t *testing.T, i int) gostmetadata.Metadata {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if i >= len(f.metadata) {
		t.Fatalf("factory has %d metadata values, want index %d", len(f.metadata), i)
	}
	return f.metadata[i]
}

type fakeUDPInner struct {
	addr *net.UDPAddr
}

func (d fakeUDPInner) Dial(ctx context.Context, _, _ string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return net.DialUDP("udp4", nil, d.addr)
}

type rig struct {
	m       *Manager
	factory *fakeFactory
	logger  *logging.Logger
	ring    *logging.Ring
	udp     *net.UDPAddr

	mu    sync.Mutex
	bases []*trackedDialer
}

func newRig(t *testing.T, opts Options) *rig {
	t.Helper()
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	t.Cleanup(func() { server.Close() })

	r := &rig{
		factory: &fakeFactory{},
		ring:    logging.NewRing(200),
		udp:     server.LocalAddr().(*net.UDPAddr),
	}
	r.logger = logging.New(r.ring, nil)
	opts.Logger = r.logger

	r.m = New(opts)
	r.m.newDialer = r.factory.New
	r.m.newBase = func(string) *trackedDialer {
		base := newTrackedDialer(fakeUDPInner{addr: r.udp})
		r.mu.Lock()
		r.bases = append(r.bases, base)
		r.mu.Unlock()
		return base
	}
	t.Cleanup(r.m.Close)
	return r
}

func (r *rig) base(t *testing.T, i int) *trackedDialer {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if i >= len(r.bases) {
		t.Fatalf("rig has %d bases, want index %d", len(r.bases), i)
	}
	return r.bases[i]
}

func (r *rig) baseCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.bases)
}

func trackedState(b *trackedDialer) (closed bool, conns int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed, len(b.conns)
}

func TestDialRetriesWithFreshGeneration(t *testing.T) {
	r := newRig(t, Options{})
	r.factory.plans = []fakePlan{{fail: true}, {}}
	cfg := testConfig(t, "tunnel1.example.com")

	conn, err := r.m.Dial(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	if got := r.factory.count(); got != 2 {
		t.Fatalf("factory calls = %d, want 2", got)
	}
	if got := r.baseCount(); got != 2 {
		t.Fatalf("base dialers = %d, want 2", got)
	}
	if closed, _ := trackedState(r.base(t, 0)); !closed {
		t.Fatal("failed generation base socket is still open")
	}
	if closed, _ := trackedState(r.base(t, 1)); closed {
		t.Fatal("healthy generation base socket was closed")
	}
	if got := r.factory.dialer(t, 0).dials; got != 1 {
		t.Fatalf("failed dialer dials = %d, want 1", got)
	}
	if got := r.factory.dialer(t, 1).dials; got != 1 {
		t.Fatalf("fresh dialer dials = %d, want 1", got)
	}
}

func TestTaintedGenerationNotReusedAndPinsBase(t *testing.T) {
	r := newRig(t, Options{})
	cfg := testConfig(t, "tunnel2.example.com")

	conn1, err := r.m.Dial(context.Background(), cfg)
	if err != nil {
		t.Fatalf("first Dial: %v", err)
	}
	if got := r.factory.count(); got != 1 {
		t.Fatalf("factory calls = %d, want 1", got)
	}

	stream := r.factory.dialer(t, 0).lastStream(t)
	stream.setReadError(errors.New("simulated NAT blackhole"))
	if _, err := conn1.Read(make([]byte, 1)); err == nil {
		t.Fatal("expected read error")
	}

	conn2, err := r.m.Dial(context.Background(), cfg)
	if err != nil {
		t.Fatalf("second Dial: %v", err)
	}
	if got := r.factory.count(); got != 2 {
		t.Fatalf("tainted generation was reused: factory calls = %d, want 2", got)
	}

	oldBase := r.base(t, 0)
	if closed, conns := trackedState(oldBase); closed || conns != 1 {
		t.Fatalf("old base state = closed:%v conns:%d, want open with 1 conn while stream active", closed, conns)
	}
	newBase := r.base(t, 1)
	if closed, _ := trackedState(newBase); closed {
		t.Fatal("new generation base is closed")
	}

	if err := conn1.Close(); err != nil {
		t.Fatalf("close old stream: %v", err)
	}
	if closed, _ := trackedState(oldBase); !closed {
		t.Fatal("old base socket was not closed after its last stream drained")
	}
	if closed, _ := trackedState(newBase); closed {
		t.Fatal("new healthy base was closed by old stream release")
	}

	// Double Close on both the stream and the manager must not panic.
	if err := conn1.Close(); err != nil {
		t.Fatalf("second stream Close: %v", err)
	}
	conn2.Close()
	conn2.Close()
	r.m.Close()
	r.m.Close()
	if closed, _ := trackedState(newBase); !closed {
		t.Fatal("manager Close did not close the healthy base socket")
	}
}

func TestIdleEvictionOnDial(t *testing.T) {
	r := newRig(t, Options{IdleTTL: time.Minute})
	cfg := testConfig(t, "tunnel3.example.com")

	conn, err := r.m.Dial(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	conn.Close()

	r.m.mu.Lock()
	var e *entry
	for candidate := range r.m.entries {
		e = candidate
	}
	if e == nil {
		r.m.mu.Unlock()
		t.Fatal("no cached entry after Dial")
	}
	e.lastUsed = time.Now().Add(-2 * time.Minute)
	r.m.mu.Unlock()

	conn2, err := r.m.Dial(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Dial after idle: %v", err)
	}
	defer conn2.Close()

	if got := r.factory.count(); got != 2 {
		t.Fatalf("idle entry was reused: factory calls = %d, want 2", got)
	}
	if closed, _ := trackedState(r.base(t, 0)); !closed {
		t.Fatal("idle base socket was not closed")
	}
	if closed, _ := trackedState(r.base(t, 1)); closed {
		t.Fatal("new base socket is closed")
	}
}

func TestMaxEntriesEvictsIdleLRU(t *testing.T) {
	r := newRig(t, Options{MaxEntries: 2})
	cfgA := testConfig(t, "a.example.com")
	cfgB := testConfig(t, "b.example.com")
	cfgC := testConfig(t, "c.example.com")

	connA, err := r.m.Dial(context.Background(), cfgA)
	if err != nil {
		t.Fatalf("Dial A: %v", err)
	}
	connA.Close()
	connB, err := r.m.Dial(context.Background(), cfgB)
	if err != nil {
		t.Fatalf("Dial B: %v", err)
	}
	connB.Close()

	// Make A unambiguously the least recently used entry.
	cfgAFingerprint := cfgA.Fingerprint()
	r.m.mu.Lock()
	for e := range r.m.entries {
		if e.fingerprint == cfgAFingerprint {
			e.lastUsed = time.Now().Add(-time.Hour)
		}
	}
	r.m.mu.Unlock()

	connC, err := r.m.Dial(context.Background(), cfgC)
	if err != nil {
		t.Fatalf("Dial C: %v", err)
	}
	defer connC.Close()

	if got := r.factory.count(); got != 3 {
		t.Fatalf("factory calls = %d, want 3", got)
	}
	if got := r.baseCount(); got != 3 {
		t.Fatalf("bases = %d, want 3", got)
	}
	if closed, _ := trackedState(r.base(t, 0)); !closed {
		t.Fatal("least-recently-used idle base was not closed")
	}

	r.m.mu.Lock()
	if got := len(r.m.entries); got != 2 {
		r.m.mu.Unlock()
		t.Fatalf("entries = %d after eviction, want 2", got)
	}
	r.m.mu.Unlock()
}

func TestMaxEntriesRefusesWhenAllActive(t *testing.T) {
	r := newRig(t, Options{MaxEntries: 2})
	cfgA := testConfig(t, "a.example.com")
	cfgB := testConfig(t, "b.example.com")
	cfgC := testConfig(t, "c.example.com")

	connA, err := r.m.Dial(context.Background(), cfgA)
	if err != nil {
		t.Fatalf("Dial A: %v", err)
	}
	defer connA.Close()
	connB, err := r.m.Dial(context.Background(), cfgB)
	if err != nil {
		t.Fatalf("Dial B: %v", err)
	}
	defer connB.Close()

	if _, err := r.m.Dial(context.Background(), cfgC); err == nil {
		t.Fatal("Dial C succeeded with all entries pinned")
	}
	if got := r.factory.count(); got != 2 {
		t.Fatalf("factory calls = %d, want 2", got)
	}

	r.m.mu.Lock()
	got := len(r.m.entries)
	r.m.mu.Unlock()
	if got != 2 {
		t.Fatalf("entries = %d, want 2", got)
	}
}

func TestMaxEntriesForceClosesOldestTaintedActiveGeneration(t *testing.T) {
	r := newRig(t, Options{MaxEntries: 2})
	cfgA := testConfig(t, "a.example.com")
	cfgB := testConfig(t, "b.example.com")
	cfgC := testConfig(t, "c.example.com")

	connA, err := r.m.Dial(context.Background(), cfgA)
	if err != nil {
		t.Fatalf("Dial A: %v", err)
	}
	defer connA.Close()
	streamA := r.factory.dialer(t, 0).lastStream(t)
	streamA.setReadError(errors.New("simulated NAT blackhole"))
	if _, err := connA.Read(make([]byte, 1)); err == nil {
		t.Fatal("expected read error")
	}

	connB, err := r.m.Dial(context.Background(), cfgB)
	if err != nil {
		t.Fatalf("Dial B: %v", err)
	}
	defer connB.Close()

	if closed, _ := trackedState(r.base(t, 0)); closed {
		t.Fatal("tainted generation base closed before its stream drained")
	}

	connC, err := r.m.Dial(context.Background(), cfgC)
	if err != nil {
		t.Fatalf("Dial C with active tainted generation: %v", err)
	}
	defer connC.Close()

	if got := r.factory.count(); got != 3 {
		t.Fatalf("factory calls = %d, want 3", got)
	}
	if closed, _ := trackedState(r.base(t, 0)); !closed {
		t.Fatal("oldest tainted generation base was not force-closed")
	}
	if closed, _ := trackedState(r.base(t, 1)); closed {
		t.Fatal("healthy generation B was closed")
	}
	if closed, _ := trackedState(r.base(t, 2)); closed {
		t.Fatal("new healthy generation C was closed")
	}

	r.m.mu.Lock()
	got := len(r.m.entries)
	r.m.mu.Unlock()
	if got != 2 {
		t.Fatalf("entries = %d after force close, want 2", got)
	}
	if !strings.Contains(joinLogMessages(r.ring.Entries()), "force-closed oldest tainted generation 1") {
		t.Fatalf("force-close was not logged: %v", r.ring.Entries())
	}
}

func joinLogMessages(entries []logging.Entry) string {
	parts := make([]string, 0, len(entries))
	for _, entry := range entries {
		parts = append(parts, entry.Message)
	}
	return strings.Join(parts, "\n")
}

func TestClearDrainsActiveGeneration(t *testing.T) {
	r := newRig(t, Options{})
	cfg := testConfig(t, "tunnel4.example.com")

	conn1, err := r.m.Dial(context.Background(), cfg)
	if err != nil {
		t.Fatalf("first Dial: %v", err)
	}
	oldBase := r.base(t, 0)

	r.m.Clear()
	if closed, _ := trackedState(oldBase); closed {
		t.Fatal("Clear closed a base socket that still has an active stream")
	}

	conn2, err := r.m.Dial(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Dial after Clear: %v", err)
	}
	if got := r.factory.count(); got != 2 {
		t.Fatalf("Cleared generation was reused: factory calls = %d, want 2", got)
	}

	conn1.Close()
	if closed, _ := trackedState(oldBase); !closed {
		t.Fatal("old base was not closed after its last stream drained")
	}
	if closed, _ := trackedState(r.base(t, 1)); closed {
		t.Fatal("new base was closed while active")
	}
	conn2.Close()
}

func TestCloseUnblocksDialAndRejectsNewDials(t *testing.T) {
	r := newRig(t, Options{})
	r.factory.plans = []fakePlan{{hang: true}}
	cfg := testConfig(t, "tunnel5.example.com")

	result := make(chan error, 1)
	go func() {
		_, err := r.m.Dial(context.Background(), cfg)
		result <- err
	}()

	testutil.WaitFor(t, "first dialer", 3*time.Second, func() bool { return r.factory.count() > 0 })
	d := r.factory.dialer(t, 0)
	select {
	case <-d.started:
	case <-time.After(3 * time.Second):
		t.Fatal("dialer did not start")
	}

	r.m.Close()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("in-flight Dial succeeded after Close")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not unblock in-flight Dial")
	}

	if _, err := r.m.Dial(context.Background(), cfg); err == nil {
		t.Fatal("Dial after Close succeeded")
	}
	r.m.Close()
}

func TestConcurrentDialAndClose(t *testing.T) {
	r := newRig(t, Options{})
	cfg := testConfig(t, "tunnel7.example.com")

	const dialers = 8
	conns := make(chan net.Conn, dialers)
	var wg sync.WaitGroup
	for i := 0; i < dialers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			conn, err := r.m.Dial(ctx, cfg)
			if err == nil {
				conns <- conn
			}
		}()
	}

	r.m.Close()
	wg.Wait()
	close(conns)

	for conn := range conns {
		conn.Close()
	}
	r.m.Close()
}

func TestConcurrentStreamCloseAndManagerClose(t *testing.T) {
	r := newRig(t, Options{})
	cfg := testConfig(t, "tunnel8.example.com")

	conn, err := r.m.Dial(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		conn.Close()
	}()
	go func() {
		defer wg.Done()
		r.m.Close()
	}()
	wg.Wait()

	// Both operations must tolerate a second call.
	conn.Close()
	r.m.Close()
}

func TestMetadataLayersPassedToFactoryAndKeyNotLogged(t *testing.T) {
	r := newRig(t, Options{})
	cfg := testConfig(t, "tunnel6.example.com")

	conn, err := r.m.Dial(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	md := r.factory.metadataAt(t, 0)
	if md == nil {
		t.Fatal("factory received nil metadata")
	}

	nested, ok := md.Get("kcp.config").(map[string]any)
	if !ok {
		t.Fatalf("kcp.config type = %T, want map[string]any", md.Get("kcp.config"))
	}
	if got := nested["key"]; got != cfg.Key {
		t.Fatalf("nested key = %v, want config key", got)
	}
	if got := nested["crypt"]; got != cfg.Crypt {
		t.Fatalf("nested crypt = %v, want %q", got, cfg.Crypt)
	}
	if got := nested["mtu"]; got != cfg.MTU {
		t.Fatalf("nested mtu = %v, want %d", got, cfg.MTU)
	}
	if got := nested["interval"]; got != cfg.Interval {
		t.Fatalf("nested interval = %v, want %d", got, cfg.Interval)
	}

	flat := map[string]any{
		"kcp.key":       cfg.Key,
		"kcp.crypt":     cfg.Crypt,
		"kcp.mtu":       cfg.MTU,
		"kcp.interval":  cfg.Interval,
		"kcp.rcvwnd":    cfg.RcvWnd,
		"kcp.sndwnd":    cfg.SndWnd,
		"kcp.smuxver":   cfg.SmuxVer,
		"kcp.keepalive": 10,
		"kcp.nocomp":    cfg.NoComp,
	}
	for key, want := range flat {
		if got := md.Get(key); got != want {
			t.Fatalf("%s = %v, want %v", key, got, want)
		}
	}

	entries := r.ring.Entries()
	if len(entries) == 0 {
		t.Fatal("expected lifecycle logs")
	}
	sawGeneration := false
	for _, entry := range entries {
		if strings.Contains(entry.Message, testKey) {
			t.Fatalf("log leaked the KCP key: %q", entry.Message)
		}
		if strings.Contains(entry.Message, "new KCP generation") {
			sawGeneration = true
		}
	}
	if !sawGeneration {
		t.Fatal("missing new-generation lifecycle log")
	}
}

func TestManagerStreamAndCloseDoNotLeakGoroutines(t *testing.T) {
	baseline := runtime.NumGoroutine()
	r := newRig(t, Options{})
	cfg := testConfig(t, "leak.example.com")

	conn, err := r.m.Dial(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("stream Close: %v", err)
	}
	r.m.Close()

	testutil.WaitFor(t, "stream and manager goroutines to drain", 3*time.Second, func() bool {
		return runtime.NumGoroutine() <= baseline+1
	})
	if got := runtime.NumGoroutine(); got > baseline+1 {
		t.Fatalf("goroutines = %d, baseline = %d", got, baseline)
	}
}

func TestTrackedDialerClosesAllConnsAndRejectsNew(t *testing.T) {
	r := newRig(t, Options{})
	base := newTrackedDialer(fakeUDPInner{addr: r.udp})

	conn, err := base.Dial(context.Background(), "udp", "")
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	if closed, conns := trackedState(base); closed || conns != 1 {
		t.Fatalf("state = closed:%v conns:%d, want open with 1 conn", closed, conns)
	}

	if err := base.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if closed, conns := trackedState(base); !closed || conns != 0 {
		t.Fatalf("state after Close = closed:%v conns:%d, want closed with 0 conns", closed, conns)
	}
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("tracked connection was not closed")
	}
	if _, err := base.Dial(context.Background(), "udp", ""); !errors.Is(err, errBaseClosed) {
		t.Fatalf("Dial after Close error = %v, want errBaseClosed", err)
	}
	if err := base.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}
