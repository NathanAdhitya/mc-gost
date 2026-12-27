// Package gostserver implements the minimal in-process GOST forwarder that E2E
// tests use as the server side of the KCP tunnel.
//
// It mirrors the documented server contract: a kcp listener speaking the same
// KCP parameters as the client, a forward handler with a fixed upstream target,
// and handler metadata proxyProtocol=2 so the upstream receives HAProxy PROXY
// v2 before the Minecraft bytes.
package gostserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	gostchain "github.com/go-gost/core/chain"
	"github.com/go-gost/core/handler"
	"github.com/go-gost/core/listener"
	xchain "github.com/go-gost/x/chain"
	xctx "github.com/go-gost/x/ctx"
	"github.com/go-gost/x/handler/forward/local"
	xhop "github.com/go-gost/x/hop"
	"github.com/go-gost/x/listener/kcp"
	xlogger "github.com/go-gost/x/logger"
	xmetadata "github.com/go-gost/x/metadata"

	"mc-gost/internal/config"
)

// closeTimeout bounds how long Close waits for active handlers to unwind.
const closeTimeout = 3 * time.Second

// Server is a running GOST forward+kcp fixture. It accepts one or more KCP
// sessions and forwards every stream to the fixed upstream address.
type Server struct {
	ln      listener.Listener
	handler handler.Handler
	addr    string

	closed    chan struct{}
	closeOnce sync.Once

	wg sync.WaitGroup

	mu    sync.Mutex
	conns map[net.Conn]struct{}
}

// Options configures fixture-only behavior. Production servers use cfg.Metadata
// unchanged; tests use these options to attribute client keepalive traffic.
type Options struct {
	// KeepAliveSeconds overrides the fixture listener's smux keepalive
	// interval. Zero uses the config metadata value (10 seconds).
	KeepAliveSeconds int
}

// Start builds and starts the fixture. cfg supplies the KCP parameters through
// its audited metadata layers; upstreamAddr is the only target the fixture can
// reach, exactly as in the server contract.
func Start(cfg config.Config, upstreamAddr string) (*Server, error) {
	return StartWithOptions(cfg, upstreamAddr, Options{})
}

// StartWithOptions is Start with fixture-only options.
func StartWithOptions(cfg config.Config, upstreamAddr string, opts Options) (*Server, error) {
	if upstreamAddr == "" {
		return nil, errors.New("gostserver: upstream address is required")
	}

	ln := kcp.NewListener(
		listener.AddrOption("127.0.0.1:0"),
		listener.LoggerOption(xlogger.Nop()),
	)
	metadata := cfg.Metadata()
	if opts.KeepAliveSeconds > 0 {
		if nested, ok := metadata["kcp.config"].(map[string]any); ok {
			nested["keepalive"] = opts.KeepAliveSeconds
		}
		metadata["kcp.keepalive"] = opts.KeepAliveSeconds
	}
	if err := ln.Init(xmetadata.NewMetadata(metadata)); err != nil {
		return nil, fmt.Errorf("gostserver: init kcp listener: %w", err)
	}

	router := xchain.NewRouter(gostchain.LoggerRouterOption(xlogger.Nop()))
	h := local.NewHandler(
		handler.RouterOption(router),
		handler.LoggerOption(xlogger.Nop()),
	)
	if err := h.Init(xmetadata.NewMetadata(map[string]any{
		"proxyProtocol": 2,
	})); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("gostserver: init forward handler: %w", err)
	}

	hop := xhop.NewHop(xhop.NodeOption(gostchain.NewNode("minecraft", upstreamAddr)))
	fwd, ok := h.(handler.Forwarder)
	if !ok {
		_ = ln.Close()
		return nil, errors.New("gostserver: forward handler does not implement handler.Forwarder")
	}
	fwd.Forward(hop)

	s := &Server{
		ln:      ln,
		handler: h,
		addr:    ln.Addr().String(),
		closed:  make(chan struct{}),
		conns:   make(map[net.Conn]struct{}),
	}
	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

// Addr returns the KCP UDP address the fixture listens on.
func (s *Server) Addr() string {
	if s == nil {
		return ""
	}
	return s.addr
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			select {
			case <-s.closed:
				return
			default:
			}
			// A closed listener is the only expected permanent error.
			if errors.Is(err, listener.ErrClosed) || errors.Is(err, net.ErrClosed) {
				return
			}
			// Transient accept errors are retried with a small bounded backoff.
			timer := time.NewTimer(time.Millisecond)
			select {
			case <-s.closed:
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}

		s.track(conn, true)
		s.wg.Add(1)
		go s.serve(conn)
	}
}

func (s *Server) serve(conn net.Conn) {
	defer s.wg.Done()
	defer s.track(conn, false)
	defer conn.Close()

	ctx := xctx.ContextWithSrcAddr(context.Background(), conn.RemoteAddr())
	ctx = xctx.ContextWithDstAddr(ctx, conn.LocalAddr())
	_ = s.handler.Handle(ctx, conn)
}

func (s *Server) track(conn net.Conn, add bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if add {
		s.conns[conn] = struct{}{}
		return
	}
	delete(s.conns, conn)
}

// Close stops accepting, closes active streams, and waits a bounded time for
// handlers to return. It is idempotent.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		close(s.closed)
		_ = s.ln.Close()

		s.mu.Lock()
		conns := make([]net.Conn, 0, len(s.conns))
		for conn := range s.conns {
			conns = append(conns, conn)
		}
		s.mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
	})

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(closeTimeout):
	}
	return nil
}
