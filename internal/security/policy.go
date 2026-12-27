package security

import (
	"sync/atomic"
)

// Policy carries runtime security-policy state shared by discovery, dialing,
// and config validation. The zero value and a nil *Policy are strict: all
// public-IP, HTTPS, and same-site protections are enforced.
//
// Developer mode is an explicit, session-only GUI opt-in. When enabled,
// policy violations are reported through Warnf and the affected operation is
// allowed to continue. Structural validation and resource bounds still apply.
type Policy struct {
	developer atomic.Bool
	warnf     func(format string, args ...any)
}

// NewPolicy returns a strict policy that reports developer-mode warnings
// through warnf. warnf may be nil.
func NewPolicy(warnf func(format string, args ...any)) *Policy {
	return &Policy{warnf: warnf}
}

// DeveloperMode reports whether developer mode is active.
func (p *Policy) DeveloperMode() bool {
	return p != nil && p.developer.Load()
}

// SetDeveloperMode changes whether developer mode is active and returns the
// previous value.
func (p *Policy) SetDeveloperMode(enabled bool) bool {
	if p == nil {
		return false
	}
	return p.developer.Swap(enabled)
}

// Warnf records a developer-mode warning. Warnings are prefixed so they are
// unmistakable in logs.
func (p *Policy) Warnf(format string, args ...any) {
	if p == nil || p.warnf == nil {
		return
	}
	p.warnf("developer mode: "+format, args...)
}

// allowedUnsafe reports whether a security violation may continue. It logs a
// warning and returns true only while developer mode is active.
func (p *Policy) allowedUnsafe(format string, args ...any) bool {
	if !p.DeveloperMode() {
		return false
	}
	p.Warnf(format, args...)
	return true
}
