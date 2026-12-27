package proxy

import (
	"net"
	"sync"
)

// connTracker owns connection counters, active/tunnel connection sets, and
// handler completion waiting. Handler registration is gated by lifecycle so
// Close can collect connections and begin waiting without racing new adds.
type connTracker struct {
	mu          sync.Mutex
	active      int
	connected   int
	totalConns  uint64
	statusConns uint64
	loginConns  uint64
	conns       map[net.Conn]struct{}
	tunnelConns map[net.Conn]struct{}
	wg          sync.WaitGroup
}

type trackerView struct {
	active    int
	connected int
}

func newConnTracker() *connTracker {
	return &connTracker{
		conns:       make(map[net.Conn]struct{}),
		tunnelConns: make(map[net.Conn]struct{}),
	}
}

func (t *connTracker) addHandler(conn net.Conn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.conns[conn] = struct{}{}
	t.active++
	t.totalConns++
	t.wg.Add(1)
}

func (t *connTracker) handlerDone() { t.wg.Done() }

func (t *connTracker) waitHandlers() { t.wg.Wait() }

// track removes a handler's connection and decrements the active counter.
func (t *connTracker) track(conn net.Conn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.conns, conn)
	t.active--
}

func (t *connTracker) recordConnectionLocked(isStatus bool) {
	if isStatus {
		t.statusConns++
	} else {
		t.loginConns++
	}
}

func (t *connTracker) addTunnel(conn net.Conn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.connected++
	t.tunnelConns[conn] = struct{}{}
}

func (t *connTracker) removeTunnel(conn net.Conn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.tunnelConns, conn)
	t.connected--
}

func (t *connTracker) collectConns() ([]net.Conn, []net.Conn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	conns := make([]net.Conn, 0, len(t.conns))
	for c := range t.conns {
		conns = append(conns, c)
	}
	tunnels := make([]net.Conn, 0, len(t.tunnelConns))
	for c := range t.tunnelConns {
		tunnels = append(tunnels, c)
	}
	return conns, tunnels
}

func (t *connTracker) stats() Stats {
	t.mu.Lock()
	defer t.mu.Unlock()
	return Stats{
		Active:    t.active,
		Connected: t.connected,
		Total:     t.totalConns,
		Status:    t.statusConns,
		Login:     t.loginConns,
	}
}

func (t *connTracker) viewLocked() trackerView {
	return trackerView{active: t.active, connected: t.connected}
}
