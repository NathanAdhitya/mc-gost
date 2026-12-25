// Command proxyprotov2udp-to-tcp is a tiny TCP proxy for the GOST server-side
// forwarder. GOST over KCP emits PROXY protocol v2 headers with DGRAM (UDP)
// transport addresses; this proxy rewrites the transport to STREAM (TCP) and
// forwards the connection to a TCP-only consumer such as mc-router.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	listenAddress      = ":25565"
	defaultForwardPort = "25565"
	headerReadTimeout  = 5 * time.Second
	dialTimeout        = 5 * time.Second
	halfCloseTimeout   = 10 * time.Second
)

type config struct {
	forwardTo  string
	acceptFrom []netip.Prefix
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "usage: proxyprotov2udp-to-tcp --forward-to <host[:port]> --accept-from <ip-or-cidr>[,<ip-or-cidr>...]")
}

// parseArgs accepts only --forward-to and --accept-from. --forward-to defaults
// to TCP port 25565 when no port is supplied.
func parseArgs(args []string) (config, error) {
	fs := flag.NewFlagSet("proxyprotov2udp-to-tcp", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var forwardTo, acceptFrom string
	fs.StringVar(&forwardTo, "forward-to", "", "target host or host:port (default port 25565)")
	fs.StringVar(&acceptFrom, "accept-from", "", "comma-separated source IPs or CIDRs")
	if err := fs.Parse(args); err != nil {
		return config{}, err
	}
	if fs.NArg() != 0 {
		return config{}, fmt.Errorf("unexpected argument(s): %s", strings.Join(fs.Args(), " "))
	}
	if forwardTo == "" {
		return config{}, errors.New("--forward-to is required")
	}
	if acceptFrom == "" {
		return config{}, errors.New("--accept-from is required")
	}

	target, err := normalizeForwardTarget(forwardTo)
	if err != nil {
		return config{}, err
	}
	prefixes, err := parseAcceptFrom(acceptFrom)
	if err != nil {
		return config{}, err
	}
	return config{forwardTo: target, acceptFrom: prefixes}, nil
}

func normalizeForwardTarget(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("--forward-to is required")
	}
	if strings.Contains(raw, "://") {
		return "", fmt.Errorf("invalid --forward-to %q: use host or host:port, not a URL", raw)
	}
	if strings.ContainsAny(raw, "\r\n\t ") {
		return "", fmt.Errorf("invalid --forward-to %q: whitespace is not allowed", raw)
	}

	host, port, err := net.SplitHostPort(raw)
	if err != nil {
		trimmed := raw
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			trimmed = strings.TrimSuffix(strings.TrimPrefix(trimmed, "["), "]")
		}
		if _, parseErr := netip.ParseAddr(trimmed); parseErr == nil {
			return net.JoinHostPort(trimmed, defaultForwardPort), nil
		}
		if strings.Contains(raw, ":") {
			return "", fmt.Errorf("invalid --forward-to %q: %w", raw, err)
		}
		if raw == "." || raw == ".." {
			return "", fmt.Errorf("invalid --forward-to %q", raw)
		}
		return net.JoinHostPort(raw, defaultForwardPort), nil
	}
	if host == "" {
		return "", fmt.Errorf("invalid --forward-to %q: missing host", raw)
	}
	if port == "" {
		return "", fmt.Errorf("invalid --forward-to %q: missing port", raw)
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum < 1 || portNum > 65535 {
		return "", fmt.Errorf("invalid --forward-to %q: port must be 1-65535", raw)
	}
	return net.JoinHostPort(host, strconv.Itoa(portNum)), nil
}

func parseAcceptFrom(raw string) ([]netip.Prefix, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("--accept-from is required")
	}
	parts := strings.Split(raw, ",")
	prefixes := make([]netip.Prefix, 0, len(parts))
	for _, part := range parts {
		entry := strings.TrimSpace(part)
		if entry == "" {
			return nil, errors.New("--accept-from contains an empty entry")
		}
		if strings.Contains(entry, "/") {
			prefix, err := netip.ParsePrefix(entry)
			if err != nil {
				return nil, fmt.Errorf("invalid --accept-from entry %q: %w", entry, err)
			}
			if prefix.Addr().Is4In6() {
				return nil, fmt.Errorf("invalid --accept-from entry %q: use IPv4 notation", entry)
			}
			prefixes = append(prefixes, prefix.Masked())
			continue
		}
		addr, err := netip.ParseAddr(entry)
		if err != nil {
			return nil, fmt.Errorf("invalid --accept-from entry %q: %w", entry, err)
		}
		addr = addr.Unmap()
		prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return prefixes, nil
}

func allowedSource(ip netip.Addr, prefixes []netip.Prefix) bool {
	if !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	for _, prefix := range prefixes {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}

func remoteIP(addr net.Addr) (netip.Addr, bool) {
	tcpAddr, ok := addr.(*net.TCPAddr)
	if !ok {
		return netip.Addr{}, false
	}
	ip, ok := netip.AddrFromSlice(tcpAddr.IP)
	if !ok {
		return netip.Addr{}, false
	}
	return ip.Unmap(), true
}

type server struct {
	target     string
	acceptFrom []netip.Prefix
	logger     *log.Logger
}

func (s *server) handle(ctx context.Context, client net.Conn) {
	defer client.Close()

	ip, ok := remoteIP(client.RemoteAddr())
	if !ok || !allowedSource(ip, s.acceptFrom) {
		s.logger.Printf("reject %s: source not allowed by --accept-from", client.RemoteAddr())
		return
	}

	_ = client.SetDeadline(time.Now().Add(headerReadTimeout))
	header, err := readProxyV2UDPHeader(client)
	if err != nil {
		s.logger.Printf("reject %s: %v", client.RemoteAddr(), err)
		return
	}
	_ = client.SetDeadline(time.Time{})

	dialer := net.Dialer{Timeout: dialTimeout}
	backend, err := dialer.DialContext(ctx, "tcp", s.target)
	if err != nil {
		s.logger.Printf("dial %s for %s: %v", s.target, client.RemoteAddr(), err)
		return
	}
	defer backend.Close()

	if _, err := backend.Write(header); err != nil {
		s.logger.Printf("write PROXY header to %s for %s: %v", s.target, client.RemoteAddr(), err)
		return
	}

	errCh := make(chan error, 2)
	go func() {
		_, err := io.Copy(backend, client)
		closeWrite(backend)
		errCh <- err
	}()
	go func() {
		_, err := io.Copy(client, backend)
		closeWrite(client)
		errCh <- err
	}()

	firstErr := <-errCh
	if firstErr != nil {
		_ = client.Close()
		_ = backend.Close()
	} else {
		timer := time.AfterFunc(halfCloseTimeout, func() {
			_ = client.Close()
			_ = backend.Close()
		})
		<-errCh
		timer.Stop()
		return
	}
	<-errCh
}

func closeWrite(conn net.Conn) {
	if cw, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

func serve(ctx context.Context, ln net.Listener, srv *server) error {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	var backoff time.Duration
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				if backoff == 0 {
					backoff = 5 * time.Millisecond
				} else {
					backoff *= 2
					if backoff > time.Second {
						backoff = time.Second
					}
				}
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					return nil
				case <-timer.C:
				}
				continue
			}
			return err
		}
		backoff = 0
		go srv.handle(ctx, conn)
	}
}

func run(ctx context.Context, logger *log.Logger, cfg config) error {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", listenAddress)
	if err != nil {
		return err
	}
	defer ln.Close()

	allowed := make([]string, 0, len(cfg.acceptFrom))
	for _, prefix := range cfg.acceptFrom {
		allowed = append(allowed, prefix.String())
	}
	logger.Printf("listening on %s, forwarding to %s, accepting from %s",
		listenAddress, cfg.forwardTo, strings.Join(allowed, ","))

	srv := &server{target: cfg.forwardTo, acceptFrom: cfg.acceptFrom, logger: logger}
	return serve(ctx, ln, srv)
}

func main() {
	logger := log.New(os.Stderr, "proxyprotov2udp-to-tcp: ", log.LstdFlags)
	cfg, err := parseArgs(os.Args[1:])
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			usage(os.Stdout)
			return
		}
		fmt.Fprintf(os.Stderr, "proxyprotov2udp-to-tcp: %v\n", err)
		usage(os.Stderr)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, logger, cfg); err != nil {
		logger.Fatal(err)
	}
}
