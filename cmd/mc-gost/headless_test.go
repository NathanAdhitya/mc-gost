//go:build headless

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"mc-gost/internal/config"
	"mc-gost/internal/gosttunnel"
	"mc-gost/internal/proxy"
	"mc-gost/internal/security"
	"mc-gost/internal/testutil"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *lockedBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *lockedBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

func (w *lockedBuffer) Reset() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.b.Reset()
}

// startHeadlessRuntimeOnFreePort starts a runtime on an ephemeral port and
// retries the release/bind race a bounded number of times before failing.
func startHeadlessRuntimeOnFreePort(t *testing.T, stderr io.Writer, configure func(*headlessRuntime)) (*headlessRuntime, int, time.Duration) {
	t.Helper()
	var rt *headlessRuntime
	var elapsed time.Duration
	port := testutil.RetryFreeLoopbackPort(t, "headless runtime failed to bind", testutil.EphemeralPortAttempts, func(port int) error {
		candidate := newHeadlessRuntime(headlessOptions{listenPort: port}, stderr)
		if configure != nil {
			configure(candidate)
		}
		started := time.Now()
		if err := candidate.start(); err != nil {
			candidate.close()
			return err
		}
		elapsed = time.Since(started)
		rt = candidate
		return nil
	})
	t.Cleanup(rt.close)
	return rt, port, elapsed
}

type headlessPipeRun struct {
	port   int
	pw     *io.PipeWriter
	codeCh chan int
}

// startRunHeadlessPipe launches the headless process with a stdin pipe and
// retries a bounded number of ephemeral port collisions.
func startRunHeadlessPipe(t *testing.T, stderr *lockedBuffer, argsFor func(port int) []string) headlessPipeRun {
	t.Helper()
	var last string
attempts:
	for attempt := 0; attempt < testutil.EphemeralPortAttempts; attempt++ {
		stderr.Reset()
		port := testutil.FreeLoopbackPort(t)
		pr, pw := io.Pipe()
		codeCh := make(chan int, 1)
		go func() {
			codeCh <- runHeadless(argsFor(port), pr, stderr)
		}()
		addr := "127.0.0.1:" + strconv.Itoa(port)
		deadline := time.Now().Add(2 * time.Second)
		for {
			select {
			case code := <-codeCh:
				_ = pw.Close()
				_ = pr.Close()
				last = "exit code " + strconv.Itoa(code) + ": " + stderr.String()
				continue attempts
			default:
			}
			conn, err := net.DialTimeout("tcp", addr, 50*time.Millisecond)
			if err == nil {
				conn.Close()
				t.Cleanup(func() { _ = pw.Close() })
				return headlessPipeRun{port: port, pw: pw, codeCh: codeCh}
			}
			if time.Now().After(deadline) {
				_ = pw.Close()
				code := waitHeadlessExit(t, codeCh, "after bind timeout")
				t.Fatalf("runHeadless did not bind after attempt %d (exit %d): %s", attempt+1, code, stderr.String())
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	t.Fatalf("runHeadless failed to start after %d attempts: %s", testutil.EphemeralPortAttempts, last)
	return headlessPipeRun{}
}

const childExitTimeout = 3 * time.Second

func waitHeadlessExit(t *testing.T, codeCh <-chan int, what string) int {
	t.Helper()
	select {
	case code := <-codeCh:
		return code
	case <-time.After(childExitTimeout):
		t.Fatalf("%s: runHeadless did not exit within %s", what, childExitTimeout)
		return 0
	}
}

func waitHelperExit(t *testing.T, done <-chan error, what string) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(childExitTimeout):
		t.Fatalf("%s: helper process did not exit within %s", what, childExitTimeout)
		return nil
	}
}

func TestParseHeadlessArgsDefaults(t *testing.T) {
	opts, err := parseHeadlessArgs(nil)
	if err != nil {
		t.Fatalf("parseHeadlessArgs: %v", err)
	}
	if opts.listenPort != 25565 || opts.watchStdin || opts.skipDNSFilter {
		t.Fatalf("defaults = %+v", opts)
	}
	if opts.overrides != (config.Overrides{}) {
		t.Fatalf("defaults have overrides: %+v", opts.overrides)
	}
}

func TestParseHeadlessArgsRejectsDeveloperMode(t *testing.T) {
	if _, err := parseHeadlessArgs([]string{"--developer-mode"}); err == nil {
		t.Fatal("headless accepted a developer-mode flag")
	}
}

func TestParseHeadlessArgsValues(t *testing.T) {
	opts, err := parseHeadlessArgs([]string{
		"--listen-port=12345",
		"--overrides", `{"mtu":9000,"nodelay":0,"acknodelay":false}`,
		"--watch-stdin",
		"--dns-filter-check=false",
	})
	if err != nil {
		t.Fatalf("parseHeadlessArgs: %v", err)
	}
	if opts.listenPort != 12345 || !opts.watchStdin || !opts.skipDNSFilter {
		t.Fatalf("opts = %+v", opts)
	}
	if opts.overrides.MTU == nil || *opts.overrides.MTU != 1500 {
		t.Errorf("mtu = %v, want clamped 1500", opts.overrides.MTU)
	}
	if opts.overrides.NoDelay == nil || *opts.overrides.NoDelay != 0 {
		t.Errorf("nodelay = %v, want explicit 0", opts.overrides.NoDelay)
	}
	if opts.overrides.AckNoDelay == nil || *opts.overrides.AckNoDelay {
		t.Errorf("acknodelay = %v, want explicit false", opts.overrides.AckNoDelay)
	}
}

func TestParseHeadlessArgsRejectsInvalid(t *testing.T) {
	longOverrides := `{"mtu":1350}` + strings.Repeat(" ", 4<<10)
	cases := []struct {
		name string
		args []string
	}{
		{"port 0", []string{"--listen-port", "0"}},
		{"port too high", []string{"--listen-port", "65536"}},
		{"port negative", []string{"--listen-port", "-1"}},
		{"port non-integer", []string{"--listen-port", "abc"}},
		{"port missing", []string{"--listen-port"}},
		{"unknown flag", []string{"--unknown"}},
		{"positional argument", []string{"positional"}},
		{"bool with separate value", []string{"--watch-stdin", "true"}},
		{"dns filter invalid bool", []string{"--dns-filter-check=maybe"}},
		{"overrides missing value", []string{"--overrides"}},
		{"overrides empty", []string{"--overrides", ""}},
		{"overrides array", []string{"--overrides", "[]"}},
		{"overrides null", []string{"--overrides", "null"}},
		{"overrides unknown key", []string{"--overrides", `{"unknown":1}`}},
		{"overrides wrong int type", []string{"--overrides", `{"mtu":"1350"}`}},
		{"overrides fraction", []string{"--overrides", `{"mtu":1350.5}`}},
		{"overrides null int", []string{"--overrides", `{"mtu":null}`}},
		{"overrides wrong bool type", []string{"--overrides", `{"acknodelay":1}`}},
		{"overrides trailing data", []string{"--overrides", `{"mtu":1350} trailing`}},
		{"overrides oversized", []string{"--overrides", longOverrides}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if opts, err := parseHeadlessArgs(tc.args); err == nil {
				t.Fatalf("accepted invalid args %q: %+v", tc.args, opts)
			}
		})
	}
}

func TestHeadlessRuntimeLogsStatsEveryInterval(t *testing.T) {
	var stderr lockedBuffer
	var defaultInterval time.Duration
	rt, _, _ := startHeadlessRuntimeOnFreePort(t, &stderr, func(rt *headlessRuntime) {
		defaultInterval = rt.statsInterval
		rt.dnsCheck = func(context.Context) security.DNSResult { return security.DNSResult{OK: true} }
		rt.statsInterval = 20 * time.Millisecond
	})
	if defaultInterval != 60*time.Second {
		t.Fatalf("default stats interval = %s, want 60s", defaultInterval)
	}
	testutil.WaitFor(t, "periodic stats", 2*time.Second, func() bool {
		return strings.Count(stderr.String(), "stats: proxy ") >= 2
	})
	out := stderr.String()
	for _, want := range []string{"proxy active=", "tunnel streams=", "kcp bytes_sent="} {
		if !strings.Contains(out, want) {
			t.Errorf("stats log missing %q: %s", want, out)
		}
	}
	rt.close()
	count := strings.Count(stderr.String(), "stats: proxy ")
	// close cancels the loop and joins statsWG; wait one interval to verify no
	// late stats line appears.
	time.Sleep(rt.statsInterval)
	if got := strings.Count(stderr.String(), "stats: proxy "); got != count {
		t.Errorf("stats kept logging after close: before=%d after=%d", count, got)
	}
}

func TestFormatHeadlessStatsIncludesAllCounters(t *testing.T) {
	p := proxy.Stats{Active: 1, Connected: 2, Total: 3, Status: 4, Login: 5}
	tr := gosttunnel.Stats{
		Generations:      6,
		Healthy:          7,
		Opening:          8,
		Tainted:          9,
		ActiveStreams:    10,
		TotalStreams:     11,
		TotalGenerations: 12,
		Taints:           13,
		DialAttempts:     14,
		DialFailures:     15,
		LastDialMs:       16.5,
		AvgDialMs:        17.25,
		UpBytes:          18,
		DownBytes:        19,
		KCP: gosttunnel.KCPStats{
			BytesSent:        20,
			BytesReceived:    21,
			InBytes:          22,
			OutBytes:         23,
			InPkts:           24,
			OutPkts:          25,
			InSegs:           26,
			OutSegs:          27,
			RetransSegs:      28,
			FastRetransSegs:  29,
			EarlyRetransSegs: 30,
			LostSegs:         31,
			RepeatSegs:       32,
			FECRecovered:     33,
			FECErrs:          34,
			CurrEstab:        35,
			ActiveOpens:      36,
			InErrs:           37,
			KCPInErrors:      38,
			InCsumErrors:     39,
		},
	}

	got := formatHeadlessStats(p, tr)
	for _, want := range []string{
		"proxy active=1 connected=2 total=3 status=4 login=5",
		"tunnel streams=10 total_streams=11 generations=6 healthy=7 opening=8 tainted=9",
		"total_generations=12 taints=13 dial_attempts=14 dial_failures=15",
		"last_dial_ms=16.50 avg_dial_ms=17.25 up_bytes=18 down_bytes=19",
		"kcp bytes_sent=20 bytes_received=21 in_bytes=22 out_bytes=23",
		"in_pkts=24 out_pkts=25 in_segs=26 out_segs=27 retrans_segs=28",
		"fast_retrans_segs=29 early_retrans_segs=30 lost_segs=31 repeat_segs=32",
		"fec_recovered=33 fec_errs=34 curr_estab=35 active_opens=36",
		"in_errs=37 kcp_in_errors=38 in_csum_errors=39",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("stats missing %q: %s", want, got)
		}
	}
}

func TestHeadlessInvalidFlagsFailBeforeBinding(t *testing.T) {
	var stderr lockedBuffer
	for attempt := 0; attempt < testutil.EphemeralPortAttempts; attempt++ {
		stderr.Reset()
		port := testutil.FreeLoopbackPort(t)
		code := runHeadless([]string{"--listen-port", strconv.Itoa(port), "--overrides", `{"bad":1}`}, strings.NewReader(""), &stderr)
		if code == 0 {
			t.Fatalf("invalid flags exit code = 0, stderr=%s", stderr.String())
		}
		if !strings.Contains(stderr.String(), "overrides") {
			t.Fatalf("stderr missing error: %s", stderr.String())
		}
		ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err == nil {
			ln.Close()
			return
		}
		if attempt == testutil.EphemeralPortAttempts-1 {
			t.Fatalf("invalid flags bound the listener after %d attempts: %v", testutil.EphemeralPortAttempts, err)
		}
	}
}

func TestHeadlessPortConflictExitsNonzero(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	var stderr lockedBuffer
	code := runHeadless([]string{"--listen-port", strconv.Itoa(port)}, strings.NewReader(""), &stderr)
	if code != 1 {
		t.Fatalf("port conflict exit code = %d, want 1; stderr=%s", code, stderr.String())
	}
	out := stderr.String()
	if !strings.Contains(strings.ToLower(out), "address already in use") &&
		!strings.Contains(strings.ToLower(out), "bind") {
		t.Errorf("stderr lacks bind error: %s", out)
	}
}

func TestHeadlessRuntimeStartsWithoutBlockingOnDNSWarning(t *testing.T) {
	var stderr lockedBuffer
	gate := make(chan struct{})
	var gateOnce sync.Once
	closeGate := func() { gateOnce.Do(func() { close(gate) }) }
	t.Cleanup(closeGate)
	rt, port, elapsed := startHeadlessRuntimeOnFreePort(t, &stderr, func(rt *headlessRuntime) {
		rt.dnsCheck = func(ctx context.Context) security.DNSResult {
			select {
			case <-gate:
				return security.DNSResult{OK: false, Detail: "lookup blocked by resolver"}
			case <-ctx.Done():
				return security.DNSResult{OK: true}
			}
		}
	})
	if elapsed > time.Second {
		t.Fatalf("start blocked on DNS diagnostic for %s", elapsed)
	}
	addr := "127.0.0.1:" + strconv.Itoa(port)
	testutil.WaitFor(t, "listener", 2*time.Second, func() bool {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			return true
		}
		return false
	})
	testutil.WaitFor(t, "listening log", 2*time.Second, func() bool {
		return strings.Contains(stderr.String(), "listening on")
	})

	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("dial active connection: %v", err)
	}
	closeGate()
	testutil.WaitFor(t, "DNS warning", 2*time.Second, func() bool {
		out := stderr.String()
		return strings.Contains(out, "DNS filter diagnostic") &&
			strings.Contains(out, "lookup blocked by resolver") &&
			strings.Contains(out, "127.0.0.1")
	})

	rt.close()
	rt.close() // idempotent

	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	var buf [1]byte
	if _, err := conn.Read(buf[:]); err == nil {
		t.Error("active connection was not closed on shutdown")
	}
	conn.Close()
	if conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond); err == nil {
		conn.Close()
		t.Error("listener still accepting after shutdown")
	}
	if _, err := net.Listen("tcp", addr); err != nil {
		t.Errorf("listener port not released: %v", err)
	}
}

func TestHeadlessRuntimeSkipsDNSDiagnosticWhenDisabled(t *testing.T) {
	var stderr lockedBuffer
	called := make(chan struct{}, 1)
	rt, _, _ := startHeadlessRuntimeOnFreePort(t, &stderr, func(rt *headlessRuntime) {
		rt.skipDNSFilter = true
		rt.dnsCheck = func(context.Context) security.DNSResult {
			called <- struct{}{}
			return security.DNSResult{OK: false, Detail: "should not run"}
		}
	})
	select {
	case <-called:
		t.Fatal("DNS diagnostic ran with --dns-filter-check=false")
	case <-time.After(100 * time.Millisecond):
	}
	if strings.Contains(stderr.String(), "DNS filter diagnostic") {
		t.Fatalf("skipped DNS diagnostic logged a warning: %s", stderr.String())
	}
	testutil.WaitFor(t, "listening log", 2*time.Second, func() bool {
		return strings.Contains(stderr.String(), "listening on")
	})
	rt.close()
}

func TestWatchStdinEOFAndReadError(t *testing.T) {
	called := make(chan struct{})
	watchStdin(context.Background(), strings.NewReader(""), func() { close(called) })
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("EOF did not request shutdown")
	}

	errCalled := make(chan struct{})
	watchStdin(context.Background(), errorReader{errors.New("stdin read failed")}, func() { close(errCalled) })
	select {
	case <-errCalled:
	case <-time.After(time.Second):
		t.Fatal("read error did not request shutdown")
	}
}

func TestWatchStdinWaitsForEOFAfterData(t *testing.T) {
	pr, pw := io.Pipe()
	called := make(chan struct{})
	done := make(chan struct{})
	go func() {
		watchStdin(context.Background(), pr, func() { close(called) })
		close(done)
	}()
	if _, err := pw.Write([]byte("ignored stdin data\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	select {
	case <-called:
		t.Fatal("data without EOF requested shutdown")
	case <-time.After(80 * time.Millisecond):
	}
	pw.Close()
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("EOF did not request shutdown")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watcher did not return after EOF")
	}
}

func TestWatchStdinContextCancellationDoesNotWaitForRead(t *testing.T) {
	reader := &blockingReader{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		watchStdin(ctx, reader, func() { t.Error("canceled watcher requested shutdown") })
		close(done)
	}()
	select {
	case <-reader.started:
	case <-time.After(time.Second):
		t.Fatal("reader did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("context cancellation waited for a blocked read")
	}
	if got := reader.calls.Load(); got != 1 {
		t.Errorf("reader calls = %d, want 1", got)
	}
	close(reader.release)
}

func TestRunHeadlessStdinEOFExitsZeroAndReleasesListener(t *testing.T) {
	var stderr lockedBuffer
	run := startRunHeadlessPipe(t, &stderr, func(port int) []string {
		return []string{
			"--listen-port", strconv.Itoa(port),
			"--overrides", `{"mtu":1400,"acknodelay":false}`,
			"--watch-stdin",
		}
	})
	addr := "127.0.0.1:" + strconv.Itoa(run.port)
	testutil.WaitFor(t, "listening log", 2*time.Second, func() bool {
		return strings.Contains(stderr.String(), "listening on")
	})
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("dial headless listener: %v", err)
	}

	_ = run.pw.Close()
	select {
	case code := <-run.codeCh:
		if code != 0 {
			t.Fatalf("stdin EOF exit code = %d, stderr=%s", code, stderr.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runHeadless did not stop on stdin EOF")
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	var buf [1]byte
	if _, err := conn.Read(buf[:]); err == nil {
		t.Error("active connection remained open after shutdown")
	}
	conn.Close()
	if ln, err := net.Listen("tcp", addr); err != nil {
		t.Errorf("listener was not released after stdin EOF: %v", err)
	} else {
		ln.Close()
	}
}

func TestRunHeadlessAlreadyClosedStdinExitsZero(t *testing.T) {
	var stderr lockedBuffer
	var port, code int
	for attempt := 0; attempt < testutil.EphemeralPortAttempts; attempt++ {
		stderr.Reset()
		port = testutil.FreeLoopbackPort(t)
		code = runHeadless([]string{
			"--listen-port", strconv.Itoa(port),
			"--watch-stdin",
		}, strings.NewReader(""), &stderr)
		if code == 0 && strings.Contains(stderr.String(), "listening on") {
			break
		}
		if attempt == testutil.EphemeralPortAttempts-1 {
			t.Fatalf("already-closed stdin failed after %d attempts: exit code = %d, stderr=%s", testutil.EphemeralPortAttempts, code, stderr.String())
		}
	}
	if ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port)); err != nil {
		t.Errorf("listener was not released: %v", err)
	} else {
		ln.Close()
	}
}

func TestRunHeadlessSIGTERMExitsZeroAndReleasesListener(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SIGTERM is not supported on Windows")
	}
	var lastErr error
	for attempt := 0; attempt < testutil.EphemeralPortAttempts; attempt++ {
		port := testutil.FreeLoopbackPort(t)
		ready, err := tryHeadlessSIGTERMHelper(t, port)
		if !ready {
			lastErr = err
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		addr := "127.0.0.1:" + strconv.Itoa(port)
		if ln, err := net.Listen("tcp", addr); err != nil {
			t.Errorf("listener was not released after SIGTERM: %v", err)
		} else {
			ln.Close()
		}
		return
	}
	t.Fatalf("SIGTERM helper failed to start after %d attempts: %v", testutil.EphemeralPortAttempts, lastErr)
}

func tryHeadlessSIGTERMHelper(t *testing.T, port int) (ready bool, err error) {
	t.Helper()
	addr := "127.0.0.1:" + strconv.Itoa(port)
	cmd := exec.Command(os.Args[0], "-test.run=TestHeadlessProcessHelper")
	cmd.Env = append(os.Environ(),
		"MC_GOST_HEADLESS_HELPER=1",
		"MC_GOST_HEADLESS_PORT="+strconv.Itoa(port))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	defer stdin.Close()
	var output lockedBuffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	deadline := time.Now().Add(3 * time.Second)
	for {
		select {
		case waitErr := <-done:
			return false, fmt.Errorf("helper exited before listening: %v; output=%s", waitErr, output.String())
		default:
		}
		conn, dialErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dialErr == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			_ = waitHelperExit(t, done, "after listen timeout")
			return true, fmt.Errorf("helper did not listen: %s", output.String())
		}
		time.Sleep(5 * time.Millisecond)
	}

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		_ = cmd.Process.Kill()
		_ = waitHelperExit(t, done, "after signal failure")
		return true, fmt.Errorf("signal helper: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			return true, fmt.Errorf("SIGTERM exit: %v; output=%s", err, output.String())
		}
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
		_ = waitHelperExit(t, done, "after SIGTERM timeout")
		return true, fmt.Errorf("helper did not exit on SIGTERM; output=%s", output.String())
	}
	return true, nil
}

func TestHeadlessProcessHelper(t *testing.T) {
	if os.Getenv("MC_GOST_HEADLESS_HELPER") != "1" {
		return
	}
	port, err := strconv.Atoi(os.Getenv("MC_GOST_HEADLESS_PORT"))
	if err != nil {
		os.Exit(3)
	}
	code := runHeadless([]string{"--listen-port", strconv.Itoa(port), "--watch-stdin"}, os.Stdin, os.Stderr)
	os.Exit(code)
}

func TestRunHeadlessCreatesNoDesktopFiles(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	var stderr lockedBuffer
	var code int
	for attempt := 0; attempt < testutil.EphemeralPortAttempts; attempt++ {
		stderr.Reset()
		port := testutil.FreeLoopbackPort(t)
		code = runHeadless([]string{
			"--listen-port", strconv.Itoa(port),
			"--watch-stdin",
		}, strings.NewReader(""), &stderr)
		if code == 0 {
			break
		}
		if attempt == testutil.EphemeralPortAttempts-1 {
			t.Fatalf("headless exit code = %d after %d attempts, stderr=%s", code, testutil.EphemeralPortAttempts, stderr.String())
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read temp dir: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("headless created files in user dirs: %v", entries)
	}
}

type errorReader struct{ err error }

func (r errorReader) Read([]byte) (int, error) { return 0, r.err }

type blockingReader struct {
	once    sync.Once
	started chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func (r *blockingReader) Read([]byte) (int, error) {
	r.calls.Add(1)
	r.once.Do(func() { close(r.started) })
	<-r.release
	return 0, io.EOF
}
