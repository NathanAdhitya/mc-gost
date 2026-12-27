// Package app owns the headless application lifecycle: settings, logging,
// discovery, the tunnel manager, and the local proxy.
package app

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"mc-gost/internal/config"
	"mc-gost/internal/discovery"
	"mc-gost/internal/gosttunnel"
	"mc-gost/internal/logging"
	"mc-gost/internal/proxy"
	"mc-gost/internal/security"
	"mc-gost/internal/settings"
)

// Options configures the app. Empty paths use per-user defaults.
type Options struct {
	SettingsPath string
	LogPath      string
	Version      string
	// SkipDNSDiagnostic disables the startup DNS-filter lookup. It exists for
	// tests; production leaves it false.
	SkipDNSDiagnostic bool
}

// Status is the combined UI status.
type Status struct {
	State               string `json:"state"`
	Listening           string `json:"listening"`
	LastHost            string `json:"lastHost"`
	Tunnel              string `json:"tunnel"`
	Crypt               string `json:"crypt"`
	Mode                string `json:"mode"`
	MTU                 int    `json:"mtu"`
	Key                 string `json:"key"`
	Active              int    `json:"active"`
	LastError           string `json:"lastError"`
	ListenPort          int    `json:"listenPort"`
	DNSWarning          string `json:"dnsWarning"`
	DNSWarningDismissed bool   `json:"dnsWarningDismissed"`
	Notice              string `json:"notice"`
	Version             string `json:"version"`
	DeveloperMode       bool   `json:"developerMode"`
}

// Stats is the combined local statistics snapshot for the UI. It is collected
// in-process only; nothing is exported or sent over the network.
type Stats struct {
	Proxy  proxy.Stats      `json:"proxy"`
	Tunnel gosttunnel.Stats `json:"tunnel"`
}

// App is the headless application core.
type App struct {
	mu           sync.Mutex
	saveMu       sync.Mutex
	opts         Options
	settingsPath string
	settings     settings.Settings
	ring         *logging.Ring
	log          *logging.Logger
	discovery    *discovery.Discoverer
	tunnels      *gosttunnel.Manager
	proxy        *proxy.Server
	policy       *security.Policy

	dnsWarning string
	notice     string
	startErr   error
	started    bool
	stopOnce   sync.Once
}

// New loads settings and constructs the core.
func New(opts Options) (*App, error) {
	a := &App{opts: opts, ring: logging.NewRing(2000)}
	path := opts.SettingsPath
	if path == "" {
		p, err := settings.Path()
		if err != nil {
			return nil, err
		}
		path = p
	}
	a.settingsPath = path

	logPath := opts.LogPath
	if logPath == "" {
		logPath = filepath.Join(filepath.Dir(path), "mc-gost.log")
	}
	file, err := logging.NewFile(logPath, 5<<20, 3)
	if err != nil {
		a.notice = fmt.Sprintf("log file disabled: %v", err)
	}
	a.log = logging.New(a.ring, file)

	loaded, loadErr := settings.Load(path)
	if loadErr != nil {
		a.notice = fmt.Sprintf("settings reset: %v", loadErr)
	}
	loaded.Overrides = cloneOverrides(loaded.Overrides)
	a.settings = loaded

	a.policy = security.NewPolicy(func(format string, args ...any) {
		a.log.Warnf(format, args...)
	})
	a.discovery = discovery.New(discovery.Options{Policy: a.policy})
	a.discovery.SetOverrides(loaded.Overrides)
	a.tunnels = gosttunnel.New(gosttunnel.Options{Logger: a.log, Policy: a.policy})
	a.proxy = proxy.New(proxy.Options{
		ListenAddr: netJoin(a.settings.ListenPort),
		Logger:     a.log,
		Discovery:  a.discovery,
		Tunnels:    a.tunnels,
		OnHost:     a.rememberHost,
	})
	return a, nil
}

func netJoin(port int) string { return fmt.Sprintf("127.0.0.1:%d", port) }

// cloneOverrides clamps overrides and returns independent pointer fields.
func cloneOverrides(ov config.Overrides) config.Overrides {
	return config.ClampOverrides(ov)
}

func overridesEqual(a, b config.Overrides) bool {
	eqInt := func(x, y *int) bool {
		if x == nil || y == nil {
			return x == nil && y == nil
		}
		return *x == *y
	}
	eqBool := func(x, y *bool) bool {
		if x == nil || y == nil {
			return x == nil && y == nil
		}
		return *x == *y
	}
	return eqInt(a.MTU, b.MTU) && eqInt(a.SndWnd, b.SndWnd) && eqInt(a.RcvWnd, b.RcvWnd) &&
		eqInt(a.NoDelay, b.NoDelay) && eqInt(a.Interval, b.Interval) && eqInt(a.Resend, b.Resend) &&
		eqInt(a.NC, b.NC) && eqInt(a.DSCP, b.DSCP) && eqBool(a.AckNoDelay, b.AckNoDelay)
}

// Start binds the listener and launches the startup diagnostic. A bind error
// is returned but the app stays usable so the UI can offer a port change.
func (a *App) Start() error {
	a.mu.Lock()
	if a.started {
		a.mu.Unlock()
		return nil
	}
	a.started = true
	a.mu.Unlock()

	err := a.proxy.Start()
	if err != nil {
		a.mu.Lock()
		a.startErr = err
		a.mu.Unlock()
	}
	if !a.opts.SkipDNSDiagnostic {
		go a.checkDNS()
	}
	a.mu.Lock()
	last := a.settings.LastHost
	a.mu.Unlock()
	if last != "" {
		go a.prefetch(last)
	}
	return err
}

func (a *App) checkDNS() {
	res := security.CheckDNSFilter(context.Background(), nil)
	a.mu.Lock()
	defer a.mu.Unlock()
	if res.OK {
		return
	}
	a.dnsWarning = security.DNSFilterBanner
	a.log.Warnf("DNS filter diagnostic: %s", res.Detail)
}

func (a *App) prefetch(host string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cfg, err := a.discovery.Get(ctx, host, "")
	if err != nil {
		a.log.Debugf("prefetch %s: %v", host, err)
		return
	}
	a.log.Infof("prefetched config for %s: %s", host, cfg)
}

// rememberHost persists the last hostname that reached a real tunnel. It is
// called from connection handlers, so it only writes when the value changes.
func (a *App) rememberHost(host string) {
	a.mu.Lock()
	if a.settings.LastHost == host {
		a.mu.Unlock()
		return
	}
	s := a.settings
	s.LastHost = host
	a.settings = s
	a.mu.Unlock()
	if err := a.persist(s); err != nil {
		a.log.Warnf("save last host: %v", err)
	}
}

func (a *App) persist(s settings.Settings) error {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	return s.Save(a.settingsPath)
}

// Shutdown closes the listener, tunnels, and log file.
func (a *App) Shutdown() {
	a.stopOnce.Do(func() {
		a.proxy.Close()
		a.tunnels.Close()
		a.log.Close()
	})
}

// Status returns the current UI status.
func (a *App) Status() Status {
	snap := a.proxy.Snapshot()
	a.mu.Lock()
	defer a.mu.Unlock()
	st := Status{
		State:               snap.State,
		Listening:           snap.Listening,
		LastHost:            snap.LastHost,
		Tunnel:              snap.Tunnel,
		Crypt:               snap.Crypt,
		Mode:                snap.Mode,
		MTU:                 snap.MTU,
		Key:                 snap.Key,
		Active:              snap.Active,
		LastError:           snap.LastError,
		ListenPort:          a.settings.ListenPort,
		DNSWarning:          a.dnsWarning,
		DNSWarningDismissed: a.settings.DNSWarningDismissed,
		Notice:              a.notice,
		Version:             a.opts.Version,
		DeveloperMode:       a.policy.DeveloperMode(),
	}
	if a.startErr != nil && st.State == "Starting" {
		st.State = "Error"
		st.LastError = a.startErr.Error()
	}
	if st.DNSWarningDismissed {
		st.DNSWarning = ""
	}
	if !a.settings.DNSWarningDismissed && a.dnsWarning == "" {
		st.DNSWarning = ""
	}
	return st
}

// Stats returns the current local connection and tunnel statistics.
func (a *App) Stats() Stats {
	return Stats{
		Proxy:  a.proxy.Stats(),
		Tunnel: a.tunnels.Stats(),
	}
}

// Logs returns entries newer than id.
func (a *App) Logs(id int64) []logging.Entry { return a.ring.Since(id) }

// ClearLogs empties the in-memory log ring.
func (a *App) ClearLogs() { a.ring.Clear() }

// GetSettings returns a copy of the persisted settings. Each Overrides pointer
// is detached, so callers cannot mutate the app's copy in place.
func (a *App) GetSettings() settings.Settings {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.settings
	s.Overrides = cloneOverrides(s.Overrides)
	return s
}

// SaveSettings validates and persists settings, applying changes to the proxy.
func (a *App) SaveSettings(in settings.Settings) error {
	if in.ListenPort < 1 || in.ListenPort > 65535 {
		return fmt.Errorf("listen port must be 1-65535")
	}
	in.Overrides = cloneOverrides(in.Overrides)
	if in.LastHost != "" {
		host, err := security.NormalizeDomain(in.LastHost)
		if err != nil {
			return fmt.Errorf("last host: %w", err)
		}
		in.LastHost = host
	}

	a.mu.Lock()
	old := a.settings
	if in.LastHost == "" {
		in.LastHost = old.LastHost
	}
	a.mu.Unlock()
	if in.ListenPort != old.ListenPort {
		if err := a.proxy.Rebind(netJoin(in.ListenPort)); err != nil {
			// Best effort: restore the previous listener so the app is not
			// left unbound after a rejected port change.
			_ = a.proxy.Rebind(netJoin(old.ListenPort))
			return err
		}
		a.mu.Lock()
		a.startErr = nil
		a.mu.Unlock()
	}
	a.mu.Lock()
	a.settings = in
	a.mu.Unlock()
	if !overridesEqual(in.Overrides, old.Overrides) {
		a.discovery.SetOverrides(in.Overrides)
		a.tunnels.Clear()
	}
	if err := a.persist(in); err != nil {
		return fmt.Errorf("save settings: %w", err)
	}
	a.log.Infof("settings saved")
	return nil
}

// SetOverrides applies KCP tuning overrides.
func (a *App) SetOverrides(ov config.Overrides) error {
	a.mu.Lock()
	s := a.settings
	a.mu.Unlock()
	s.Overrides = config.ClampOverrides(ov)
	return a.SaveSettings(s)
}

// SetListenPort rebinds the local listener and saves the new port.
func (a *App) SetListenPort(port int) error {
	a.mu.Lock()
	s := a.settings
	a.mu.Unlock()
	s.ListenPort = port
	return a.SaveSettings(s)
}

// Pause stops accepting new connections.
func (a *App) Pause() { a.proxy.Pause() }

// Resume restarts the listener.
func (a *App) Resume() error { return a.proxy.Resume() }

// Retry clears discovery and tunnel caches and retries a failed bind.
func (a *App) Retry() error {
	a.discovery.Clear()
	a.tunnels.Clear()
	if err := a.proxy.RetryListen(); err != nil {
		return err
	}
	a.mu.Lock()
	a.startErr = nil
	a.mu.Unlock()
	a.log.Infof("caches cleared; retrying")
	return nil
}

// DismissDNSWarning persists the dismissal of the DNS filter warning.
func (a *App) DismissDNSWarning() error {
	a.mu.Lock()
	s := a.settings
	a.mu.Unlock()
	s.DNSWarningDismissed = true
	return a.SaveSettings(s)
}

// LogPath returns the active log file path.
func (a *App) LogPath() string { return a.log.FilePath() }

// OpenLogDir returns the log directory (used by the UI to show the path).
func (a *App) OpenLogDir() string {
	p := a.LogPath()
	if p == "" {
		return filepath.Dir(a.settingsPath)
	}
	return filepath.Dir(p)
}
