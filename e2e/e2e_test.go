package e2e_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"mc-gost/internal/testutil"
)

// TestReferenceWireCodecMultiByteVarInt verifies the independent e2e codec
// encodes and decodes multi-byte frame and string lengths.
func TestReferenceWireCodecMultiByteVarInt(t *testing.T) {
	body := strings.Repeat("a", 300)
	payload := refStatusResponsePayload(body)
	if payload[1]&0x80 == 0 {
		t.Fatalf("status JSON length VarInt = %x, want multi-byte", payload[1:3])
	}
	frame := refStatusResponseBytes(body)
	if frame[0]&0x80 == 0 {
		t.Fatalf("frame length VarInt = %x, want multi-byte", frame[:2])
	}
	got := refReadFrame(t, bufio.NewReader(bytes.NewReader(frame)))
	if string(got) != string(payload) {
		t.Fatalf("decoded frame payload differs from encoded payload")
	}
	decoded := refDecodeStatusPayload(t, got)
	if string(decoded) != body {
		t.Fatalf("decoded status body differs")
	}
}

// TestStatusThroughTunnel is the primary happy path: a real DNS TXT lookup,
// TLS config fetch, GOST KCP forwarder, and mock Minecraft upstream. It asserts
// the exact PROXY v2 header, the verbatim handshake and status request, the
// upstream status response, and a follow-up ping/pong.
func TestStatusThroughTunnel(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.warmDiscovery(context.Background())

	conn := h.dialProxy()
	defer conn.Close()
	br := bufio.NewReader(conn)

	preamble := append(testutil.Handshake(gameHost, 778, 1), testutil.StatusRequest()...)
	writeAll(t, conn, preamble)

	uc := h.upstream.next(t, 5*time.Second)
	h.assertProxyHeader(t, uc)
	uc.readExact(t, preamble)

	uc.writeAll(t, refStatusResponseBytes(testStatusJSON))
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	got := refReadFrame(t, br)
	want := refStatusResponsePayload(testStatusJSON)
	if string(got) != string(want) {
		t.Fatalf("status payload differs:\n got %q\nwant %q", got, want)
	}

	// The ping is sent after the status response, so it travels through the
	// live pipe rather than the replayed handshake buffer.
	ping := testutil.Ping()
	writeAll(t, conn, ping)
	uc.readExact(t, ping)
	uc.writeAll(t, ping)

	gotPong := refReadFrame(t, br)
	wantPong := testutil.PingPayload()
	if string(gotPong) != string(wantPong) {
		t.Fatalf("pong payload = %x, want %x", gotPong, wantPong)
	}
}

// TestLoginReplay sends the login handshake and Login Start in one write and
// asserts the upstream receives the exact handshake bytes and Login Start.
func TestLoginReplay(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.warmDiscovery(context.Background())

	conn := h.dialProxy()
	defer conn.Close()
	br := bufio.NewReader(conn)

	// Send the handshake, Login Start, and a client marker in a single write.
	// The proxy's bufio reader will normally buffer the trailing bytes; they
	// must be replayed exactly once, not once from the handshake recorder and
	// again from the pipe.
	markerA := []byte("client-marker-A")
	preamble := append(testutil.Handshake(gameHost, 770, 2), testutil.LoginStart("E2EPlayer")...)
	preamble = append(preamble, markerA...)
	writeAll(t, conn, preamble)

	uc := h.upstream.next(t, 5*time.Second)
	h.assertProxyHeader(t, uc)
	uc.readExact(t, preamble)

	// A distinctive upstream response must be forwarded unchanged.
	response := []byte("login-ok\x00\x01")
	uc.writeAll(t, response)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, len(response))
	if _, err := io.ReadFull(br, got); err != nil {
		t.Fatalf("read login response: %v", err)
	}
	if string(got) != string(response) {
		t.Fatalf("login response = %x, want %x", got, response)
	}

	// A later marker must arrive without a duplicated copy of the read-ahead
	// bytes in front of it. This proves the replay is exact.
	markerB := []byte("client-marker-B")
	writeAll(t, conn, markerB)
	uc.readExact(t, markerB)
	uc.writeAll(t, markerB)
	gotBack := make([]byte, len(markerB))
	if _, err := io.ReadFull(br, gotBack); err != nil {
		t.Fatalf("read marker echo: %v", err)
	}
	if string(gotBack) != string(markerB) {
		t.Fatalf("marker echo = %q, want %q", gotBack, markerB)
	}
}

// TestTransferReplay covers next state 3 (transfer). The proxy must forward it
// exactly like a login connection.
func TestTransferReplay(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.warmDiscovery(context.Background())

	conn := h.dialProxy()
	defer conn.Close()
	br := bufio.NewReader(conn)

	preamble := append(testutil.Handshake(gameHost, 778, 3), testutil.LoginStart("TransferPlayer")...)
	writeAll(t, conn, preamble)

	uc := h.upstream.next(t, 5*time.Second)
	h.assertProxyHeader(t, uc)
	uc.readExact(t, preamble)

	response := []byte("transfer-ok")
	uc.writeAll(t, response)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, len(response))
	if _, err := io.ReadFull(br, got); err != nil {
		t.Fatalf("read transfer response: %v", err)
	}
	if string(got) != string(response) {
		t.Fatalf("transfer response = %x, want %x", got, response)
	}
}

// TestForgeMarkerPreserved verifies Forge NUL data is stripped for routing but
// the raw handshake bytes are replayed unchanged.
func TestForgeMarkerPreserved(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.warmDiscovery(context.Background())

	conn := h.dialProxy()
	defer conn.Close()
	br := bufio.NewReader(conn)

	// 763 is 1.20.1; the marker is a Forge 1.20+ FML3 suffix.
	rawHost := gameHost + "\x00FML3\x00"
	preamble := append(testutil.Handshake(rawHost, 763, 1), testutil.StatusRequest()...)
	writeAll(t, conn, preamble)

	uc := h.upstream.next(t, 5*time.Second)
	h.assertProxyHeader(t, uc)
	uc.readExact(t, preamble)

	uc.writeAll(t, refStatusResponseBytes(testStatusJSON))
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	got := refReadFrame(t, br)
	if len(got) == 0 || got[0] != 0x00 {
		t.Fatalf("status payload = %x", got)
	}
	if !strings.Contains(string(got), "e2e-upstream") {
		t.Fatalf("status payload did not come from the upstream: %q", got)
	}
}

// TestWrongKCPKey configures a key that the fixture does not use. The KCP
// listener rejects the client's encrypted datagrams at the CRC32 check, which
// is visible through kcp-go's process-global InCsumErrors counter. Waiting for
// that counter deterministically proves the handshake left the client through
// the wrong-key tunnel and was rejected, with no data and no upstream
// connection. It does not rely on the tunnel manager being closed.
func TestWrongKCPKey(t *testing.T) {
	h := newHarness(t, harnessOpts{
		fixtureKey:    "fixture-key-aaaaaaaaaaaa",
		servedKey:     "client-key-bbbbbbbbbbbb",
		dialTimeout:   500 * time.Millisecond,
		streamTimeout: 500 * time.Millisecond,
		discTimeout:   2 * time.Second,
	})
	cfg := h.warmDiscovery(context.Background())
	if cfg.Key != h.servedKey {
		t.Fatalf("served config key does not match the wrong-key test config")
	}

	baseCsum := h.manager.Stats().KCP.InCsumErrors
	conn := h.dialProxy()
	defer conn.Close()
	handshake := testutil.Handshake(gameHost, 763, 2)
	writeAll(t, conn, handshake)

	rejected := testutil.Poll(3*time.Second, func() bool {
		if got := h.upstream.accepts.Load(); got != 0 {
			t.Fatalf("wrong-key login reached the upstream (accepts=%d)", got)
		}
		return h.manager.Stats().KCP.InCsumErrors > baseCsum
	})
	if !rejected {
		t.Fatalf("fixture did not reject wrong-key packets: InCsumErrors=%d baseline=%d", h.manager.Stats().KCP.InCsumErrors, baseCsum)
	}

	st := h.manager.Stats()
	if st.Healthy != 1 || st.ActiveStreams != 1 || st.UpBytes != uint64(len(handshake)) {
		t.Fatalf("wrong-key tunnel stats = %+v, want one healthy stream with %d replayed bytes", st, len(handshake))
	}
	if st.DownBytes != 0 {
		t.Fatalf("wrong-key tunnel delivered %d bytes to the client", st.DownBytes)
	}
	if got := h.upstream.accepts.Load(); got != 0 {
		t.Fatalf("wrong-key login reached the upstream (accepts=%d)", got)
	}
	select {
	case uc := <-h.upstream.conns:
		_ = uc.Close()
		t.Fatal("wrong-key login produced an upstream connection")
	default:
	}
}

// TestKCPKeepAliveActive exercises the production client metadata keepalive
// path (cfg.Metadata() with keepalive=10s) end to end through KCP. The fixture
// listener's keepalive is raised to 30s for this test so its own NOP frames
// cannot account for client-side outbound writes within the observation window.
func TestKCPKeepAliveActive(t *testing.T) {
	h := newHarness(t, harnessOpts{
		fixtureKeepAliveSeconds: 30,
		trackClientPacketWrites: true,
	})
	h.warmDiscovery(context.Background())

	conn := h.dialProxy()
	defer conn.Close()
	br := bufio.NewReader(conn)
	preamble := append(testutil.Handshake(gameHost, 778, 1), testutil.StatusRequest()...)
	writeAll(t, conn, preamble)

	uc := h.upstream.next(t, 5*time.Second)
	h.assertProxyHeader(t, uc)
	uc.readExact(t, preamble)
	uc.writeAll(t, refStatusResponseBytes(testStatusJSON))
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	got := refReadFrame(t, br)
	if len(got) == 0 || got[0] != 0x00 || !strings.Contains(string(got), "e2e-upstream") {
		t.Fatalf("status payload = %q", got)
	}

	// Drain initial traffic notifications and wait for a client-side UDP write
	// after the session has been idle. The first production keepalive tick is
	// 10s; allowing 4-15s excludes trailing ACKs while staying bounded.
drain:
	for {
		select {
		case <-h.packetStats.writesCh:
		default:
			break drain
		}
	}
	start := time.Now()
	const (
		minIdle = 4 * time.Second
		timeout = 15 * time.Second
	)
	idleTimer := time.NewTimer(timeout)
	defer idleTimer.Stop()
	for {
		select {
		case <-h.packetStats.writesCh:
			if time.Since(start) >= minIdle {
				if st := h.manager.Stats(); st.Healthy != 1 || st.ActiveStreams != 1 {
					t.Fatalf("tunnel no longer healthy during keepalive observation: %+v", st)
				}
				return
			}
		case <-idleTimer.C:
			t.Fatalf("no client KCP keepalive packet observed within %s; writes=%d", timeout, h.packetStats.writes.Load())
		}
	}
}

// TestUpstreamDown starts with a live fixture, warms the config cache, then
// closes the fixture before the login. The KCP endpoint disappears, so the
// proxy must close the Minecraft connection without a synthetic response.
func TestUpstreamDown(t *testing.T) {
	h := newHarness(t, harnessOpts{
		dialTimeout:   500 * time.Millisecond,
		streamTimeout: 500 * time.Millisecond,
		discTimeout:   3 * time.Second,
	})
	h.warmDiscovery(context.Background())

	if err := h.gost.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}

	conn := h.dialProxy()
	defer conn.Close()
	writeAll(t, conn, testutil.Handshake(gameHost, 763, 2))

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var one [1]byte
	n, err := conn.Read(one[:])
	if n != 0 || err == nil {
		t.Fatalf("login to a closed fixture returned data (n=%d, err=%v)", n, err)
	}
	h.upstream.expectNoConn(t, 100*time.Millisecond)
}

// TestUpstreamTargetDown keeps the GOST fixture alive but points its fixed
// forward target at a listener that immediately closes every connection. The
// upstream path fails immediately, so the login stream must close without a
// synthetic response and without the mock upstream being contacted.
func TestUpstreamTargetDown(t *testing.T) {
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen dead upstream: %v", err)
	}
	t.Cleanup(func() { _ = dead.Close() })
	go func() {
		for {
			conn, err := dead.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()

	h := newHarness(t, harnessOpts{
		upstreamTarget: dead.Addr().String(),
		dialTimeout:    500 * time.Millisecond,
		streamTimeout:  500 * time.Millisecond,
		discTimeout:    3 * time.Second,
	})
	h.warmDiscovery(context.Background())

	conn := h.dialProxy()
	defer conn.Close()
	writeAll(t, conn, testutil.Handshake(gameHost, 763, 2))

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var one [1]byte
	n, err := conn.Read(one[:])
	if n != 0 || err == nil {
		t.Fatalf("login with a down upstream returned data (n=%d, err=%v)", n, err)
	}
	h.upstream.expectNoConn(t, 100*time.Millisecond)
}

// TestDiscoveryCacheTXTQueries asserts the E2E discovery path performs one TXT
// lookup for two Get calls, and performs a new lookup after Clear.
func TestDiscoveryCacheTXTQueries(t *testing.T) {
	h := newHarness(t, harnessOpts{})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	first, err := h.disc.Get(ctx, gameHost, "")
	if err != nil {
		t.Fatalf("first Get: %v", err)
	}
	second, err := h.disc.Get(ctx, gameHost, "")
	if err != nil {
		t.Fatalf("second Get: %v", err)
	}
	if first.Fingerprint() != second.Fingerprint() {
		t.Fatal("cached config differs from the first result")
	}
	if got := h.dns.txtQueries.Load(); got != 1 {
		t.Fatalf("TXT queries after two Gets = %d, want 1", got)
	}
	if got := h.configReqs.Load(); got != 1 {
		t.Fatalf("HTTPS config requests after two Gets = %d, want 1", got)
	}

	h.disc.Clear()
	third, err := h.disc.Get(ctx, gameHost, "")
	if err != nil {
		t.Fatalf("Get after Clear: %v", err)
	}
	if third.Fingerprint() != first.Fingerprint() {
		t.Fatal("config changed after Clear")
	}
	if got := h.dns.txtQueries.Load(); got != 2 {
		t.Fatalf("TXT queries after Clear = %d, want 2", got)
	}
	if got := h.configReqs.Load(); got != 2 {
		t.Fatalf("HTTPS config requests after Clear = %d, want 2", got)
	}
}

// TestShutdownWithActiveConnection closes the proxy and tunnel manager while a
// login stream is live. Both must return promptly.
func TestShutdownWithActiveConnection(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.warmDiscovery(context.Background())

	conn := h.dialProxy()
	defer conn.Close()
	preamble := append(testutil.Handshake(gameHost, 770, 2), testutil.LoginStart("ShutdownPlayer")...)
	writeAll(t, conn, preamble)

	uc := h.upstream.next(t, 5*time.Second)
	h.assertProxyHeader(t, uc)
	uc.readExact(t, preamble)

	start := time.Now()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = h.proxy.Close()
	}()
	go func() {
		defer wg.Done()
		h.manager.Close()
	}()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not return within 3s")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("shutdown took %v", elapsed)
	}

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var one [1]byte
	if n, err := conn.Read(one[:]); n != 0 || err == nil {
		t.Fatalf("active client connection survived shutdown (n=%d, err=%v)", n, err)
	}
}

// TestColdStatusSynthetic sends a first status ping while discovery is held in
// flight. The synthetic response must arrive immediately, the ping must be
// answered, the connection must close, and no upstream connection may be made.
func TestColdStatusSynthetic(t *testing.T) {
	h := newHarness(t, harnessOpts{
		blockConfigDial: true,
		discTimeout:     500 * time.Millisecond,
	})

	conn := h.dialProxy()
	defer conn.Close()
	br := bufio.NewReader(conn)

	writeAll(t, conn, append(testutil.Handshake(gameHost, 778, 1), testutil.StatusRequest()...))

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	payload := refReadFrame(t, br)
	body := refDecodeStatusPayload(t, payload)
	if len(body) > 4<<10 {
		t.Fatalf("synthetic status JSON is %d bytes, want <= %d", len(body), 4<<10)
	}
	var status struct {
		Version struct {
			Name     string `json:"name"`
			Protocol int32  `json:"protocol"`
		} `json:"version"`
		Players struct {
			Max    int `json:"max"`
			Online int `json:"online"`
		} `json:"players"`
		Description struct {
			Text string `json:"text"`
		} `json:"description"`
	}
	if err := json.Unmarshal(body, &status); err != nil {
		t.Fatalf("decode synthetic status: %v", err)
	}
	if status.Version.Name != "mc-gost" || status.Version.Protocol != 778 {
		t.Fatalf("synthetic version = %+v", status.Version)
	}
	if status.Players.Max != 0 || status.Players.Online != 0 {
		t.Fatalf("synthetic players = %+v", status.Players)
	}
	if !strings.Contains(status.Description.Text, "connecting") {
		t.Fatalf("synthetic description = %q", status.Description.Text)
	}

	select {
	case <-h.dialStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("discovery did not start while the synthetic response was served")
	}

	ping := testutil.Ping()
	writeAll(t, conn, ping)
	got := refReadFrame(t, br)
	wantPong := testutil.PingPayload()
	if string(got) != string(wantPong) {
		t.Fatalf("synthetic pong = %x, want %x", got, wantPong)
	}

	// The synthetic connection closes after the pong.
	var one [1]byte
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, err := br.Read(one[:]); n != 0 || err == nil {
		t.Fatalf("synthetic connection stayed open (n=%d, err=%v)", n, err)
	}

	// The held config fetch never produced a tunnel, so the upstream is idle.
	h.upstream.expectNoConn(t, 100*time.Millisecond)
	if got := h.upstream.accepts.Load(); got != 0 {
		t.Fatalf("upstream accepts during synthetic status = %d, want 0", got)
	}
}

// assertProxyHeader checks the PROXY v2 source address and the fixture
// destination address. readProxyHeader already validated signature, version,
// command, and IPv4/UDP family.
func (h *harness) assertProxyHeader(t *testing.T, uc *upstreamConn) {
	t.Helper()
	hdr := uc.header
	if !hdr.srcIP.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("PROXY source IP = %v, want 127.0.0.1", hdr.srcIP)
	}
	if hdr.srcPort <= 0 || hdr.srcPort > 65535 {
		t.Fatalf("PROXY source port = %d, want 1-65535", hdr.srcPort)
	}
	if !hdr.dstIP.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("PROXY destination IP = %v, want 127.0.0.1", hdr.dstIP)
	}
	if hdr.dstPort != h.fixturePort {
		t.Fatalf("PROXY destination port = %d, want fixture port %d", hdr.dstPort, h.fixturePort)
	}
}
