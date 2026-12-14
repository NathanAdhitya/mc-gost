package gosttunnel

import (
	"context"
	"net"
	"sync"
)

// connDialer is the subset of the GOST dialer interface used by the tracked
// base dialer. security.EndpointDialer implements it.
type connDialer interface {
	Dial(ctx context.Context, network, addr string) (net.Conn, error)
}

// trackedDialer tracks every connection the wrapped base dialer creates.
// KCP requests one connected UDP socket per session; closing it forces the
// session and its streams to fail instead of silently blackholing.
type trackedDialer struct {
	inner connDialer

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
}

func newTrackedDialer(inner connDialer) *trackedDialer {
	return &trackedDialer{
		inner: inner,
		conns: make(map[net.Conn]struct{}),
	}
}

func (d *trackedDialer) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	conn, err := d.inner.Dial(ctx, network, addr)
	if err != nil {
		return nil, err
	}

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		conn.Close()
		return nil, errBaseClosed
	}
	d.conns[conn] = struct{}{}
	d.mu.Unlock()
	return conn, nil
}

// Close closes every tracked connection and refuses new ones. It is
// idempotent.
func (d *trackedDialer) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	conns := make([]net.Conn, 0, len(d.conns))
	for conn := range d.conns {
		conns = append(conns, conn)
	}
	d.conns = nil
	d.mu.Unlock()

	var firstErr error
	for _, conn := range conns {
		if err := conn.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
