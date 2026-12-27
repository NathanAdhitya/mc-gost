package proxy

import (
	"errors"
	"fmt"
	"net"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"mc-gost/internal/config"
	"mc-gost/internal/logging"
	"mc-gost/internal/testutil"
)

func testLogger() *logging.Logger {
	return logging.New(logging.NewRing(200), nil)
}

// Test helpers inspect internal state under the owning mutex without adding
// production-only accessors.

func domainCountOf(l *limiter) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.domains)
}

func hostCountOf(t *statusThrottle) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.hosts)
}

func waitForGoroutineLimit(limit int, timeout time.Duration) int {
	var n int
	testutil.Poll(timeout, func() bool {
		n = runtime.NumGoroutine()
		return n <= limit
	})
	return n
}

func TestConcurrentAcceptsAndClose(t *testing.T) {
	for round := 0; round < 10; round++ {
		s := New(Options{
			ListenAddr:       "127.0.0.1:0",
			Logger:           testLogger(),
			Discovery:        &fakeDiscovery{err: errors.New("no config")},
			Tunnels:          &fakeTunnels{},
			HandshakeTimeout: 100 * time.Millisecond,
		})
		if err := s.Start(); err != nil {
			t.Fatalf("round %d: start: %v", round, err)
		}
		addr := s.Snapshot().Listening

		var held []net.Conn
		for i := 0; i < 8; i++ {
			c, err := net.DialTimeout("tcp", addr, time.Second)
			if err != nil {
				t.Fatalf("round %d: dial held connection: %v", round, err)
			}
			if _, err := c.Write([]byte{0x05}); err != nil {
				c.Close()
				t.Fatalf("round %d: write partial handshake: %v", round, err)
			}
			held = append(held, c)
		}

		var wg sync.WaitGroup
		stop := make(chan struct{})
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
					}
					c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
					if err != nil {
						return
					}
					_, _ = c.Write([]byte{0x05})
					_ = c.Close()
				}
			}()
		}

		start := time.Now()
		if err := s.Close(); err != nil {
			t.Fatalf("round %d: close: %v", round, err)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("round %d: Close took %s", round, elapsed)
		}
		close(stop)
		wg.Wait()
		for _, c := range held {
			_ = c.Close()
		}

		snap := s.Snapshot()
		if snap.State != "Stopped" || snap.Listening != "" {
			t.Fatalf("round %d: snapshot after close = %+v", round, snap)
		}
		if c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
			c.Close()
			t.Fatalf("round %d: listener still accepting after close", round)
		}
		testutil.WaitFor(t, "active connections to finish", time.Second, func() bool { return s.Stats().Active == 0 })
	}
}

func TestRebindAndRetryListenWithActiveConnections(t *testing.T) {
	cfg := testConfig()
	disc := &fakeDiscovery{cached: &cfg}
	tun := &fakeTunnels{queue: make(chan net.Conn, 4)}
	s := startTestServer(t, Options{Discovery: disc, Tunnels: tun})
	oldAddr := s.Snapshot().Listening

	client := dialServer(t, s)
	defer client.Close()
	handshake := testutil.Handshake("mc.example.com", 763, 2)
	if _, err := client.Write(handshake); err != nil {
		t.Fatal(err)
	}
	upstream := waitTunnel(t, tun)
	readExact(t, upstream, handshake)
	testutil.WaitFor(t, "connected stats", time.Second, func() bool {
		st := s.Stats()
		return st.Active == 1 && st.Connected == 1
	})

	if err := s.RetryListen(); err != nil {
		t.Fatalf("RetryListen while listening: %v", err)
	}
	if got := s.Snapshot().Listening; got != oldAddr {
		t.Fatalf("listener changed on no-op RetryListen: %q != %q", got, oldAddr)
	}
	if _, err := client.Write([]byte("before-rebind")); err != nil {
		t.Fatal(err)
	}
	readExact(t, upstream, []byte("before-rebind"))

	newAddr := testutil.FreeLoopbackAddr(t)
	if err := s.Rebind(newAddr); err != nil {
		t.Fatalf("Rebind: %v", err)
	}
	if got := s.Snapshot().Listening; got != newAddr {
		t.Fatalf("listening after Rebind = %q, want %q", got, newAddr)
	}
	if c, err := net.DialTimeout("tcp", oldAddr, 100*time.Millisecond); err == nil {
		c.Close()
		t.Fatal("old listener still accepting after Rebind")
	}
	if _, err := upstream.Write([]byte("after-rebind")); err != nil {
		t.Fatal(err)
	}
	readExact(t, client, []byte("after-rebind"))

	newClient, err := net.DialTimeout("tcp", newAddr, time.Second)
	if err != nil {
		t.Fatalf("dial rebound listener: %v", err)
	}
	defer newClient.Close()
	if _, err := newClient.Write(handshake); err != nil {
		t.Fatal(err)
	}
	upstream2 := waitTunnel(t, tun)
	readExact(t, upstream2, handshake)
	testutil.WaitFor(t, "two connected stats", time.Second, func() bool {
		st := s.Stats()
		return st.Active == 2 && st.Connected == 2
	})

	if err := s.RetryListen(); err != nil {
		t.Fatalf("RetryListen with active connections: %v", err)
	}
	if got := s.Snapshot().Listening; got != newAddr {
		t.Fatalf("listener changed on RetryListen with active connections: %q", got)
	}
	if st := s.Stats(); st.Active != 2 || st.Connected != 2 {
		t.Fatalf("active connections changed after RetryListen: %+v", st)
	}

	s.Pause()
	if snap := s.Snapshot(); snap.State != "Paused" || snap.Listening != "" {
		t.Fatalf("snapshot after Pause = %+v", snap)
	}
	if err := s.RetryListen(); err != nil {
		t.Fatalf("RetryListen while paused: %v", err)
	}
	if got := s.Snapshot().Listening; got != "" {
		t.Fatalf("paused RetryListen bound listener %q", got)
	}
	if st := s.Stats(); st.Active != 2 || st.Connected != 2 {
		t.Fatalf("active connections changed after Pause: %+v", st)
	}
	if err := s.Resume(); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got := s.Snapshot().Listening; got == "" {
		t.Fatal("Resume did not bind listener")
	}
	if _, err := client.Write([]byte("after-resume")); err != nil {
		t.Fatal(err)
	}
	readExact(t, upstream, []byte("after-resume"))
	if st := s.Stats(); st.Active != 2 || st.Connected != 2 {
		t.Fatalf("active connections changed across Pause/Resume: %+v", st)
	}
}

func TestDomainBookkeepingCleanup(t *testing.T) {
	s := New(Options{PerDomainLimit: 2})
	if got := domainCountOf(s.limits); got != 0 {
		t.Fatalf("initial domain count = %d", got)
	}

	for _, host := range []string{"a.example.com", "b.example.com", "c.example.com"} {
		for i := 0; i < 2; i++ {
			if !s.limits.acquireDomain(host) {
				t.Fatalf("acquire %s slot %d denied", host, i)
			}
		}
		if s.limits.acquireDomain(host) {
			t.Fatalf("acquire %s over limit allowed", host)
		}
		for i := 0; i < 2; i++ {
			s.limits.releaseDomain(host)
		}
		if got := domainCountOf(s.limits); got != 0 {
			t.Fatalf("domain map retained %d entries after releasing %s", got, host)
		}
	}

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			host := fmt.Sprintf("h%d.example.com", g%4)
			for i := 0; i < 100; i++ {
				if s.limits.acquireDomain(host) {
					s.limits.releaseDomain(host)
				}
			}
		}(g)
	}
	wg.Wait()
	if got := domainCountOf(s.limits); got != 0 {
		t.Fatalf("domain map retained %d entries after concurrent release", got)
	}
	s.limits.releaseDomain("unknown.example.com")
	if got := domainCountOf(s.limits); got != 0 {
		t.Fatalf("releasing unknown domain created %d entries", got)
	}
}

func TestStatusHostBucketsBounded(t *testing.T) {
	s := New(Options{
		StatusPerSecond:       1e9,
		StatusBurst:           1e9,
		GlobalStatusPerSecond: 1e9,
		GlobalStatusBurst:     1e9,
	})
	maxHosts := 0
	for i := 0; i < 5000; i++ {
		host := fmt.Sprintf("host%d.example.com", i)
		if !s.throttle.allow(host) {
			t.Fatalf("allowStatus denied for fresh host %s", host)
		}
		n := hostCountOf(s.throttle)
		if n > 1024 {
			t.Fatalf("status host bucket map grew to %d entries", n)
		}
		if n > maxHosts {
			maxHosts = n
		}
	}
	if maxHosts != 1024 {
		t.Fatalf("max status host buckets = %d, want 1024", maxHosts)
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				s.throttle.allow(fmt.Sprintf("g%d-h%d.example.com", g, i))
			}
		}(g)
	}
	wg.Wait()
	if got := hostCountOf(s.throttle); got == 0 || got > 1024 {
		t.Fatalf("status host bucket map size after concurrent use = %d", got)
	}
}

func TestSnapshotStatePrecedenceAndTruncation(t *testing.T) {
	// Starting beats Paused for a server that has never started.
	s0 := New(Options{
		Logger:    testLogger(),
		Discovery: &fakeDiscovery{},
		Tunnels:   &fakeTunnels{},
	})
	s0.Pause()
	if snap := s0.Snapshot(); snap.State != "Starting" || snap.Listening != "" {
		t.Fatalf("never-started paused snapshot = %+v", snap)
	}
	s0.Close()
	if snap := s0.Snapshot(); snap.State != "Stopped" || snap.Listening != "" {
		t.Fatalf("closed never-started snapshot = %+v", snap)
	}

	// Error beats Paused, and Stopped beats Error.
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	sErr := New(Options{
		ListenAddr: busy.Addr().String(),
		Logger:     testLogger(),
		Discovery:  &fakeDiscovery{},
		Tunnels:    &fakeTunnels{},
	})
	if err := sErr.Start(); err == nil {
		t.Fatal("Start succeeded on busy port")
	}
	snap := sErr.Snapshot()
	if snap.State != "Error" || snap.LastError == "" {
		t.Fatalf("bind failure snapshot = %+v", snap)
	}
	sErr.Pause()
	if snap := sErr.Snapshot(); snap.State != "Error" {
		t.Fatalf("paused bind failure state = %q, want Error", snap.State)
	}
	sErr.Close()
	if snap := sErr.Snapshot(); snap.State != "Stopped" {
		t.Fatalf("closed bind failure state = %q, want Stopped", snap.State)
	}

	cfg := testConfig()
	disc := &fakeDiscovery{cached: &cfg}
	tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
	s := startTestServer(t, Options{
		Discovery:        disc,
		Tunnels:          tun,
		HandshakeTimeout: time.Second,
	})
	if snap := s.Snapshot(); snap.State != "Waiting" || snap.Listening == "" {
		t.Fatalf("started idle snapshot = %+v", snap)
	}

	client := dialServer(t, s)
	defer client.Close()
	testutil.WaitFor(t, "active connection", time.Second, func() bool { return s.Stats().Active == 1 })
	if snap := s.Snapshot(); snap.State != "Connecting" || snap.Active != 1 {
		t.Fatalf("connecting snapshot = %+v", snap)
	}

	if _, err := client.Write(testutil.Handshake("mc.example.com", 763, 2)); err != nil {
		t.Fatal(err)
	}
	_ = waitTunnel(t, tun)
	testutil.WaitFor(t, "connected stats", time.Second, func() bool {
		st := s.Stats()
		return st.Active == 1 && st.Connected == 1
	})
	snap = s.Snapshot()
	if snap.State != "Connected" || snap.Active != 1 || snap.LastHost != "mc.example.com" || snap.Tunnel == "" {
		t.Fatalf("connected snapshot = %+v", snap)
	}
	if snap.Key != config.RedactedKey(cfg.Key) || snap.Key == cfg.Key {
		t.Fatalf("snapshot key = %q, want redacted", snap.Key)
	}

	// Paused beats Connected/Connecting.
	s.Pause()
	snap = s.Snapshot()
	if snap.State != "Paused" || snap.Listening != "" || snap.Active != 1 {
		t.Fatalf("paused active snapshot = %+v", snap)
	}

	s.fail("mc.example.com", "discovery", errors.New(strings.Repeat("x", 600)))
	snap = s.Snapshot()
	if len(snap.LastError) != 512+len("…") || !strings.HasSuffix(snap.LastError, "…") {
		t.Fatalf("last error was not truncated: len=%d", len(snap.LastError))
	}
}

func TestSnapshotConsistencyDuringLifecycle(t *testing.T) {
	cfg := testConfig()
	disc := &fakeDiscovery{cached: &cfg}
	tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
	s := startTestServer(t, Options{Discovery: disc, Tunnels: tun})

	client := dialServer(t, s)
	defer client.Close()
	if _, err := client.Write(testutil.Handshake("mc.example.com", 763, 2)); err != nil {
		t.Fatal(err)
	}
	_ = waitTunnel(t, tun)
	testutil.WaitFor(t, "connected stats", time.Second, func() bool {
		st := s.Stats()
		return st.Active == 1 && st.Connected == 1
	})

	errCh := make(chan string, 1)
	report := func(msg string) {
		select {
		case errCh <- msg:
		default:
		}
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				snap := s.Snapshot()
				switch snap.State {
				case "Paused":
					if snap.Listening != "" {
						report(fmt.Sprintf("paused snapshot has listener %q", snap.Listening))
					}
				case "Connected":
					if snap.Listening == "" || snap.Active == 0 {
						report(fmt.Sprintf("connected snapshot inconsistent: %+v", snap))
					}
				case "Connecting":
					if snap.Active == 0 {
						report(fmt.Sprintf("connecting snapshot has zero active: %+v", snap))
					}
				case "Waiting":
					if snap.Listening == "" || snap.Active != 0 {
						report(fmt.Sprintf("waiting snapshot inconsistent: %+v", snap))
					}
				case "Starting", "Error", "Stopped":
					report(fmt.Sprintf("unexpected state during active lifecycle: %+v", snap))
				default:
					report(fmt.Sprintf("unknown snapshot state: %+v", snap))
				}
				runtime.Gosched()
			}
		}()
	}

	for i := 0; i < 100; i++ {
		s.Pause()
		if snap := s.Snapshot(); snap.State != "Paused" || snap.Listening != "" {
			t.Fatalf("iteration %d: snapshot after Pause = %+v", i, snap)
		}
		if err := s.Rebind("127.0.0.1:0"); err != nil {
			t.Fatalf("iteration %d: Rebind while paused: %v", i, err)
		}
		if snap := s.Snapshot(); snap.State != "Paused" || snap.Listening != "" {
			t.Fatalf("iteration %d: snapshot after paused Rebind = %+v", i, snap)
		}
		if err := s.Resume(); err != nil {
			t.Fatalf("iteration %d: Resume: %v", i, err)
		}
		if snap := s.Snapshot(); snap.State != "Connected" || snap.Listening == "" || snap.Active != 1 {
			t.Fatalf("iteration %d: snapshot after Resume = %+v", i, snap)
		}
		if err := s.Rebind("127.0.0.1:0"); err != nil {
			t.Fatalf("iteration %d: Rebind while connected: %v", i, err)
		}
		if snap := s.Snapshot(); snap.State != "Connected" || snap.Listening == "" || snap.Active != 1 {
			t.Fatalf("iteration %d: snapshot after active Rebind = %+v", i, snap)
		}
	}
	close(stop)
	wg.Wait()
	select {
	case msg := <-errCh:
		t.Fatal(msg)
	default:
	}

	s.Close()
	if snap := s.Snapshot(); snap.State != "Stopped" || snap.Listening != "" {
		t.Fatalf("snapshot after Close = %+v", snap)
	}
	testutil.WaitFor(t, "active connections to finish", time.Second, func() bool { return s.Stats().Active == 0 })
}

func TestLifecycleOperationsAfterClose(t *testing.T) {
	s := startTestServer(t, Options{Discovery: &fakeDiscovery{}, Tunnels: &fakeTunnels{}})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(); err == nil || err.Error() != "proxy is closed" {
		t.Fatalf("Start after Close = %v, want proxy is closed", err)
	}
	if err := s.Resume(); err == nil || err.Error() != "proxy is closed" {
		t.Fatalf("Resume after Close = %v, want proxy is closed", err)
	}
	if err := s.Rebind("127.0.0.1:0"); err == nil || err.Error() != "proxy is closed" {
		t.Fatalf("Rebind after Close = %v, want proxy is closed", err)
	}
	if err := s.RetryListen(); err != nil {
		t.Fatalf("RetryListen after Close = %v, want nil", err)
	}
	if snap := s.Snapshot(); snap.State != "Stopped" || snap.Listening != "" {
		t.Fatalf("snapshot after closed operations = %+v", snap)
	}
}

func TestConcurrentLifecycleOperations(t *testing.T) {
	s := New(Options{
		ListenAddr:       "127.0.0.1:0",
		Logger:           testLogger(),
		Discovery:        &fakeDiscovery{},
		Tunnels:          &fakeTunnels{},
		HandshakeTimeout: 100 * time.Millisecond,
	})
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}

	errCh := make(chan error, 1)
	report := func(err error) {
		if err == nil {
			return
		}
		select {
		case errCh <- err:
		default:
		}
	}
	var wg sync.WaitGroup
	run := func(fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				fn()
			}
		}()
	}
	run(func() { s.Pause() })
	run(func() { report(s.Resume()) })
	run(func() { report(s.Rebind("127.0.0.1:0")) })
	run(func() { report(s.RetryListen()) })
	wg.Wait()
	select {
	case err := <-errCh:
		t.Fatalf("concurrent lifecycle operation: %v", err)
	default:
	}

	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if snap := s.Snapshot(); snap.State != "Stopped" || snap.Listening != "" {
		t.Fatalf("snapshot after concurrent lifecycle + Close = %+v", snap)
	}
}

func TestNoGoroutineGrowthAfterAbortedAndClosedConnections(t *testing.T) {
	cfg := testConfig()
	disc := &fakeDiscovery{cached: &cfg}
	tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
	baseline := runtime.NumGoroutine()
	s := startTestServer(t, Options{
		Discovery:        disc,
		Tunnels:          tun,
		HandshakeTimeout: 100 * time.Millisecond,
	})
	addr := s.Snapshot().Listening

	// Warm up the accept loop and finish one aborted handler before sampling.
	warm, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = warm.Write([]byte{0x05})
	_ = warm.Close()
	testutil.WaitFor(t, "warm-up connection cleanup", time.Second, func() bool {
		st := s.Stats()
		return st.Total == 1 && st.Active == 0
	})
	s.tracker.waitHandlers()
	before := runtime.NumGoroutine()

	for i := 0; i < 40; i++ {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.Write([]byte{0x05})
		_ = c.Close()
	}
	for i := 0; i < 20; i++ {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Write(testutil.Handshake("mc.example.com", 763, 2)); err != nil {
			c.Close()
			t.Fatal(err)
		}
		var up net.Conn
		select {
		case up = <-tun.queue:
		case <-time.After(2 * time.Second):
			c.Close()
			t.Fatal("tunnel not dialed")
		}
		_ = c.Close()
		_ = up.Close()
	}
	testutil.WaitFor(t, "all connections to close", time.Second, func() bool {
		st := s.Stats()
		return st.Total == 61 && st.Active == 0 && st.Connected == 0
	})
	s.tracker.waitHandlers()
	const slack = 4
	if got := waitForGoroutineLimit(before+slack, 3*time.Second); got > before+slack {
		t.Fatalf("goroutines grew from %d to %d after closing connections", before, got)
	}

	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got := waitForGoroutineLimit(baseline+2, 3*time.Second); got > baseline+2 {
		t.Fatalf("goroutines after Close = %d, baseline = %d", got, baseline)
	}
}
