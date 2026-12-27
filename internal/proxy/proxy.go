// Package proxy implements the loopback Minecraft listener: bounded handshake
// parsing, status throttling, discovery, KCP tunnel establishment, and a raw
// bidirectional pipe.
package proxy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"runtime/debug"
	"sync"
	"time"

	"mc-gost/internal/config"
	"mc-gost/internal/logging"
	"mc-gost/internal/mcproto"
)

// Discoverer resolves and caches a config for a handshake hostname.
type Discoverer interface {
	Get(ctx context.Context, host, fallback string) (config.Config, error)
	Cached(host string) (config.Config, bool)
}

// Tunnels opens one forward stream for an effective config.
type Tunnels interface {
	Dial(ctx context.Context, cfg config.Config) (net.Conn, error)
}

// Options configures the listener.
type Options struct {
	ListenAddr       string
	Logger           *logging.Logger
	Discovery        Discoverer
	Tunnels          Tunnels
	OnHost           func(host string)
	GlobalLimit      int
	PerDomainLimit   int
	HandshakeTimeout time.Duration
	DiscoveryTimeout time.Duration

	// Test seams. Zero values use production rates.
	StatusPerSecond       float64
	StatusBurst           float64
	GlobalStatusPerSecond float64
	GlobalStatusBurst     float64
}

// Stats is a point-in-time snapshot of connection counters.
type Stats struct {
	Active    int    `json:"active"`
	Connected int    `json:"connected"`
	Total     uint64 `json:"total"`
	Status    uint64 `json:"status"`
	Login     uint64 `json:"login"`
}

// Snapshot is a UI-friendly view of the proxy state.
type Snapshot struct {
	State     string `json:"state"`
	Listening string `json:"listening"`
	LastHost  string `json:"lastHost"`
	Tunnel    string `json:"tunnel"`
	Crypt     string `json:"crypt"`
	Mode      string `json:"mode"`
	MTU       int    `json:"mtu"`
	Key       string `json:"key"`
	Active    int    `json:"active"`
	LastError string `json:"lastError"`
}

// Lock order: life.mu > tracker.mu > status.mu. The limits, throttle, and
// discovery collaborators are leaves.
type Server struct {
	opts Options
	log  *logging.Logger

	life     *lifecycle
	tracker  *connTracker
	status   *statusState
	limits   *limiter
	throttle *statusThrottle
	disc     *discoveryCoord
}

type listenerState struct {
	ln   net.Listener
	stop chan struct{}
}

// New creates a proxy. Call Start to bind.
func New(opts Options) *Server {
	if opts.ListenAddr == "" {
		opts.ListenAddr = "127.0.0.1:25565"
	}
	if opts.GlobalLimit <= 0 {
		opts.GlobalLimit = 256
	}
	if opts.PerDomainLimit <= 0 {
		opts.PerDomainLimit = 64
	}
	if opts.HandshakeTimeout <= 0 {
		opts.HandshakeTimeout = 5 * time.Second
	}
	if opts.DiscoveryTimeout <= 0 {
		opts.DiscoveryTimeout = 10 * time.Second
	}
	if opts.StatusPerSecond <= 0 {
		opts.StatusPerSecond = 1
	}
	if opts.StatusBurst <= 0 {
		opts.StatusBurst = 3
	}
	if opts.GlobalStatusPerSecond <= 0 {
		opts.GlobalStatusPerSecond = 50
	}
	if opts.GlobalStatusBurst <= 0 {
		opts.GlobalStatusBurst = 50
	}
	s := &Server{
		opts: opts,
		log:  opts.Logger,
	}
	s.life = newLifecycle(&s.opts.ListenAddr, func(ls *listenerState) {
		go s.acceptLoop(ls)
	})
	s.tracker = newConnTracker()
	s.status = newStatusState()
	s.limits = newLimiter(opts.GlobalLimit, opts.PerDomainLimit)
	s.throttle = newStatusThrottle(opts.StatusPerSecond, opts.StatusBurst, opts.GlobalStatusPerSecond, opts.GlobalStatusBurst)
	s.disc = newDiscoveryCoord(opts.Discovery, opts.DiscoveryTimeout, opts.Logger)
	return s
}

// Start binds the listener and starts accepting.
func (s *Server) Start() error {
	return s.applyListenResult(s.life.start(s.status.setLastError))
}

func (s *Server) applyListenResult(res listenResult) error {
	if res.addr != nil {
		s.log.Infof("listening on %s", res.addr)
	}
	if res.resumed {
		s.log.Infof("proxy resumed")
	}
	if res.bindFailed {
		s.log.Errorf("%v", res.err)
	}
	return res.err
}

// Close stops the listener, closes active client connections, and waits
// briefly for handlers to finish.
func (s *Server) Close() error {
	closedNow, conns, tunnels := s.life.beginClose(s.tracker.collectConns)
	if !closedNow {
		return nil
	}
	for _, c := range conns {
		c.Close()
	}
	for _, c := range tunnels {
		c.Close()
	}

	done := make(chan struct{})
	go func() {
		s.life.waitAccept()
		s.tracker.waitHandlers()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		s.log.Warnf("shutdown timed out waiting for connections")
	}
	return nil
}

// Pause stops accepting new connections. Active connections continue.
func (s *Server) Pause() {
	if s.life.pause() {
		s.log.Infof("proxy paused")
	}
}

// RetryListen attempts to bind again after a failed Start. It does nothing if
// the proxy is already listening, paused, or closed.
func (s *Server) RetryListen() error {
	return s.applyListenResult(s.life.retry(s.status.setLastError))
}

// Resume starts accepting again.
func (s *Server) Resume() error {
	return s.applyListenResult(s.life.resume(s.status.setLastError))
}

// Rebind stops the current listener and binds a new loopback address.
func (s *Server) Rebind(addr string) error {
	return s.applyListenResult(s.life.rebind(addr, s.status.setLastError))
}

// Snapshot returns the current UI state. It acquires locks in the fixed order
// life.mu > tracker.mu > status.mu. The limits, throttle, and discovery
// collaborators are leaves and are never acquired while holding these locks.
func (s *Server) Snapshot() Snapshot {
	s.life.mu.Lock()
	defer s.life.mu.Unlock()
	s.tracker.mu.Lock()
	defer s.tracker.mu.Unlock()
	s.status.mu.Lock()
	defer s.status.mu.Unlock()
	return buildSnapshot(s.life.viewLocked(), s.tracker.viewLocked(), s.status.viewLocked())
}

// Stats returns the current connection counters.
func (s *Server) Stats() Stats {
	return s.tracker.stats()
}

func (s *Server) acceptLoop(ls *listenerState) {
	defer s.life.acceptDone()
	var backoff time.Duration
	for {
		conn, err := ls.ln.Accept()
		if err != nil {
			select {
			case <-ls.stop:
				return
			default:
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if backoff == 0 {
				backoff = 10 * time.Millisecond
			} else {
				backoff *= 2
			}
			if backoff > time.Second {
				backoff = time.Second
			}
			s.log.Warnf("accept: %v (retrying in %s)", err, backoff)
			time.Sleep(backoff)
			continue
		}
		backoff = 0
		if !s.acquireGlobal() {
			s.log.Warnf("connection from %s rejected: global limit reached", conn.RemoteAddr())
			conn.Close()
			continue
		}
		if !s.startHandler(conn, ls) {
			s.releaseGlobal()
			conn.Close()
			continue
		}
		go s.handle(conn)
	}
}

// startHandler registers a connection under the same lifecycle gate as Close,
// so a shutdown cannot start a handler after the drain has begun.
func (s *Server) startHandler(conn net.Conn, ls *listenerState) bool {
	return s.life.acceptHandler(ls, func() { s.tracker.addHandler(conn) })
}

func (s *Server) acquireGlobal() bool { return s.limits.acquireGlobal() }

func (s *Server) releaseGlobal() { s.limits.releaseGlobal() }

func (s *Server) track(conn net.Conn) { s.tracker.track(conn) }

func (s *Server) acquireDomain(host string) bool { return s.limits.acquireDomain(host) }

func (s *Server) releaseDomain(host string) { s.limits.releaseDomain(host) }

// recordConnection acquires locks in the fixed order tracker.mu > status.mu.
// The full lock order is life.mu > tracker.mu > status.mu; limits, throttle,
// and discovery are leaves.
func (s *Server) recordConnection(host string, isStatus bool) {
	s.tracker.mu.Lock()
	defer s.tracker.mu.Unlock()
	s.tracker.recordConnectionLocked(isStatus)
	s.status.setHost(host)
}

func (s *Server) handle(conn net.Conn) {
	defer s.tracker.handlerDone()
	defer s.releaseGlobal()
	host := ""
	domainHeld := false
	defer func() {
		if r := recover(); r != nil {
			s.log.Errorf("connection panic: %v", r)
			s.log.Debugf("panic stack: %s", debug.Stack())
		}
		if domainHeld {
			s.releaseDomain(host)
		}
		conn.Close()
		s.track(conn)
	}()

	br := bufio.NewReaderSize(conn, mcproto.MaxFrame)
	_ = conn.SetReadDeadline(time.Now().Add(s.opts.HandshakeTimeout))
	hs, raw, err := mcproto.ReadWithRaw(br)
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		s.log.Debugf("rejected %s: handshake: %v", conn.RemoteAddr(), err)
		return
	}
	host = hs.RoutingHost
	if !s.acquireDomain(host) {
		s.log.Warnf("connection from %s rejected: per-domain limit reached for %s", conn.RemoteAddr(), host)
		return
	}
	domainHeld = true
	s.recordConnection(host, hs.NextState == 1)

	s.log.Infof("connection from %s: host=%s protocol=%d state=%d legacy=%v",
		conn.RemoteAddr(), host, hs.ProtocolVersion, hs.NextState, hs.Legacy)

	if hs.NextState == 1 {
		if !s.allowStatus(host) {
			s.log.Debugf("status ping throttled for %s", host)
			return
		}
		s.handleStatus(conn, br, hs, raw)
		return
	}

	cfg, err := s.discover(context.Background(), host, hs.FallbackHost)
	if err != nil {
		s.fail(host, "discovery", err)
		return
	}
	s.forward(conn, br, cfg, host, raw)
}

const (
	maxStatusRequestPayload = 64
	maxStatusPingPayload    = 16
	maxReplayBytes          = mcproto.MaxHandshakeBytes + maxStatusRequestPayload + mcproto.MaxVarIntBytes
)

func (s *Server) handleStatus(conn net.Conn, br *bufio.Reader, hs *mcproto.Handshake, raw []byte) {
	if hs.Legacy {
		// A legacy ping has no separate status-request packet. Forward the
		// consumed ping as soon as a config is cached; otherwise discover
		// for the next attempt and close.
		if cfg, ok := s.opts.Discovery.Cached(hs.RoutingHost); ok {
			s.forward(conn, br, cfg, hs.RoutingHost, raw)
			return
		}
		s.startDiscovery(hs.RoutingHost, hs.FallbackHost)
		return
	}
	if _, ok := s.opts.Discovery.Cached(hs.RoutingHost); !ok {
		s.startDiscovery(hs.RoutingHost, hs.FallbackHost)
	}
	_ = conn.SetReadDeadline(time.Now().Add(s.opts.HandshakeTimeout))
	req, reqRaw, err := mcproto.ReadFrameWithRaw(br, maxStatusRequestPayload)
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		s.log.Debugf("status request from %s: %v", conn.RemoteAddr(), err)
		return
	}
	if len(req) == 0 || req[0] != 0x00 {
		s.log.Debugf("unexpected status packet id from %s", conn.RemoteAddr())
		return
	}

	if cfg, ok := s.opts.Discovery.Cached(hs.RoutingHost); ok {
		replay, err := buildReplay(raw, reqRaw)
		if err != nil {
			s.fail(hs.RoutingHost, "replay", err)
			return
		}
		s.forward(conn, br, cfg, hs.RoutingHost, replay)
		return
	}
	if err := s.recentDiscoveryError(hs.RoutingHost); err != nil {
		s.fail(hs.RoutingHost, "discovery", err)
		return
	}
	s.syntheticStatus(conn, hs, br)
}

func (s *Server) syntheticStatus(conn net.Conn, hs *mcproto.Handshake, br *bufio.Reader) {
	desc := map[string]any{
		"version": map[string]any{
			"name":     "mc-gost",
			"protocol": hs.ProtocolVersion,
		},
		"players": map[string]any{
			"max":    0,
			"online": 0,
		},
		"description": map[string]any{"text": "mc-gost: connecting..."},
	}
	body, err := json.Marshal(desc)
	if err != nil || len(body) > 4<<10 {
		s.log.Errorf("synthetic status JSON: %v", err)
		return
	}
	payload := []byte{0x00}
	payload = mcproto.AppendVarInt(payload, int32(len(body)))
	payload = append(payload, body...)
	_ = conn.SetWriteDeadline(time.Now().Add(s.opts.HandshakeTimeout))
	if err := mcproto.WriteFrame(conn, payload); err != nil {
		return
	}
	// The client normally follows with a ping packet (0x01 + 8 bytes).
	_ = conn.SetReadDeadline(time.Now().Add(s.opts.HandshakeTimeout))
	ping, err := mcproto.ReadFrame(br, maxStatusPingPayload)
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil || len(ping) != 9 || ping[0] != 0x01 {
		return
	}
	if err := mcproto.WriteFrame(conn, ping); err != nil {
		return
	}
}

func (s *Server) forward(conn net.Conn, br *bufio.Reader, cfg config.Config, host string, replay []byte) {
	s.warnConfig(host, cfg)
	// Replay buffers arrive from mcproto.ReadWithRaw (bounded by
	// mcproto.MaxHandshakeBytes) or buildReplay (bounded by maxReplayBytes).
	ctx, cancel := context.WithTimeout(context.Background(), s.opts.DiscoveryTimeout)
	defer cancel()
	start := time.Now()
	tunnel, err := s.opts.Tunnels.Dial(ctx, cfg)
	if err != nil {
		s.fail(host, "tunnel", err)
		return
	}
	defer tunnel.Close()
	if s.opts.OnHost != nil {
		s.opts.OnHost(host)
	}

	if !s.life.whileOpen(func() {
		s.tracker.addTunnel(tunnel)
		s.status.setTunnel(cfg)
	}) {
		return
	}
	defer s.tracker.removeTunnel(tunnel)

	if len(replay) > 0 {
		// Replay only the exact bytes the handshake parser consumed; any
		// read-ahead remains in br and is piped to the tunnel exactly once.
		if err := mcproto.WriteAll(tunnel, replay); err != nil {
			s.fail(host, "tunnel", fmt.Errorf("replay handshake: %w", err))
			return
		}
	}
	up, down := pipe(conn, tunnel, br)
	s.log.Infof("closed %s: %d bytes up, %d bytes down, %s", host, up, down, time.Since(start).Round(time.Millisecond))
}

func (s *Server) discover(ctx context.Context, host, fallback string) (config.Config, error) {
	ctx, cancel := context.WithTimeout(ctx, s.opts.DiscoveryTimeout)
	defer cancel()
	return s.opts.Discovery.Get(ctx, host, fallback)
}

func (s *Server) startDiscovery(host, fallback string) {
	s.disc.start(host, fallback)
}

func (s *Server) recentDiscoveryError(host string) error {
	return s.disc.recentError(host)
}

func (s *Server) warnConfig(host string, cfg config.Config) {
	if len(cfg.Warnings) == 0 {
		return
	}
	if !s.status.markWarned(host) {
		return
	}
	for _, w := range cfg.Warnings {
		s.log.Warnf("%s: %s", host, w)
	}
}

func (s *Server) fail(host, stage string, err error) {
	msg := fmt.Sprintf("%s: %v", stage, err)
	if host != "" {
		msg = fmt.Sprintf("%s: %s: %v", host, stage, err)
	}
	s.status.setLastError(msg)
	s.log.Errorf("%s", msg)
}

func (s *Server) allowStatus(host string) bool {
	return s.throttle.allow(host)
}

// pipe copies both directions with half-close where the connection supports
// it, then closes both sides.
func pipe(client net.Conn, tunnel net.Conn, clientReader io.Reader) (up, down int64) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		n, _ := io.Copy(tunnel, clientReader)
		up = n
		halfCloseOrClose(tunnel)
	}()
	go func() {
		defer wg.Done()
		n, _ := io.Copy(client, tunnel)
		down = n
		halfClose(client)
	}()
	wg.Wait()
	return up, down
}

func halfClose(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

func halfCloseOrClose(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
		return
	}
	_ = c.Close()
}
