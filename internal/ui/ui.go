// Package ui exposes the headless app to the Wails frontend. It validates
// inputs and never executes commands or fetches arbitrary URLs.
package ui

import (
	"context"
	"errors"
	"time"

	"mc-gost/internal/app"
	"mc-gost/internal/config"
	"mc-gost/internal/doctor"
	"mc-gost/internal/logging"
	"mc-gost/internal/settings"
)

// Service is the bound Wails service.
type Service struct {
	app     *app.App
	openDir func(string) error
}

// New creates the UI service. The log-folder opener is optional.
func New(a *app.App) *Service { return &Service{app: a} }

// NewWithLogOpener creates the UI service with a fixed log-folder opener.
func NewWithLogOpener(a *app.App, open func(string) error) *Service {
	return &Service{app: a, openDir: open}
}

// ServiceName is used by Wails for logging.
func (s *Service) ServiceName() string { return "MCGost" }

// GetStatus returns the current proxy status.
func (s *Service) GetStatus() app.Status { return s.app.Status() }

// GetStats returns the current local connection and tunnel statistics.
func (s *Service) GetStats() app.Stats { return s.app.Stats() }

// GetLogs returns log entries newer than id.
func (s *Service) GetLogs(id int64) []logging.Entry { return s.app.Logs(id) }

// ClearLogs empties the in-memory log ring.
func (s *Service) ClearLogs() { s.app.ClearLogs() }

// GetSettings returns the persisted settings.
func (s *Service) GetSettings() settings.Settings { return s.app.GetSettings() }

// SaveSettings validates and persists settings.
func (s *Service) SaveSettings(in settings.Settings) error { return s.app.SaveSettings(in) }

// SetOverrides applies KCP tuning overrides.
func (s *Service) SetOverrides(ov config.Overrides) error { return s.app.SetOverrides(ov) }

// SetListenPort changes the local listener port.
func (s *Service) SetListenPort(port int) error { return s.app.SetListenPort(port) }

// Pause stops accepting new connections.
func (s *Service) Pause() { s.app.Pause() }

// Resume restarts the listener.
func (s *Service) Resume() error { return s.app.Resume() }

// Retry clears caches and retries a failed bind.
func (s *Service) Retry() error { return s.app.Retry() }

// DismissDNSWarning persists the DNS warning dismissal.
func (s *Service) DismissDNSWarning() error { return s.app.DismissDNSWarning() }

// EnableDeveloperMode enables the GUI-only developer mode after checking the
// hard-coded developer password. Developer mode is not persisted.
func (s *Service) EnableDeveloperMode(password string) error {
	return s.app.EnableDeveloperMode(password)
}

// DisableDeveloperMode restores normal security protections.
func (s *Service) DisableDeveloperMode() { s.app.DisableDeveloperMode() }

// LogDir returns the directory containing the log file.
func (s *Service) LogDir() string { return s.app.OpenLogDir() }

// OpenLogFolder asks the desktop shell to show the log directory.
func (s *Service) OpenLogFolder() error {
	if s.openDir == nil {
		return errors.New("log folder is not available")
	}
	return s.openDir(s.app.OpenLogDir())
}

// RunDoctor runs client-side checks for a game hostname.
func (s *Service) RunDoctor(domain string) (doctor.Result, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return doctor.Run(ctx, domain, doctor.Options{CheckDNSFilter: true})
}
