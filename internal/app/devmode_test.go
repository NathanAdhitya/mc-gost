package app

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mc-gost/internal/config"
	"mc-gost/internal/discovery"
	"mc-gost/internal/gosttunnel"
	"mc-gost/internal/security"
)

func TestDeveloperModeEnableDisable(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	a := newTestApp(t, settingsPath, logPath)

	if a.Status().DeveloperMode {
		t.Fatal("developer mode enabled by default")
	}
	if err := a.EnableDeveloperMode("wrong"); err == nil {
		t.Fatal("wrong password enabled developer mode")
	}
	if a.Status().DeveloperMode {
		t.Fatal("developer mode enabled after wrong password")
	}
	if err := a.EnableDeveloperMode(developerModeKey); err != nil {
		t.Fatalf("EnableDeveloperMode: %v", err)
	}
	if !a.Status().DeveloperMode {
		t.Fatal("developer mode not reflected in status")
	}
	if !strings.Contains(strings.Join(logMessages(a), "\n"), "developer mode enabled") {
		t.Fatal("enabling developer mode did not log a warning")
	}
	a.DisableDeveloperMode()
	if a.Status().DeveloperMode {
		t.Fatal("developer mode still active after disable")
	}
}

func TestDeveloperModeDisableRestoresStrictValidation(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	a := newTestApp(t, settingsPath, logPath)

	if err := a.EnableDeveloperMode(developerModeKey); err != nil {
		t.Fatalf("EnableDeveloperMode: %v", err)
	}
	if _, err := security.NormalizeEndpointHost("127.0.0.1", a.policy); err != nil {
		t.Fatalf("developer mode rejected private endpoint: %v", err)
	}
	if _, err := security.ValidateConfigURL("http://127.0.0.1:8080/config.json", "mc.example.com", a.policy); err != nil {
		t.Fatalf("developer mode rejected unsafe config URL: %v", err)
	}

	a.DisableDeveloperMode()
	if _, err := security.NormalizeEndpointHost("127.0.0.1", a.policy); err == nil {
		t.Fatal("strict validation still accepted private endpoint after disable")
	}
	if _, err := security.ValidateConfigURL("http://127.0.0.1:8080/config.json", "mc.example.com", a.policy); err == nil {
		t.Fatal("strict validation still accepted unsafe config URL after disable")
	}
}

func TestDeveloperModeTogglesClearCaches(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	a := newTestApp(t, settingsPath, logPath)
	ctx := context.Background()

	const configBody = `{"version":1,"host":"1.1.1.1","port":8443,"crypt":"aes","key":"0123456789abcdef"}`
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, configBody)
	}))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	target := server.Listener.Addr().String()

	resolver := staticTXTResolver{records: map[string][]string{
		"mc.example.com": {"gost=https://config.example.com/config.json;"},
	}}
	a.discovery = discovery.New(discovery.Options{
		Resolver: resolver,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, target)
		},
		TLSRootCAs:    roots,
		RatePerSecond: 1_000_000,
		Policy:        a.policy,
	})

	udpServer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	defer udpServer.Close()
	oldTunnels := a.tunnels
	a.tunnels = gosttunnel.New(gosttunnel.Options{
		Logger: a.log,
		Policy: a.policy,
		BaseDial: func(context.Context, string, string) (net.Conn, error) {
			conn, err := net.DialUDP("udp4", nil, udpServer.LocalAddr().(*net.UDPAddr))
			if err != nil {
				return nil, err
			}
			return security.WrapUDP(conn), nil
		},
	})
	oldTunnels.Close()

	cfg, err := config.Parse([]byte(configBody), config.Overrides{}, nil)
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	seedDiscovery := func() {
		t.Helper()
		if _, err := a.discovery.Get(ctx, "mc.example.com", ""); err != nil {
			t.Fatalf("seed discovery: %v", err)
		}
		if _, ok := a.discovery.Cached("mc.example.com"); !ok {
			t.Fatal("seed discovery did not populate the cache")
		}
	}
	seedTunnel := func() {
		t.Helper()
		conn, err := a.tunnels.Dial(ctx, cfg)
		if err != nil {
			t.Fatalf("seed tunnel: %v", err)
		}
		if err := conn.Close(); err != nil {
			t.Fatalf("close seed tunnel: %v", err)
		}
		if got := a.tunnels.Stats().Generations; got != 1 {
			t.Fatalf("tunnel generations = %d, want 1", got)
		}
	}
	assertCachesCleared := func() {
		t.Helper()
		if _, ok := a.discovery.Cached("mc.example.com"); ok {
			t.Error("discovery cache was not cleared")
		}
		if got := a.tunnels.Stats().Generations; got != 0 {
			t.Errorf("tunnel generations = %d after clear, want 0", got)
		}
	}

	seedDiscovery()
	seedTunnel()
	if err := a.EnableDeveloperMode(developerModeKey); err != nil {
		t.Fatalf("EnableDeveloperMode: %v", err)
	}
	assertCachesCleared()

	seedDiscovery()
	seedTunnel()
	a.DisableDeveloperMode()
	assertCachesCleared()
}

func TestDeveloperModeIsNotPersisted(t *testing.T) {
	settingsPath, logPath, _ := testPaths(t)
	a := newTestApp(t, settingsPath, logPath)
	if err := a.EnableDeveloperMode(developerModeKey); err != nil {
		t.Fatal(err)
	}
	a.Shutdown()

	restarted, err := New(Options{
		SettingsPath:      settingsPath,
		LogPath:           logPath,
		Version:           "test",
		SkipDNSDiagnostic: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restarted.Shutdown)
	if restarted.Status().DeveloperMode {
		t.Fatal("developer mode survived a restart")
	}
}

type staticTXTResolver struct {
	records map[string][]string
}

func (r staticTXTResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	if records, ok := r.records[name]; ok {
		return records, nil
	}
	return nil, errors.New("no TXT record")
}

func logMessages(a *App) []string {
	entries := a.Logs(0)
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Message)
	}
	return out
}
