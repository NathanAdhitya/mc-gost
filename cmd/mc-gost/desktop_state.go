package main

import "sync"

// windowHolder serializes access to the desktop window between the main
// goroutine and Wails' second-instance callback. A second launch that arrives
// before the window is attached is remembered and applied once it exists.
type windowHolder struct {
	mu       sync.Mutex
	activate func()
	pending  bool
}

// SetWindow attaches the activation callback for the desktop window. If an
// activation was requested before the window existed, it runs immediately.
func (h *windowHolder) SetWindow(activate func()) {
	h.mu.Lock()
	h.activate = activate
	pending := h.pending
	h.pending = false
	h.mu.Unlock()
	if pending && activate != nil {
		activate()
	}
}

// Activate brings the desktop window to the front, or remembers the request
// until SetWindow is called.
func (h *windowHolder) Activate() {
	h.mu.Lock()
	activate := h.activate
	if activate == nil {
		h.pending = true
		h.mu.Unlock()
		return
	}
	h.mu.Unlock()
	activate()
}

// shutdownState owns the application shutdown callback and runs it at most
// once, even if Wails shuts down before the core application is constructed.
type shutdownState struct {
	mu      sync.Mutex
	stop    func()
	stopped bool
	ran     bool
}

// Set registers the stop callback. If shutdown was already requested, stop is
// invoked immediately. Only one stop callback ever runs.
func (s *shutdownState) Set(stop func()) {
	s.mu.Lock()
	if s.stopped {
		if s.ran {
			s.mu.Unlock()
			return
		}
		s.ran = true
		s.mu.Unlock()
		if stop != nil {
			stop()
		}
		return
	}
	if s.stop == nil {
		s.stop = stop
	}
	s.mu.Unlock()
}

// Shutdown runs the registered stop callback at most once.
func (s *shutdownState) Shutdown() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	stop := s.stop
	s.stop = nil
	if stop != nil {
		s.ran = true
	}
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
}
