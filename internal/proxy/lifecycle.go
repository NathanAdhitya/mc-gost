package proxy

import (
	"errors"
	"fmt"
	"net"
	"sync"
)

// lifecycle owns listener and start/pause/close state. Its mutex also gates
// handler registration against Close so a handler can never be added after the
// shutdown drain has started.
//
// Lock order: life.mu > tracker.mu > status.mu. The limits, throttle, and
// discovery collaborators are leaves.
type lifecycle struct {
	mu sync.Mutex
	// listenAddr points at Options.ListenAddr so the option field remains the
	// single source of truth.
	listenAddr *string
	listener   *listenerState
	started    bool
	paused     bool
	closed     bool
	bindErr    string
	acceptWG   sync.WaitGroup
	// launchAccept spawns the accept loop. It runs while mu is held so the
	// acceptWG count and goroutine can never be delayed behind Close.
	launchAccept func(*listenerState)
}

type lifecycleView struct {
	closed    bool
	paused    bool
	started   bool
	bindErr   string
	listening string
}

type listenResult struct {
	addr       net.Addr
	err        error
	bindFailed bool
	resumed    bool
}

func newLifecycle(listenAddr *string, launchAccept func(*listenerState)) *lifecycle {
	return &lifecycle{listenAddr: listenAddr, launchAccept: launchAccept}
}

func (l *lifecycle) start(recordErr func(string)) listenResult {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return listenResult{err: errors.New("proxy is closed")}
	}
	if l.listener != nil {
		return listenResult{}
	}
	return l.listenLocked(recordErr)
}

func (l *lifecycle) retry(recordErr func(string)) listenResult {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.paused || l.listener != nil {
		return listenResult{}
	}
	return l.listenLocked(recordErr)
}

func (l *lifecycle) resume(recordErr func(string)) listenResult {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return listenResult{err: errors.New("proxy is closed")}
	}
	if !l.paused {
		if l.listener == nil {
			return l.listenLocked(recordErr)
		}
		return listenResult{}
	}
	l.paused = false
	res := l.listenLocked(recordErr)
	if res.err == nil {
		res.resumed = true
	}
	return res
}

func (l *lifecycle) rebind(addr string, recordErr func(string)) listenResult {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return listenResult{err: errors.New("proxy is closed")}
	}
	*l.listenAddr = addr
	l.stopListenerLocked()
	if l.paused {
		return listenResult{}
	}
	return l.listenLocked(recordErr)
}

func (l *lifecycle) pause() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.paused {
		return false
	}
	l.paused = true
	l.stopListenerLocked()
	return true
}

func (l *lifecycle) listenLocked(recordErr func(string)) listenResult {
	addr := *l.listenAddr
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return l.failListenLocked(err, recordErr)
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil || !ip.IsLoopback() {
		err = fmt.Errorf("listen address %q is not an IPv4 loopback address", addr)
		return l.failListenLocked(err, recordErr)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return l.failListenLocked(err, recordErr)
	}
	ls := &listenerState{ln: ln, stop: make(chan struct{})}
	l.listener = ls
	l.bindErr = ""
	l.started = true
	l.acceptWG.Add(1)
	l.launchAccept(ls)
	return listenResult{addr: ln.Addr()}
}

func (l *lifecycle) failListenLocked(err error, recordErr func(string)) listenResult {
	msg := err.Error()
	l.bindErr = msg
	if recordErr != nil {
		recordErr(msg)
	}
	return listenResult{err: err, bindFailed: true}
}

func (l *lifecycle) stopListenerLocked() {
	if l.listener == nil {
		return
	}
	close(l.listener.stop)
	l.listener.ln.Close()
	l.listener = nil
}

// beginClose holds life.mu while collecting tracked connections, which takes
// tracker.mu. Lock order: life.mu > tracker.mu > status.mu; limits, throttle,
// and discovery are leaves. Connections are closed after the locks are
// released.
func (l *lifecycle) beginClose(collect func() ([]net.Conn, []net.Conn)) (bool, []net.Conn, []net.Conn) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return false, nil, nil
	}
	l.closed = true
	l.stopListenerLocked()
	conns, tunnels := collect()
	return true, conns, tunnels
}

func (l *lifecycle) acceptHandler(ls *listenerState, register func()) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.listener != ls {
		return false
	}
	register()
	return true
}

// whileOpen runs fn while the lifecycle lock is held and the proxy is not
// closed. It keeps the closed check atomic with tunnel registration. Lock
// order: life.mu > tracker.mu > status.mu; limits, throttle, and discovery are
// leaves.
func (l *lifecycle) whileOpen(fn func()) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return false
	}
	fn()
	return true
}

func (l *lifecycle) acceptDone() { l.acceptWG.Done() }

func (l *lifecycle) waitAccept() { l.acceptWG.Wait() }

func (l *lifecycle) viewLocked() lifecycleView {
	v := lifecycleView{
		closed:  l.closed,
		paused:  l.paused,
		started: l.started,
		bindErr: l.bindErr,
	}
	if l.listener != nil {
		v.listening = l.listener.ln.Addr().String()
	}
	return v
}
