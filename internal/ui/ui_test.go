package ui

import (
	"path/filepath"
	"reflect"
	"testing"

	"mc-gost/internal/app"
	"mc-gost/internal/settings"
)

func newTestService(t *testing.T) (*Service, *app.App, string) {
	t.Helper()
	dir := t.TempDir()
	a, err := app.New(app.Options{
		SettingsPath:      filepath.Join(dir, "settings.json"),
		LogPath:           filepath.Join(dir, "mc-gost.log"),
		Version:           "test-version",
		SkipDNSDiagnostic: true,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(a.Shutdown)
	return New(a, nil), a, dir
}

func TestServiceBindings(t *testing.T) {
	s, a, dir := newTestService(t)

	if got := s.ServiceName(); got != "MCGost" {
		t.Errorf("ServiceName = %q", got)
	}

	st := s.GetStatus()
	if st.State != "Starting" {
		t.Errorf("state = %q", st.State)
	}
	if st.ListenPort != settings.DefaultListenPort {
		t.Errorf("listen port = %d", st.ListenPort)
	}
	if st.Version != "test-version" {
		t.Errorf("version = %q", st.Version)
	}

	if got := s.GetSettings(); !reflect.DeepEqual(got, settings.Default()) {
		t.Errorf("settings = %+v, want defaults", got)
	}

	stats := s.GetStats()
	if stats.Proxy.Active != 0 || stats.Proxy.Total != 0 ||
		stats.Tunnel.Generations != 0 || len(stats.Tunnel.Sessions) != 0 {
		t.Errorf("initial GetStats = %+v, want zero proxy and tunnel state", stats)
	}

	if got := s.LogDir(); got != dir {
		t.Errorf("LogDir = %q, want %q", got, dir)
	}

	if err := s.SaveSettings(s.GetSettings()); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	entries := s.GetLogs(0)
	if len(entries) == 0 {
		t.Fatal("SaveSettings wrote no log entry")
	}
	s.ClearLogs()
	if entries := a.Logs(0); len(entries) != 0 {
		t.Errorf("ClearLogs left %d entries", len(entries))
	}
}

func TestRunDoctorRejectsInvalidDomain(t *testing.T) {
	s, _, _ := newTestService(t)

	for _, domain := range []string{"", "bad host", "127.0.0.1", "http://mc.example.com"} {
		res := s.RunDoctor(domain)
		if res.OK {
			t.Errorf("RunDoctor(%q) result marked OK", domain)
		}
		if res.Summary == "" {
			t.Errorf("RunDoctor(%q) returned an empty summary", domain)
		}
	}
}
