package app

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mc-gost/internal/config"
	"mc-gost/internal/security"
	"mc-gost/internal/settings"
	"mc-gost/internal/testutil"
)

func intp(v int) *int    { return &v }
func boolp(v bool) *bool { return &v }

func testPaths(t *testing.T) (settingsPath, logPath, dir string) {
	t.Helper()
	dir = t.TempDir()
	return filepath.Join(dir, "settings.json"), filepath.Join(dir, "mc-gost.log"), dir
}

func newTestApp(t *testing.T, settingsPath, logPath string) *App {
	t.Helper()
	a, err := New(Options{
		SettingsPath:      settingsPath,
		LogPath:           logPath,
		Version:           "test",
		SkipDNSDiagnostic: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(a.Shutdown)
	return a
}

// startTestAppOnFreePort seeds a free loopback port, starts the app, and
// retries the release/bind race a bounded number of times before failing.
func startTestAppOnFreePort(t *testing.T, settingsPath, logPath string, opts Options) (*App, int) {
	t.Helper()
	return startTestAppWithSeed(t, settingsPath, logPath, settings.Default(), opts)
}

func startTestAppWithSeed(
	t *testing.T, settingsPath, logPath string, seed settings.Settings, opts Options,
) (*App, int) {
	t.Helper()
	var a *App
	port := testutil.RetryFreeLoopbackPort(t, "app start failed", testutil.EphemeralPortAttempts, func(port int) error {
		if port == settings.DefaultListenPort {
			return errors.New("ephemeral port is the default listen port")
		}
		seed.ListenPort = port
		if err := seed.Save(settingsPath); err != nil {
			t.Fatalf("seed settings: %v", err)
		}
		opts.SettingsPath = settingsPath
		opts.LogPath = logPath
		opts.Version = "test"
		candidate, err := New(opts)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if err := candidate.Start(); err != nil {
			candidate.Shutdown()
			return err
		}
		a = candidate
		return nil
	})
	t.Cleanup(a.Shutdown)
	return a, port
}

// retryAppCall runs fn a bounded number of times and fails the test if every
// attempt returns an error. It is used for calls that bind an ephemeral port.
func retryAppCall(t *testing.T, what string, fn func() error) error {
	t.Helper()
	var lastErr error
	for attempt := 0; attempt < testutil.EphemeralPortAttempts; attempt++ {
		if err := fn(); err != nil {
			lastErr = err
			continue
		}
		return nil
	}
	t.Fatalf("%s failed after %d attempts: %v", what, testutil.EphemeralPortAttempts, lastErr)
	return lastErr
}

func setListenPortWithRetry(t *testing.T, a *App, oldPort int) int {
	t.Helper()
	return testutil.RetryFreeLoopbackPort(t, "SetListenPort failed", testutil.EphemeralPortAttempts, func(port int) error {
		if port == oldPort {
			return errors.New("ephemeral port equals the current listen port")
		}
		return a.SetListenPort(port)
	})
}

func TestNewDefaults(t *testing.T) {
	settingsPath, logPath, dir := testPaths(t)
	a := newTestApp(t, settingsPath, logPath)

	if got := a.GetSettings(); !reflect.DeepEqual(got, settings.Default()) {
		t.Errorf("settings = %+v, want defaults %+v", got, settings.Default())
	}
	st := a.Status()
	if st.State != "Starting" {
		t.Errorf("state = %q, want Starting before Start", st.State)
	}
	if st.ListenPort != settings.DefaultListenPort {
		t.Errorf("listen port = %d", st.ListenPort)
	}
	if st.Version != "test" {
		t.Errorf("version = %q", st.Version)
	}
	if st.Notice != "" {
		t.Errorf("notice = %q", st.Notice)
	}
	if got := a.LogPath(); got != logPath {
		t.Errorf("log path = %q, want %q", got, logPath)
	}
	if got := a.OpenLogDir(); got != dir {
		t.Errorf("log dir = %q, want %q", got, dir)
	}
	if _, err := os.Stat(logPath); err != nil {
		t.Errorf("log file not created: %v", err)
	}
}

func TestStatsInitial(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	a := newTestApp(t, settingsPath, logPath)

	st := a.Stats()
	if st.Proxy.Active != 0 || st.Proxy.Connected != 0 || st.Proxy.Total != 0 ||
		st.Proxy.Status != 0 || st.Proxy.Login != 0 {
		t.Errorf("initial proxy stats = %+v, want zero", st.Proxy)
	}
	if st.Tunnel.Generations != 0 || st.Tunnel.ActiveStreams != 0 ||
		st.Tunnel.TotalStreams != 0 || st.Tunnel.DialAttempts != 0 ||
		len(st.Tunnel.Sessions) != 0 {
		t.Errorf("initial tunnel stats = %+v, want zero", st.Tunnel)
	}
}

func TestSaveSettingsRoundTrip(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	port := testutil.FreeLoopbackPort(t)
	seed := settings.Default()
	seed.ListenPort = port
	if err := seed.Save(settingsPath); err != nil {
		t.Fatalf("seed settings: %v", err)
	}
	a := newTestApp(t, settingsPath, logPath)

	in := a.GetSettings()
	in.Overrides = config.Overrides{
		MTU:        intp(1400),
		SndWnd:     intp(512),
		RcvWnd:     intp(768),
		NoDelay:    intp(1),
		Interval:   intp(20),
		Resend:     intp(1),
		NC:         intp(0),
		AckNoDelay: boolp(true),
		DSCP:       intp(46),
	}
	in.StartMinimized = true
	in.LastHost = "MC.Example.COM."
	if err := a.SaveSettings(in); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	want := in
	want.LastHost = "mc.example.com"
	if got := a.GetSettings(); !reflect.DeepEqual(got, want) {
		t.Errorf("in-memory settings = %+v, want %+v", got, want)
	}
	loaded, err := settings.Load(settingsPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !reflect.DeepEqual(loaded, want) {
		t.Errorf("persisted settings = %+v, want %+v", loaded, want)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(settingsPath)
		if err != nil {
			t.Fatalf("Stat: %v", err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Errorf("settings mode = %o, want 600", got)
		}
	}
}

func TestSaveSettingsRejectsOutOfRangePort(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	a := newTestApp(t, settingsPath, logPath)

	for _, port := range []int{-1, 0, 65536} {
		in := a.GetSettings()
		in.ListenPort = port
		if err := a.SaveSettings(in); err == nil {
			t.Errorf("SaveSettings accepted port %d", port)
		}
	}
	if got := a.GetSettings().ListenPort; got != settings.DefaultListenPort {
		t.Errorf("listen port changed to %d after rejected saves", got)
	}
	if _, err := os.Stat(settingsPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("settings file written after rejected saves: %v", err)
	}
}

func TestSaveSettingsClampsOverrides(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	a := newTestApp(t, settingsPath, logPath)

	in := a.GetSettings()
	in.Overrides = config.Overrides{
		MTU:      intp(9000),
		SndWnd:   intp(1),
		RcvWnd:   intp(9999),
		NoDelay:  intp(7),
		Interval: intp(1),
		Resend:   intp(9),
		NC:       intp(4),
		DSCP:     intp(99),
	}
	if err := a.SaveSettings(in); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	got := a.GetSettings().Overrides
	checks := []struct {
		name string
		got  *int
		want int
	}{
		{"mtu", got.MTU, 1500},
		{"sndwnd", got.SndWnd, 64},
		{"rcvwnd", got.RcvWnd, 2048},
		{"nodelay", got.NoDelay, 1},
		{"interval", got.Interval, 10},
		{"resend", got.Resend, 2},
		{"nc", got.NC, 1},
		{"dscp", got.DSCP, 63},
	}
	for _, c := range checks {
		if c.got == nil {
			t.Errorf("%s is nil", c.name)
			continue
		}
		if *c.got != c.want {
			t.Errorf("%s = %d, want %d", c.name, *c.got, c.want)
		}
	}
	if got.AckNoDelay != nil {
		t.Errorf("acknodelay = %v, want nil", *got.AckNoDelay)
	}

	loaded, err := settings.Load(settingsPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Overrides.MTU == nil || *loaded.Overrides.MTU != 1500 {
		t.Errorf("persisted mtu = %v", loaded.Overrides.MTU)
	}
}

func TestSaveSettingsRejectsInvalidLastHost(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	a := newTestApp(t, settingsPath, logPath)

	for _, host := range []string{"bad host", "127.0.0.1", "localhost"} {
		in := a.GetSettings()
		in.LastHost = host
		if err := a.SaveSettings(in); err == nil {
			t.Errorf("SaveSettings accepted last host %q", host)
		}
	}
	if got := a.GetSettings().LastHost; got != "" {
		t.Errorf("last host changed to %q after rejected saves", got)
	}
}

func TestGetSettingsReturnsCopy(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	a := newTestApp(t, settingsPath, logPath)

	in := a.GetSettings()
	in.Overrides = config.Overrides{MTU: intp(1400), AckNoDelay: boolp(true)}
	if err := a.SaveSettings(in); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	got := a.GetSettings()
	got.ListenPort = 1
	got.LastHost = "evil.example.com"
	got.StartMinimized = true
	*got.Overrides.MTU = 900
	*got.Overrides.AckNoDelay = false
	// The saved input must not stay aliased to the app's stored settings.
	*in.Overrides.MTU = 1200
	*in.Overrides.AckNoDelay = false

	again := a.GetSettings()
	if again.ListenPort != settings.DefaultListenPort {
		t.Errorf("listen port = %d", again.ListenPort)
	}
	if again.LastHost != "" {
		t.Errorf("last host = %q", again.LastHost)
	}
	if again.StartMinimized {
		t.Error("start minimized changed through the returned copy")
	}
	if again.Overrides.MTU == nil || *again.Overrides.MTU != 1400 {
		t.Errorf("mtu = %v, want 1400", again.Overrides.MTU)
	}
	if again.Overrides.AckNoDelay == nil || !*again.Overrides.AckNoDelay {
		t.Errorf("acknodelay = %v, want true", again.Overrides.AckNoDelay)
	}
}

func TestDismissDNSWarningPersists(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	a := newTestApp(t, settingsPath, logPath)

	if a.Status().DNSWarningDismissed {
		t.Fatal("warning dismissed before DismissDNSWarning")
	}
	if err := a.DismissDNSWarning(); err != nil {
		t.Fatalf("DismissDNSWarning: %v", err)
	}
	if !a.GetSettings().DNSWarningDismissed {
		t.Error("dismissal not reflected in settings")
	}
	loaded, err := settings.Load(settingsPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !loaded.DNSWarningDismissed {
		t.Error("dismissal not persisted")
	}
	st := a.Status()
	if !st.DNSWarningDismissed {
		t.Error("status does not report the dismissal")
	}
	if st.DNSWarning != "" {
		t.Errorf("warning banner = %q after dismissal", st.DNSWarning)
	}
}

func TestStartupDNSWarningBannerAndDismissal(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	gate := make(chan struct{})
	var gateOnce sync.Once
	closeGate := func() { gateOnce.Do(func() { close(gate) }) }
	t.Cleanup(closeGate)
	lookupStarted := make(chan struct{})
	var lookupStartedOnce sync.Once
	lookup := func(ctx context.Context, _ string) ([]netip.Addr, error) {
		lookupStartedOnce.Do(func() { close(lookupStarted) })
		select {
		case <-gate:
			return nil, errors.New("lookup blocked by resolver")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	a, port := startTestAppOnFreePort(t, settingsPath, logPath, Options{DNSLookup: lookup})
	select {
	case <-lookupStarted:
	case <-time.After(time.Second):
		t.Fatal("DNS diagnostic did not start its lookup")
	}
	st := a.Status()
	if st.DNSWarning != "" || st.DNSWarningDismissed {
		t.Fatalf("initial DNS warning state = %q dismissed=%v", st.DNSWarning, st.DNSWarningDismissed)
	}
	if st.State != "Waiting" || st.Listening == "" || st.ListenPort != port {
		t.Fatalf("status after start = %+v, want Waiting on port %d", st, port)
	}
	addr := st.Listening
	if _, gotPort, err := net.SplitHostPort(addr); err != nil || gotPort != strconv.Itoa(port) {
		t.Fatalf("listening address %q (port %d): %v", addr, port, err)
	}

	// Assert the blocked state in a small explicit window after lookup starts,
	// then release promptly so the test does not race the 2s diagnostic timeout.
	select {
	case <-a.dnsDone:
		t.Fatal("DNS diagnostic completed while its lookup was blocked")
	case <-time.After(20 * time.Millisecond):
	}
	// The lookup is still blocked, so the listener must already accept.
	beforeWake, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("dial listener while DNS lookup blocked: %v", err)
	}
	defer beforeWake.Close()

	closeGate()
	select {
	case <-a.dnsDone:
	case <-time.After(2 * time.Second):
		t.Fatal("DNS diagnostic did not finish")
	}
	st = a.Status()
	if st.DNSWarning != security.DNSFilterBanner {
		t.Fatalf("DNSWarning = %q, want banner", st.DNSWarning)
	}
	if st.DNSWarningDismissed {
		t.Fatal("DNS warning reported dismissed before DismissDNSWarning")
	}
	testutil.WaitFor(t, "listener connection", time.Second, func() bool {
		return a.Status().Active == 1
	})
	st = a.Status()
	if st.State != "Connecting" || st.Listening != addr || st.ListenPort != port || st.Active != 1 {
		t.Fatalf("status changed by DNS warning: %+v", st)
	}
	var sawLog bool
	for _, entry := range a.Logs(0) {
		if !strings.Contains(entry.Message, "DNS filter diagnostic") {
			continue
		}
		if strings.Contains(entry.Message, "lookup blocked by resolver") ||
			strings.Contains(entry.Message, "deadline exceeded") {
			sawLog = true
			break
		}
	}
	if !sawLog {
		t.Fatalf("logs missing DNS diagnostic warning: %v", logMessages(a))
	}

	beforeDismiss := a.Status()
	if err := a.DismissDNSWarning(); err != nil {
		t.Fatalf("DismissDNSWarning: %v", err)
	}
	afterDismiss := a.Status()
	if afterDismiss.DNSWarning != "" {
		t.Fatalf("DNSWarning = %q after dismissal", afterDismiss.DNSWarning)
	}
	if !afterDismiss.DNSWarningDismissed {
		t.Fatal("status does not report dismissal")
	}
	if afterDismiss.State != beforeDismiss.State ||
		afterDismiss.Listening != beforeDismiss.Listening ||
		afterDismiss.ListenPort != beforeDismiss.ListenPort {
		t.Fatalf("dismissal altered listener/state: before=%+v after=%+v", beforeDismiss, afterDismiss)
	}
	if _, err := beforeWake.Write([]byte("still-open")); err != nil {
		t.Fatalf("existing connection failed after dismissal: %v", err)
	}
	afterDismissConn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("listener stopped accepting after dismissal: %v", err)
	}
	afterDismissConn.Close()
	loaded, err := settings.Load(settingsPath)
	if err != nil {
		t.Fatalf("Load settings: %v", err)
	}
	if !loaded.DNSWarningDismissed {
		t.Fatal("dismissal was not persisted")
	}
}

func TestStartupDNSHealthyLookupProducesNoWarning(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	loopback := netip.MustParseAddr("127.0.0.1")
	lookup := func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{loopback}, nil
	}
	a, _ := startTestAppOnFreePort(t, settingsPath, logPath, Options{DNSLookup: lookup})
	select {
	case <-a.dnsDone:
	case <-time.After(2 * time.Second):
		t.Fatal("DNS diagnostic did not finish")
	}
	if st := a.Status(); st.DNSWarning != "" || st.DNSWarningDismissed {
		t.Fatalf("healthy DNS lookup produced warning %q dismissed=%v", st.DNSWarning, st.DNSWarningDismissed)
	}
	for _, entry := range a.Logs(0) {
		if strings.Contains(entry.Message, "DNS filter diagnostic") {
			t.Fatalf("healthy lookup logged a DNS warning: %q", entry.Message)
		}
	}
}

func TestStartupDNSCheckOptOutSkipsLookup(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	var lookups int
	var mu sync.Mutex
	lookup := func(context.Context, string) ([]netip.Addr, error) {
		mu.Lock()
		lookups++
		mu.Unlock()
		return nil, errors.New("must not run")
	}
	seed := settings.Default()
	seed.DNSFilterCheck = false
	a, _ := startTestAppWithSeed(t, settingsPath, logPath, seed, Options{DNSLookup: lookup})
	select {
	case <-a.dnsDone:
	case <-time.After(time.Second):
		t.Fatal("disabled DNS diagnostic did not complete")
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	got := lookups
	mu.Unlock()
	if got != 0 {
		t.Fatalf("DNS diagnostic performed %d lookup(s) while opted out", got)
	}
	if st := a.Status(); st.DNSWarning != "" || st.DNSWarningDismissed {
		t.Fatalf("opted-out DNS diagnostic produced warning %q dismissed=%v", st.DNSWarning, st.DNSWarningDismissed)
	}
	for _, entry := range a.Logs(0) {
		if strings.Contains(entry.Message, "DNS filter diagnostic") {
			t.Fatalf("opted-out DNS diagnostic logged a warning: %q", entry.Message)
		}
	}
}

func TestDisablingDNSCheckClearsCurrentWarning(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	lookup := func(context.Context, string) ([]netip.Addr, error) {
		return nil, errors.New("lookup blocked by resolver")
	}
	a, _ := startTestAppOnFreePort(t, settingsPath, logPath, Options{DNSLookup: lookup})
	select {
	case <-a.dnsDone:
	case <-time.After(2 * time.Second):
		t.Fatal("DNS diagnostic did not finish")
	}
	if st := a.Status(); st.DNSWarning != security.DNSFilterBanner {
		t.Fatalf("DNSWarning = %q, want banner", st.DNSWarning)
	}
	in := a.GetSettings()
	in.DNSFilterCheck = false
	if err := a.SaveSettings(in); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	if st := a.Status(); st.DNSWarning != "" {
		t.Fatalf("DNSWarning = %q after disabling check", st.DNSWarning)
	}
	loaded, err := settings.Load(settingsPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.DNSFilterCheck {
		t.Fatal("DNSFilterCheck=false was not persisted")
	}
}

func TestLogsAndClearLogs(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	a := newTestApp(t, settingsPath, logPath)

	if entries := a.Logs(0); len(entries) != 0 {
		t.Errorf("new app has %d log entries", len(entries))
	}
	if err := a.SaveSettings(a.GetSettings()); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	entries := a.Logs(0)
	if len(entries) == 0 {
		t.Fatal("SaveSettings wrote no log entry")
	}
	last := entries[len(entries)-1]
	if last.Message != "settings saved" {
		t.Errorf("last log message = %q", last.Message)
	}
	if last.ID == 0 {
		t.Error("log entry has no ID")
	}
	if newer := a.Logs(last.ID); len(newer) != 0 {
		t.Errorf("Logs(%d) = %d entries, want none", last.ID, len(newer))
	}

	a.ClearLogs()
	if entries := a.Logs(0); len(entries) != 0 {
		t.Errorf("ClearLogs left %d entries", len(entries))
	}
}

func TestShutdownIsIdempotent(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	a := newTestApp(t, settingsPath, logPath)

	a.Shutdown()
	a.Shutdown()
	if err := a.Start(); err == nil {
		t.Error("Start succeeded after Shutdown")
	}
}

func TestStartBindFailureLeavesErrorStatus(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve listen port: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	seed := settings.Default()
	seed.ListenPort = port
	if err := seed.Save(settingsPath); err != nil {
		t.Fatalf("seed settings: %v", err)
	}
	a, err := New(Options{
		SettingsPath:      settingsPath,
		LogPath:           logPath,
		Version:           "test",
		SkipDNSDiagnostic: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(a.Shutdown)
	if err := a.Start(); err == nil {
		t.Fatal("Start succeeded on an occupied port")
	}
	st := a.Status()
	if st.State != "Error" {
		t.Errorf("state = %q, want Error", st.State)
	}
	if st.LastError == "" {
		t.Error("LastError is empty after failed bind")
	}
}

func TestStartPauseResumeRebindShutdown(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	a, port := startTestAppOnFreePort(t, settingsPath, logPath, Options{SkipDNSDiagnostic: true})
	assertWaiting := func(wantPort int) {
		t.Helper()
		st := a.Status()
		if st.State != "Waiting" {
			t.Errorf("state = %q, want Waiting", st.State)
		}
		if st.Listening == "" {
			t.Fatal("listening address is empty")
		}
		_, gotPort, err := net.SplitHostPort(st.Listening)
		if err != nil {
			t.Fatalf("listening address %q: %v", st.Listening, err)
		}
		if gotPort != strconv.Itoa(wantPort) {
			t.Errorf("listening port = %s, want %d", gotPort, wantPort)
		}
		if st.ListenPort != wantPort {
			t.Errorf("status listen port = %d, want %d", st.ListenPort, wantPort)
		}
	}
	assertWaiting(port)

	a.Pause()
	st := a.Status()
	if st.State != "Paused" {
		t.Errorf("state after Pause = %q", st.State)
	}
	if st.Listening != "" {
		t.Errorf("listening address after Pause = %q, want empty", st.Listening)
	}

	if err := retryAppCall(t, "Resume", a.Resume); err != nil {
		t.Fatal(err)
	}
	assertWaiting(port)

	newPort := setListenPortWithRetry(t, a, port)
	assertWaiting(newPort)
	if got := a.GetSettings().ListenPort; got != newPort {
		t.Errorf("persisted listen port = %d, want %d", got, newPort)
	}

	a.Shutdown()
	st = a.Status()
	if st.State != "Stopped" {
		t.Errorf("state after Shutdown = %q", st.State)
	}
	if st.Listening != "" {
		t.Errorf("listening address after Shutdown = %q, want empty", st.Listening)
	}
	loaded, err := settings.Load(settingsPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.ListenPort != newPort {
		t.Errorf("persisted listen port after Shutdown = %d, want %d", loaded.ListenPort, newPort)
	}
}
