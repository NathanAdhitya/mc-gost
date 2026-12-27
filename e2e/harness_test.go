package e2e_test

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"

	"mc-gost/e2e/gostserver"
	"mc-gost/internal/config"
	"mc-gost/internal/discovery"
	"mc-gost/internal/gosttunnel"
	"mc-gost/internal/logging"
	"mc-gost/internal/proxy"
	"mc-gost/internal/security"
)

const (
	gameHost             = "mc.example.com"
	configHost           = "config.example.com"
	tunnelHost           = "tunnel.example.com"
	configPath           = "/config.json"
	defaultKey           = "e2e-kcp-key-0123456789"
	proxyHeaderSignature = "\r\n\r\n\x00\r\nQUIT\n"

	txtRecord = "gost=https://config.example.com/config.json;"

	// testStatusJSON is deliberately distinct from the synthetic first-ping
	// response so tests can prove the bytes came from the mock upstream.
	testStatusJSON = `{"version":{"name":"e2e-upstream","protocol":778},"players":{"max":20,"online":1},"description":{"text":"e2e upstream"}}`
)

// -----------------------------------------------------------------------------
// harness

type harnessOpts struct {
	// fixtureKey is the key the GOST fixture listens with.
	fixtureKey string
	// servedKey is the key written into the HTTPS config. It differs from
	// fixtureKey in the wrong-key test.
	servedKey string
	// blockConfigDial keeps the HTTPS config dial pending until the harness is
	// closed, which keeps the first-ping discovery in flight.
	blockConfigDial bool
	// upstreamTarget overrides the fixture forward target. The default is the
	// mock Minecraft upstream.
	upstreamTarget string
	// fixtureKeepAliveSeconds overrides the fixture listener's smux keepalive
	// interval so tests can attribute client keepalive traffic.
	fixtureKeepAliveSeconds int
	// trackClientPacketWrites records outbound UDP writes on the client's
	// base socket for keepalive assertions.
	trackClientPacketWrites bool

	dialTimeout   time.Duration
	streamTimeout time.Duration
	discTimeout   time.Duration
}

type harness struct {
	t         *testing.T
	cfg       config.Config
	servedKey string

	gost        *gostserver.Server
	fixturePort int
	fixtureUDP  *net.UDPAddr
	upstream    *mockUpstream
	configSrv   *httptest.Server
	configReqs  atomic.Int64
	dns         *dnsFixture
	disc        *discovery.Discoverer
	manager     *gosttunnel.Manager
	proxy       *proxy.Server
	log         *logging.Logger
	ring        *logging.Ring

	blockDial   bool
	dialStarted chan struct{}
	dialStart   sync.Once
	dialRelease chan struct{}
	dialOnce    sync.Once

	packetStats *packetStats
}

func newHarness(t *testing.T, opts harnessOpts) *harness {
	t.Helper()

	if opts.fixtureKey == "" {
		opts.fixtureKey = defaultKey
	}
	if opts.servedKey == "" {
		opts.servedKey = opts.fixtureKey
	}
	if opts.dialTimeout <= 0 {
		opts.dialTimeout = 2 * time.Second
	}
	if opts.streamTimeout <= 0 {
		opts.streamTimeout = 2 * time.Second
	}
	if opts.discTimeout <= 0 {
		opts.discTimeout = 3 * time.Second
	}

	h := &harness{
		t:           t,
		servedKey:   opts.servedKey,
		ring:        logging.NewRing(500),
		blockDial:   opts.blockConfigDial,
		dialStarted: make(chan struct{}),
		dialRelease: make(chan struct{}),
	}
	if opts.trackClientPacketWrites {
		h.packetStats = &packetStats{writesCh: make(chan struct{}, 1)}
	}
	h.log = logging.New(h.ring, nil)

	h.upstream = startMockUpstream(t)

	upstreamTarget := opts.upstreamTarget
	if upstreamTarget == "" {
		upstreamTarget = h.upstream.addr
	}

	fixtureCfg := baseConfig()
	fixtureCfg.Key = opts.fixtureKey
	var err error
	h.gost, err = gostserver.StartWithOptions(fixtureCfg, upstreamTarget, gostserver.Options{
		KeepAliveSeconds: opts.fixtureKeepAliveSeconds,
	})
	if err != nil {
		t.Fatalf("start GOST fixture: %v", err)
	}
	t.Cleanup(func() { _ = h.gost.Close() })
	h.fixturePort = mustPort(t, h.gost.Addr())
	h.fixtureUDP, err = net.ResolveUDPAddr("udp", h.gost.Addr())
	if err != nil {
		t.Fatalf("resolve fixture address: %v", err)
	}

	served := fixtureCfg
	served.Port = h.fixturePort
	served.Key = opts.servedKey

	body, err := json.Marshal(served)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	h.cfg, err = config.Parse(body)
	if err != nil {
		t.Fatalf("parse generated config: %v", err)
	}
	if h.cfg.Port != h.fixturePort {
		t.Fatalf("config port %d != fixture port %d", h.cfg.Port, h.fixturePort)
	}
	servedMeta := fixtureCfg
	servedMeta.Key = opts.servedKey
	if !reflect.DeepEqual(servedMeta.Metadata(), h.cfg.Metadata()) {
		t.Fatal("served config metadata does not match the fixture KCP parameters")
	}

	roots, leaf := newTestCertificate(t)
	h.configSrv = startConfigServer(t, body, leaf, &h.configReqs)

	h.dns = startDNS(t)
	configAddr := h.configSrv.Listener.Addr().String()

	h.disc = discovery.New(discovery.Options{
		Resolver:      newTestResolver(h.dns.addr),
		TLSRootCAs:    roots,
		Dial:          h.newConfigDial(configAddr),
		RatePerSecond: 1000,
	})

	h.manager = gosttunnel.New(gosttunnel.Options{
		Logger:        h.log,
		DialTimeout:   opts.dialTimeout,
		StreamTimeout: opts.streamTimeout,
		BaseDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			conn, err := net.DialUDP("udp", nil, h.fixtureUDP)
			if err != nil {
				return nil, err
			}
			base := security.WrapUDP(conn)
			if h.packetStats != nil {
				return &countingPacketConn{PacketConn: base, stats: h.packetStats}, nil
			}
			return base, nil
		},
	})
	t.Cleanup(h.closeManager)

	h.proxy = proxy.New(proxy.Options{
		ListenAddr:       "127.0.0.1:0",
		Logger:           h.log,
		Discovery:        h.disc,
		Tunnels:          h.manager,
		HandshakeTimeout: 3 * time.Second,
		DiscoveryTimeout: opts.discTimeout,
		// Keep throttling out of the E2E path; throttle behavior has dedicated
		// unit tests.
		StatusPerSecond:       1000,
		StatusBurst:           1000,
		GlobalStatusPerSecond: 1000,
		GlobalStatusBurst:     1000,
	})
	if err := h.proxy.Start(); err != nil {
		t.Fatalf("start proxy: %v", err)
	}
	t.Cleanup(func() { _ = h.proxy.Close() })

	if h.blockDial {
		t.Cleanup(h.releaseBlockedDial)
	}
	t.Cleanup(func() {
		if t.Failed() {
			for _, e := range h.ring.Entries() {
				t.Logf("log %s: %s", e.Level, e.Message)
			}
		}
	})
	return h
}

func baseConfig() config.Config {
	return config.Config{
		Version:    1,
		Host:       tunnelHost,
		Port:       443,
		Crypt:      "aes",
		Key:        defaultKey,
		NoComp:     true,
		SmuxVer:    1,
		Mode:       "fast",
		MTU:        1350,
		SndWnd:     1024,
		RcvWnd:     1024,
		NoDelay:    0,
		Interval:   30,
		Resend:     2,
		NC:         1,
		AckNoDelay: false,
		DSCP:       0,
	}
}

func (h *harness) closeManager() {
	if h.manager != nil {
		h.manager.Close()
	}
}

func (h *harness) releaseBlockedDial() {
	h.dialOnce.Do(func() { close(h.dialRelease) })
}

type packetStats struct {
	writes   atomic.Int64
	writesCh chan struct{}
}

func (s *packetStats) recordWrite() {
	s.writes.Add(1)
	select {
	case s.writesCh <- struct{}{}:
	default:
	}
}

type countingPacketConn struct {
	security.PacketConn
	stats *packetStats
}

func (c *countingPacketConn) Write(p []byte) (int, error) {
	n, err := c.PacketConn.Write(p)
	if n > 0 {
		c.stats.recordWrite()
	}
	return n, err
}

func (c *countingPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	n, err := c.PacketConn.WriteTo(p, addr)
	if n > 0 {
		c.stats.recordWrite()
	}
	return n, err
}

func (c *countingPacketConn) SetReadBuffer(n int) error {
	if sc, ok := c.PacketConn.(interface{ SetReadBuffer(int) error }); ok {
		return sc.SetReadBuffer(n)
	}
	return nil
}

func (c *countingPacketConn) SetWriteBuffer(n int) error {
	if sc, ok := c.PacketConn.(interface{ SetWriteBuffer(int) error }); ok {
		return sc.SetWriteBuffer(n)
	}
	return nil
}

// newConfigDial maps config.example.com:443 to the local TLS test server. The
// production dialer's public-IP filter is covered by unit tests.
func (h *harness) newConfigDial(target string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if h.blockDial {
			h.dialStart.Do(func() { close(h.dialStarted) })
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-h.dialRelease:
				return nil, errors.New("test config dial released")
			}
		}
		if addr != configHost+":443" {
			return nil, fmt.Errorf("unexpected config dial target %q", addr)
		}
		var d net.Dialer
		return d.DialContext(ctx, "tcp", target)
	}
}

func (h *harness) warmDiscovery(ctx context.Context) config.Config {
	h.t.Helper()
	cfg, err := h.disc.Get(ctx, gameHost, "")
	if err != nil {
		h.t.Fatalf("warm discovery: %v", err)
	}
	if cfg.Fingerprint() != h.cfg.Fingerprint() {
		h.t.Fatalf("discovered config differs from served config")
	}
	return cfg
}

func (h *harness) proxyAddr() string {
	h.t.Helper()
	addr := h.proxy.Snapshot().Listening
	if addr == "" {
		h.t.Fatal("proxy did not bind")
	}
	return addr
}

func (h *harness) dialProxy() net.Conn {
	h.t.Helper()
	conn, err := net.DialTimeout("tcp", h.proxyAddr(), 2*time.Second)
	if err != nil {
		h.t.Fatalf("dial proxy: %v", err)
	}
	return conn
}

func mustPort(t *testing.T, addr string) int {
	t.Helper()
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("split fixture address %q: %v", addr, err)
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		t.Fatalf("parse fixture port %q: %v", port, err)
	}
	return n
}

// -----------------------------------------------------------------------------
// DNS

type dnsFixture struct {
	server     *dns.Server
	addr       string
	txtQueries atomic.Int64
}

func startDNS(t *testing.T) *dnsFixture {
	t.Helper()
	d, err := newDNSFixture()
	if err != nil {
		t.Fatalf("listen DNS: %v", err)
	}
	t.Cleanup(d.Close)
	return d
}

func newDNSFixture() (*dnsFixture, error) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	d := &dnsFixture{addr: pc.LocalAddr().String()}
	d.server = &dns.Server{
		PacketConn: pc,
		Handler:    dns.HandlerFunc(d.serve),
	}
	go func() { _ = d.server.ActivateAndServe() }()
	return d, nil
}

func (d *dnsFixture) Close() {
	if d == nil || d.server == nil {
		return
	}
	_ = d.server.Shutdown()
}

func (d *dnsFixture) serve(w dns.ResponseWriter, req *dns.Msg) {
	m := new(dns.Msg)
	m.SetReply(req)
	m.Authoritative = true

	for _, q := range req.Question {
		name := strings.ToLower(strings.TrimSuffix(q.Name, "."))
		switch q.Qtype {
		case dns.TypeTXT:
			if name == gameHost {
				d.txtQueries.Add(1)
				m.Answer = append(m.Answer, &dns.TXT{
					Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 60},
					Txt: []string{txtRecord},
				})
			}
		case dns.TypeA:
			var ip string
			switch name {
			case gameHost:
				ip = "127.0.0.1"
			case configHost:
				ip = "198.51.100.10"
			case tunnelHost:
				// The fixture listens on loopback. KCP's read loop rejects
				// packets whose source does not match the resolved endpoint,
				// so the scripted endpoint must be the loopback address the
				// base dialer actually connects to.
				ip = "127.0.0.1"
			}
			if ip != "" {
				m.Answer = append(m.Answer, &dns.A{
					Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
					A:   net.ParseIP(ip).To4(),
				})
			}
		}
	}
	_ = w.WriteMsg(m)
}

func newTestResolver(dnsAddr string) *net.Resolver {
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "udp", dnsAddr)
		},
	}
}

// -----------------------------------------------------------------------------
// HTTPS config server and test CA

func startConfigServer(t *testing.T, body []byte, cert tls.Certificate, requests *atomic.Int64) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != configPath {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "max-age=60")
		_, _ = w.Write(body)
	}))
	srv.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func newTestCertificate(t *testing.T) (*x509.CertPool, tls.Certificate) {
	t.Helper()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "mc-gost e2e CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA certificate: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse CA certificate: %v", err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: configHost},
		DNSNames:     []string{configHost},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create leaf certificate: %v", err)
	}

	roots := x509.NewCertPool()
	roots.AddCert(caCert)
	return roots, tls.Certificate{
		Certificate: [][]byte{leafDER},
		PrivateKey:  leafKey,
		Leaf:        mustParseCert(t, leafDER),
	}
}

func mustParseCert(t *testing.T, der []byte) *x509.Certificate {
	t.Helper()
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	return cert
}

// -----------------------------------------------------------------------------
// mock Minecraft upstream

type proxyHeader struct {
	raw     []byte
	version byte
	command byte
	family  byte
	proto   byte
	srcIP   net.IP
	dstIP   net.IP
	srcPort int
	dstPort int
}

type upstreamConn struct {
	net.Conn
	header proxyHeader
}

type mockUpstream struct {
	ln      net.Listener
	addr    string
	conns   chan *upstreamConn
	errs    chan error
	accepts atomic.Int64
	done    chan struct{}

	closeOnce sync.Once
	mu        sync.Mutex
	live      map[net.Conn]struct{}
}

func startMockUpstream(t *testing.T) *mockUpstream {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock upstream: %v", err)
	}
	u := &mockUpstream{
		ln:    ln,
		addr:  ln.Addr().String(),
		conns: make(chan *upstreamConn, 8),
		errs:  make(chan error, 8),
		done:  make(chan struct{}),
		live:  make(map[net.Conn]struct{}),
	}
	go u.acceptLoop()
	t.Cleanup(u.Close)
	return u
}

func (u *mockUpstream) acceptLoop() {
	for {
		conn, err := u.ln.Accept()
		if err != nil {
			return
		}
		u.accepts.Add(1)
		u.mu.Lock()
		u.live[conn] = struct{}{}
		u.mu.Unlock()

		go func() {
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			hdr, err := readProxyHeader(conn)
			_ = conn.SetReadDeadline(time.Time{})
			if err != nil {
				_ = conn.Close()
				u.forget(conn)
				select {
				case u.errs <- err:
				default:
				}
				return
			}
			uc := &upstreamConn{Conn: conn, header: hdr}
			select {
			case u.conns <- uc:
			case <-u.done:
				_ = conn.Close()
				u.forget(conn)
			}
		}()
	}
}

func (u *mockUpstream) forget(conn net.Conn) {
	u.mu.Lock()
	delete(u.live, conn)
	u.mu.Unlock()
}

func (u *mockUpstream) next(t *testing.T, timeout time.Duration) *upstreamConn {
	t.Helper()
	select {
	case uc := <-u.conns:
		t.Cleanup(func() { _ = uc.Close() })
		return uc
	case err := <-u.errs:
		t.Fatalf("mock upstream: %v", err)
		return nil
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for upstream connection (accepts=%d)", u.accepts.Load())
		return nil
	}
}

func (u *mockUpstream) expectNoConn(t *testing.T, wait time.Duration) {
	t.Helper()
	select {
	case uc := <-u.conns:
		_ = uc.Close()
		t.Fatalf("unexpected upstream connection")
	case err := <-u.errs:
		t.Fatalf("mock upstream: %v", err)
	case <-time.After(wait):
	}
}

func (u *mockUpstream) Close() {
	u.closeOnce.Do(func() {
		close(u.done)
		_ = u.ln.Close()
		u.mu.Lock()
		conns := make([]net.Conn, 0, len(u.live))
		for conn := range u.live {
			conns = append(conns, conn)
		}
		u.mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
	})
}

// readProxyHeader reads and validates the fixed PROXY v2 header. KCP carries
// UDP addresses, so the expected transport protocol is UDPv4 (0x12).
func readProxyHeader(r io.Reader) (proxyHeader, error) {
	var h proxyHeader

	sig := make([]byte, len(proxyHeaderSignature))
	if _, err := io.ReadFull(r, sig); err != nil {
		return h, fmt.Errorf("read PROXY signature: %w", err)
	}
	h.raw = append(h.raw, sig...)
	if string(sig) != proxyHeaderSignature {
		return h, fmt.Errorf("PROXY signature = %q, want %q", sig, proxyHeaderSignature)
	}

	var fixed [4]byte
	if _, err := io.ReadFull(r, fixed[:]); err != nil {
		return h, fmt.Errorf("read PROXY fixed header: %w", err)
	}
	h.raw = append(h.raw, fixed[:]...)

	h.version = fixed[0] >> 4
	h.command = fixed[0] & 0x0f
	h.family = fixed[1] >> 4
	h.proto = fixed[1] & 0x0f
	length := int(binary.BigEndian.Uint16(fixed[2:]))
	if length < 12 || length > 256 {
		return h, fmt.Errorf("PROXY address length %d out of range", length)
	}

	addr := make([]byte, length)
	if _, err := io.ReadFull(r, addr); err != nil {
		return h, fmt.Errorf("read PROXY address block: %w", err)
	}
	h.raw = append(h.raw, addr...)

	if h.version != 2 || h.command != 1 {
		return h, fmt.Errorf("PROXY version/command = %#x/%#x, want 2/1", h.version, h.command)
	}
	if h.family != 1 || h.proto != 2 {
		return h, fmt.Errorf("PROXY family/proto = %#x/%#x, want IPv4/UDP", h.family, h.proto)
	}
	h.srcIP = net.IPv4(addr[0], addr[1], addr[2], addr[3])
	h.dstIP = net.IPv4(addr[4], addr[5], addr[6], addr[7])
	h.srcPort = int(binary.BigEndian.Uint16(addr[8:10]))
	h.dstPort = int(binary.BigEndian.Uint16(addr[10:12]))
	return h, nil
}

func (c *upstreamConn) readExact(t *testing.T, want []byte) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, len(want))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatalf("upstream read %d bytes: %v", len(want), err)
	}
	if string(got) != string(want) {
		t.Fatalf("upstream bytes differ:\n got %x\nwant %x", got, want)
	}
}

func (c *upstreamConn) writeAll(t *testing.T, b []byte) {
	t.Helper()
	_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write(b); err != nil {
		t.Fatalf("upstream write: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Minecraft client helpers (raw bytes only)

func appendVarInt(dst []byte, v int) []byte {
	u := uint32(v)
	for {
		b := byte(u & 0x7f)
		u >>= 7
		if u != 0 {
			b |= 0x80
		}
		dst = append(dst, b)
		if u == 0 {
			return dst
		}
	}
}

func frame(payload []byte) []byte {
	out := appendVarInt(nil, len(payload))
	return append(out, payload...)
}

func handshakeBytes(host string, protocol int32, nextState int32) []byte {
	payload := appendVarInt(nil, 0)
	payload = appendVarInt(payload, int(protocol))
	payload = appendVarInt(payload, len(host))
	payload = append(payload, host...)
	payload = append(payload, byte(25565>>8), byte(25565&0xff))
	payload = appendVarInt(payload, int(nextState))
	return frame(payload)
}

func statusRequestBytes() []byte {
	return frame([]byte{0x00})
}

func pingBytes() []byte {
	return frame([]byte{0x01, 1, 2, 3, 4, 5, 6, 7, 8})
}

func loginStartBytes(name string) []byte {
	payload := appendVarInt(nil, 0)
	payload = appendVarInt(payload, len(name))
	payload = append(payload, name...)
	return frame(payload)
}

func statusResponseBytes(body string) []byte {
	payload := appendVarInt(nil, 0)
	payload = appendVarInt(payload, len(body))
	payload = append(payload, body...)
	return frame(payload)
}

func readVarInt(r io.ByteReader) (int, error) {
	value := 0
	for i := 0; i < 5; i++ {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		value |= int(b&0x7f) << (7 * i)
		if b&0x80 == 0 {
			return value, nil
		}
	}
	return 0, errors.New("VarInt longer than 5 bytes")
}

func readFrame(t *testing.T, br *bufio.Reader) []byte {
	t.Helper()
	n, err := readVarInt(br)
	if err != nil {
		t.Fatalf("read frame length: %v", err)
	}
	if n <= 0 || n > 1<<16 {
		t.Fatalf("frame length %d out of range", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(br, buf); err != nil {
		t.Fatalf("read frame body: %v", err)
	}
	return buf
}

func writeAll(t *testing.T, w io.Writer, b []byte) {
	t.Helper()
	if err := writeBytes(w, b); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func writeBytes(w io.Writer, b []byte) error {
	if conn, ok := w.(net.Conn); ok {
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	}
	_, err := w.Write(b)
	return err
}
