package app

import (
	"crypto/subtle"
	"errors"
)

// developerModeKey is intentionally hard-coded and public. Developer mode is a
// GUI-only, session-scoped escape hatch for local development, not a security
// boundary: anyone with the binary can enable it.
const developerModeKey = "IKNOWWHATIMDOING"

// EnableDeveloperMode turns on developer mode for this process after checking
// the hard-coded key. The setting is not persisted and is cleared on restart.
func (a *App) EnableDeveloperMode(password string) error {
	if subtle.ConstantTimeCompare([]byte(password), []byte(developerModeKey)) != 1 {
		return errors.New("developer mode: incorrect password")
	}
	if !a.policy.SetDeveloperMode(true) {
		a.discovery.Clear()
		a.tunnels.Clear()
		a.log.Warnf("developer mode enabled: security protections are disabled and violations will only be logged until restart or disable")
	}
	return nil
}

// DisableDeveloperMode restores the normal security protections and drops
// cached discovery and tunnel state that may have been created in developer
// mode.
func (a *App) DisableDeveloperMode() {
	if a.policy.SetDeveloperMode(false) {
		a.discovery.Clear()
		a.tunnels.Clear()
		a.log.Infof("developer mode disabled: security protections restored")
	}
}
