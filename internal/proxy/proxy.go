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

// Server is the local Minecraft proxy.
type Server struct {
	opts Options
	log  *logging.Logger

	mu          sync.Mutex
	listener    *listenerState
	started     bool
	closed      bool
	paused      bool
	bindErr     string
	lastHost    string
	tunnel      string
	crypt       string
	mode        string
	mtu         int
	key         string
	lastErr     string
	active      int
	connected   int
	totalConns  uint64
	statusConns uint64
	loginConns  uint64
	conns       map[net.Conn]struct{}
	tunnelConns map[net.Conn]struct{}
	warned      map[string]bool
	wg          sync.WaitGroup

	global       chan struct{}
	domainMu     sync.Mutex
	domains      map[string]*domainLimit
	statusBucket *bucket
	globalStatus *bucket
	statusHosts  map[string]*hostBucket

	discMu      sync.Mutex
	discovering map[string]bool
	discErr     map[string]error

	serverWG sync.WaitGroup
}

type listenerState struct {
	ln   net.Listener
	stop chan struct{}
}

type domainLimit struct {
	sem  chan struct{}
	refs int
}

type hostBucket struct {
	b        *bucket
	lastUsed time.Time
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
		opts:         opts,
		log:          opts.Logger,
		conns:        make(map[net.Conn]struct{}),
		tunnelConns:  make(map[net.Conn]struct{}),
		warned:       make(map[string]bool),
		global:       make(chan struct{}, opts.GlobalLimit),
		domains:      make(map[string]*domainLimit),
		statusBucket: &bucket{rate: opts.StatusPerSecond, burst: opts.StatusBurst, tokens: opts.StatusBurst},
		globalStatus: &bucket{rate: opts.GlobalStatusPerSecond, burst: opts.GlobalStatusBurst, tokens: opts.GlobalStatusBurst},
		statusHosts:  make(map[string]*hostBucket),
		discovering:  make(map[string]bool),
		discErr:      make(map[string]error),
	}
	return s
}

// Start binds the listener and starts accepting.
func (s *Server) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("proxy is closed")
	}
	if s.listener != nil {
		return nil
	}
	if err := s.listenLocked(); err != nil {
		return err
	}
	return nil
}

func (s *Server) listenLocked() error {
	addr := s.opts.ListenAddr
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		s.setErrorLocked(err)
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil || !ip.IsLoopback() {
		err = fmt.Errorf("listen address %q is not an IPv4 loopback address", addr)
		s.setErrorLocked(err)
		return err
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		s.setErrorLocked(err)
		return err
	}
	ls := &listenerState{ln: ln, stop: make(chan struct{})}
	s.listener = ls
	s.bindErr = ""
	s.started = true
	s.serverWG.Add(1)
	go s.acceptLoop(ls)
	s.log.Infof("listening on %s", ln.Addr())
	return nil
}

// Close stops the listener, closes active client connections, and waits
// briefly for handlers to finish.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.stopListenerLocked()
	for c := range s.conns {
		c.Close()
	}
	for c := range s.tunnelConns {
		c.Close()
	}
	s.mu.Unlock()

	done := make(chan struct{})
	go func() {
		s.serverWG.Wait()
		s.wg.Wait()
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
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.paused {
		return
	}
	s.paused = true
	s.stopListenerLocked()
	s.log.Infof("proxy paused")
}

// RetryListen attempts to bind again after a failed Start. It does nothing if
// the proxy is already listening, paused, or closed.
func (s *Server) RetryListen() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.paused || s.listener != nil {
		return nil
	}
	return s.listenLocked()
}

// Resume starts accepting again.
func (s *Server) Resume() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("proxy is closed")
	}
	if !s.paused {
		if s.listener == nil {
			return s.listenLocked()
		}
		return nil
	}
	s.paused = false
	if err := s.listenLocked(); err != nil {
		return err
	}
	s.log.Infof("proxy resumed")
	return nil
}

// Rebind stops the current listener and binds a new loopback address.
func (s *Server) Rebind(addr string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("proxy is closed")
	}
	s.opts.ListenAddr = addr
	s.stopListenerLocked()
	if s.paused {
		return nil
	}
	return s.listenLocked()
}

func (s *Server) stopListenerLocked() {
	if s.listener == nil {
		return
	}
	close(s.listener.stop)
	s.listener.ln.Close()
	s.listener = nil
}

// Snapshot returns the current UI state.
func (s *Server) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := "Waiting"
	switch {
	case s.closed:
		state = "Stopped"
	case s.bindErr != "":
		state = "Error"
	case !s.started:
		state = "Starting"
	case s.paused:
		state = "Paused"
	case s.active > 0 && s.connected > 0:
		state = "Connected"
	case s.active > 0:
		state = "Connecting"
	}
	listening := ""
	if s.listener != nil {
		listening = s.listener.ln.Addr().String()
	}
	return Snapshot{
		State:     state,
		Listening: listening,
		LastHost:  s.lastHost,
		Tunnel:    s.tunnel,
		Crypt:     s.crypt,
		Mode:      s.mode,
		MTU:       s.mtu,
		Key:       s.key,
		Active:    s.active,
		LastError: s.lastErr,
	}
}

// Stats returns the current connection counters.
func (s *Server) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Stats{
		Active:    s.active,
		Connected: s.connected,
		Total:     s.totalConns,
		Status:    s.statusConns,
		Login:     s.loginConns,
	}
}

func (s *Server) setErrorLocked(err error) {
	s.bindErr = err.Error()
	s.lastErr = truncate(err.Error(), 512)
	s.log.Errorf("%v", err)
}

func (s *Server) acceptLoop(ls *listenerState) {
	defer s.serverWG.Done()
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

// startHandler registers a connection under the same lock as Close, so a
// shutdown cannot start a handler after the drain has begun.
func (s *Server) startHandler(conn net.Conn, ls *listenerState) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.listener != ls {
		return false
	}
	s.conns[conn] = struct{}{}
	s.active++
	s.totalConns++
	s.wg.Add(1)
	return true
}

func (s *Server) acquireGlobal() bool {
	select {
	case s.global <- struct{}{}:
		return true
	default:
		return false
	}
}

func (s *Server) releaseGlobal() { <-s.global }

func (s *Server) track(conn net.Conn, add bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if add {
		s.conns[conn] = struct{}{}
		s.active++
		return
	}
	delete(s.conns, conn)
	s.active--
}

func (s *Server) acquireDomain(host string) bool {
	s.domainMu.Lock()
	defer s.domainMu.Unlock()
	d := s.domains[host]
	if d == nil {
		d = &domainLimit{sem: make(chan struct{}, s.opts.PerDomainLimit)}
		s.domains[host] = d
	}
	select {
	case d.sem <- struct{}{}:
		d.refs++
		return true
	default:
		return false
	}
}

func (s *Server) releaseDomain(host string) {
	s.domainMu.Lock()
	defer s.domainMu.Unlock()
	d := s.domains[host]
	if d == nil {
		return
	}
	select {
	case <-d.sem:
	default:
	}
	d.refs--
	if d.refs <= 0 {
		delete(s.domains, host)
	}
}

func (s *Server) handle(conn net.Conn) {
	defer s.wg.Done()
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
		s.track(conn, false)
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
	s.mu.Lock()
	s.lastHost = host
	if hs.NextState == 1 {
		s.statusConns++
	} else {
		s.loginConns++
	}
	s.mu.Unlock()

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

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.connected++
	s.tunnel = net.JoinHostPort(cfg.Host, fmt.Sprint(cfg.Port))
	mode := cfg.Mode
	if mode == "" {
		mode = "default"
	}
	s.crypt, s.mode, s.mtu, s.key = cfg.Crypt, mode, cfg.MTU, config.RedactedKey(cfg.Key)
	s.tunnelConns[tunnel] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.tunnelConns, tunnel)
		s.connected--
		s.mu.Unlock()
	}()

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
	s.discMu.Lock()
	if s.discovering[host] {
		s.discMu.Unlock()
		return
	}
	s.discovering[host] = true
	s.discMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), s.opts.DiscoveryTimeout+5*time.Second)
		defer cancel()
		cfg, err := s.opts.Discovery.Get(ctx, host, fallback)
		s.discMu.Lock()
		delete(s.discovering, host)
		if err != nil {
			if len(s.discErr) >= 256 {
				clear(s.discErr)
			}
			s.discErr[host] = err
		} else {
			delete(s.discErr, host)
		}
		s.discMu.Unlock()
		if err != nil {
			s.log.Warnf("discovery for %s failed: %v", host, err)
		} else {
			s.log.Infof("discovery for %s: %s", host, cfg)
		}
	}()
}

func (s *Server) recentDiscoveryError(host string) error {
	s.discMu.Lock()
	defer s.discMu.Unlock()
	return s.discErr[host]
}

func (s *Server) warnConfig(host string, cfg config.Config) {
	if len(cfg.Warnings) == 0 {
		return
	}
	s.mu.Lock()
	if s.warned[host] {
		s.mu.Unlock()
		return
	}
	if len(s.warned) >= 1024 {
		clear(s.warned)
	}
	s.warned[host] = true
	s.mu.Unlock()
	for _, w := range cfg.Warnings {
		s.log.Warnf("%s: %s", host, w)
	}
}

func (s *Server) fail(host, stage string, err error) {
	msg := fmt.Sprintf("%s: %v", stage, err)
	if host != "" {
		msg = fmt.Sprintf("%s: %s: %v", host, stage, err)
	}
	s.mu.Lock()
	s.lastErr = truncate(msg, 512)
	s.mu.Unlock()
	s.log.Errorf("%s", msg)
}

func (s *Server) allowStatus(host string) bool {
	now := time.Now()
	if !s.globalStatus.allow(now) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	hb := s.statusHosts[host]
	if hb == nil {
		hb = &hostBucket{b: &bucket{rate: s.opts.StatusPerSecond, burst: s.opts.StatusBurst, tokens: s.opts.StatusBurst}}
		if len(s.statusHosts) >= 1024 {
			clear(s.statusHosts)
		}
		s.statusHosts[host] = hb
	}
	hb.lastUsed = now
	return hb.b.allow(now)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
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
