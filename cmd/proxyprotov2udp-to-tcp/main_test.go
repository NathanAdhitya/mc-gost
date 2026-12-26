package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"flag"
	"io"
	"log"
	"net"
	"net/netip"
	"reflect"
	"testing"
	"time"
)

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		wantTarget  string
		wantAllowed []string
		wantErr     bool
	}{
		{
			name:        "example configuration",
			args:        []string{"--forward-to", "192.168.20.1", "--accept-from", "192.168.100.0/24,192.168.99.3/32,192.168.88.1"},
			wantTarget:  "192.168.20.1:25565",
			wantAllowed: []string{"192.168.100.0/24", "192.168.99.3/32", "192.168.88.1/32"},
		},
		{
			name:        "explicit port and whitespace",
			args:        []string{"--forward-to", "mc-router.lan:25566", "--accept-from", " 10.0.0.0/8 , 10.1.2.3 "},
			wantTarget:  "mc-router.lan:25566",
			wantAllowed: []string{"10.0.0.0/8", "10.1.2.3/32"},
		},
		{
			name:        "ipv6",
			args:        []string{"--forward-to", "2001:db8::1", "--accept-from", "2001:db8::/32,::1"},
			wantTarget:  "[2001:db8::1]:25565",
			wantAllowed: []string{"2001:db8::/32", "::1/128"},
		},
		{
			name:        "bracketed ipv6",
			args:        []string{"--forward-to", "[2001:db8::1]", "--accept-from", "::1"},
			wantTarget:  "[2001:db8::1]:25565",
			wantAllowed: []string{"::1/128"},
		},
		{name: "missing forward-to", args: []string{"--accept-from", "10.0.0.1"}, wantErr: true},
		{name: "missing accept-from", args: []string{"--forward-to", "192.168.20.1"}, wantErr: true},
		{name: "unknown flag", args: []string{"--forward-to", "192.168.20.1", "--accept-from", "10.0.0.1", "--listen", ":25566"}, wantErr: true},
		{name: "positional argument", args: []string{"--forward-to", "192.168.20.1", "--accept-from", "10.0.0.1", "extra"}, wantErr: true},
		{name: "invalid accept entry", args: []string{"--forward-to", "192.168.20.1", "--accept-from", "192.168.100.0/24,bad"}, wantErr: true},
		{name: "empty accept entry", args: []string{"--forward-to", "192.168.20.1", "--accept-from", "192.168.100.0/24,"}, wantErr: true},
		{name: "invalid forward port", args: []string{"--forward-to", "192.168.20.1:70000", "--accept-from", "10.0.0.1"}, wantErr: true},
		{name: "missing forward port", args: []string{"--forward-to", "192.168.20.1:", "--accept-from", "10.0.0.1"}, wantErr: true},
		{name: "url instead of target", args: []string{"--forward-to", "tcp://192.168.20.1", "--accept-from", "10.0.0.1"}, wantErr: true},
		{name: "ipv4 mapped cidr rejected", args: []string{"--forward-to", "192.168.20.1", "--accept-from", "::ffff:10.0.0.0/104"}, wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg, err := parseArgs(test.args)
			if test.wantErr {
				if err == nil {
					t.Fatalf("parseArgs(%q) succeeded, want error", test.args)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseArgs(%q): %v", test.args, err)
			}
			if cfg.forwardTo != test.wantTarget {
				t.Fatalf("forwardTo = %q, want %q", cfg.forwardTo, test.wantTarget)
			}
			var allowed []string
			for _, prefix := range cfg.acceptFrom {
				allowed = append(allowed, prefix.String())
			}
			if !reflect.DeepEqual(allowed, test.wantAllowed) {
				t.Fatalf("acceptFrom = %v, want %v", allowed, test.wantAllowed)
			}
		})
	}
}

func TestParseArgsHelp(t *testing.T) {
	_, err := parseArgs([]string{"--help"})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("parseArgs(--help) error = %v, want flag.ErrHelp", err)
	}
}

func TestAllowedSource(t *testing.T) {
	prefixes, err := parseAcceptFrom("192.168.100.0/24,192.168.99.3/32,192.168.88.1,2001:db8::/32")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		ip   string
		want bool
	}{
		{"192.168.100.1", true},
		{"192.168.100.255", true},
		{"192.168.101.1", false},
		{"192.168.99.3", true},
		{"192.168.99.4", false},
		{"192.168.88.1", true},
		{"192.168.88.2", false},
		{"::ffff:192.168.99.3", true},
		{"2001:db8::1234", true},
		{"2001:db9::1", false},
		{"10.0.0.1", false},
	}
	for _, test := range tests {
		addr, err := netip.ParseAddr(test.ip)
		if err != nil {
			t.Fatal(err)
		}
		if got := allowedSource(addr, prefixes); got != test.want {
			t.Errorf("allowedSource(%s) = %v, want %v", test.ip, got, test.want)
		}
	}
	if allowedSource(netip.Addr{}, prefixes) {
		t.Fatal("invalid address must not be allowed")
	}
}

func proxyHeaderV2(family, proto byte, payload []byte) []byte {
	header := make([]byte, proxyV2FixedLen+len(payload))
	copy(header, proxyV2Signature[:])
	header[12] = 0x21 // version 2, PROXY command
	header[13] = family<<4 | proto
	binary.BigEndian.PutUint16(header[14:16], uint16(len(payload)))
	copy(header[proxyV2FixedLen:], payload)
	return header
}

func ipv4Payload() []byte {
	payload := make([]byte, 12)
	copy(payload[0:4], net.IPv4(104, 28, 247, 132).To4())
	copy(payload[4:8], net.IPv4zero.To4())
	binary.BigEndian.PutUint16(payload[8:10], 13091)
	binary.BigEndian.PutUint16(payload[10:12], 8443)
	return payload
}

func ipv6Payload() []byte {
	return ipv6PayloadFor("2001:db8::1", "2001:db8::2")
}

func ipv6PayloadFor(src, dst string) []byte {
	payload := make([]byte, 36)
	copy(payload[0:16], net.ParseIP(src).To16())
	copy(payload[16:32], net.ParseIP(dst).To16())
	binary.BigEndian.PutUint16(payload[32:34], 12345)
	binary.BigEndian.PutUint16(payload[34:36], 8443)
	return payload
}

func TestReadProxyV2UDPHeader(t *testing.T) {
	udpV4 := proxyHeaderV2(0x01, 0x02, ipv4Payload())
	wantV4 := append([]byte(nil), udpV4...)
	wantV4[13] = 0x11

	udpV6 := proxyHeaderV2(0x02, 0x02, ipv6Payload())
	wantV6 := append([]byte(nil), udpV6...)
	wantV6[13] = 0x21

	mappedV6Dst := proxyHeaderV2(0x02, 0x02, ipv6PayloadFor("2001:db8::1", "::ffff:0.0.0.0"))
	wantMappedV6Dst := proxyHeaderV2(0x02, 0x01, ipv6PayloadFor("2001:db8::1", "::"))

	mappedV6OtherDst := proxyHeaderV2(0x02, 0x02, ipv6PayloadFor("2001:db8::1", "::ffff:192.0.2.1"))
	wantMappedV6OtherDst := proxyHeaderV2(0x02, 0x01, ipv6PayloadFor("2001:db8::1", "::"))

	mappedV6Src := proxyHeaderV2(0x02, 0x02, ipv6PayloadFor("::ffff:192.0.2.1", "::ffff:0.0.0.0"))
	wantMappedV6Src := append([]byte(nil), mappedV6Src...)
	wantMappedV6Src[13] = 0x21

	tcpV4 := proxyHeaderV2(0x01, 0x01, ipv4Payload())

	badMagic := append([]byte(nil), udpV4...)
	badMagic[0] = 0xFF

	badVersion := append([]byte(nil), udpV4...)
	badVersion[12] = 0x11

	localCommand := append([]byte(nil), udpV4...)
	localCommand[12] = 0x20

	badFamily := append([]byte(nil), udpV4...)
	badFamily[13] = 0x32 // AF_UNIX + DGRAM

	unspecifiedProto := append([]byte(nil), udpV4...)
	unspecifiedProto[13] = 0x10

	shortPayload := proxyHeaderV2(0x01, 0x02, make([]byte, 4))

	tooLong := make([]byte, proxyV2FixedLen)
	copy(tooLong, proxyV2Signature[:])
	tooLong[12] = 0x21
	tooLong[13] = 0x12
	binary.BigEndian.PutUint16(tooLong[14:16], 4096)

	tests := []struct {
		name    string
		input   []byte
		want    []byte
		wantErr bool
	}{
		{name: "udp v4 becomes tcp v4", input: udpV4, want: wantV4},
		{name: "udp v6 becomes tcp v6", input: udpV6, want: wantV6},
		{name: "v6 mapped v4 dst becomes v6 unspecified", input: mappedV6Dst, want: wantMappedV6Dst},
		{name: "v6 mapped dst becomes v6 unspecified", input: mappedV6OtherDst, want: wantMappedV6OtherDst},
		{name: "mapped v4 source keeps dst", input: mappedV6Src, want: wantMappedV6Src},
		{name: "tcp v4 unchanged", input: tcpV4, want: tcpV4},
		{name: "bad signature", input: badMagic, wantErr: true},
		{name: "bad version", input: badVersion, wantErr: true},
		{name: "local command", input: localCommand, wantErr: true},
		{name: "unsupported family", input: badFamily, wantErr: true},
		{name: "unsupported transport", input: unspecifiedProto, wantErr: true},
		{name: "payload too short", input: shortPayload, wantErr: true},
		{name: "header too long", input: tooLong, wantErr: true},
		{name: "truncated prefix", input: udpV4[:10], wantErr: true},
		{name: "truncated payload", input: udpV4[:20], wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := readProxyV2UDPHeader(bytes.NewReader(test.input))
			if test.wantErr {
				if err == nil {
					t.Fatal("readProxyV2UDPHeader succeeded, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("readProxyV2UDPHeader: %v", err)
			}
			if !bytes.Equal(got, test.want) {
				t.Fatalf("header = %x, want %x", got, test.want)
			}
		})
	}
}

type backendResult struct {
	header []byte
	data   string
	err    error
}

func startTestServer(t *testing.T, allow, target string) (net.Listener, func()) {
	t.Helper()
	prefixes, err := parseAcceptFrom(allow)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv := &server{target: target, acceptFrom: prefixes, logger: log.New(io.Discard, "", 0)}
	done := make(chan error, 1)
	go func() { done <- serve(ctx, ln, srv) }()
	cleanup := func() {
		cancel()
		_ = ln.Close()
		<-done
	}
	return ln, cleanup
}

func TestServerRewritesAndForwards(t *testing.T) {
	backendLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer backendLn.Close()

	received := make(chan backendResult, 1)
	go func() {
		conn, err := backendLn.Accept()
		if err != nil {
			received <- backendResult{err: err}
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		header := make([]byte, 28)
		if _, err := io.ReadFull(conn, header); err != nil {
			received <- backendResult{err: err}
			return
		}
		data := make([]byte, 5)
		if _, err := io.ReadFull(conn, data); err != nil {
			received <- backendResult{err: err}
			return
		}
		received <- backendResult{header: header, data: string(data)}
		_, _ = conn.Write([]byte("pong"))
	}()

	appLn, cleanup := startTestServer(t, "127.0.0.0/8", backendLn.Addr().String())
	defer cleanup()

	client, err := net.DialTimeout("tcp", appLn.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))

	header := proxyHeaderV2(0x01, 0x02, ipv4Payload())
	if _, err := client.Write(append(header, []byte("hello")...)); err != nil {
		t.Fatal(err)
	}
	response := make([]byte, 4)
	if _, err := io.ReadFull(client, response); err != nil {
		t.Fatalf("read response: %v", err)
	}
	if string(response) != "pong" {
		t.Fatalf("response = %q, want pong", response)
	}

	select {
	case result := <-received:
		if result.err != nil {
			t.Fatalf("backend: %v", result.err)
		}
		if result.header[13] != 0x11 {
			t.Fatalf("backend PROXY transport byte = %#x, want 0x11", result.header[13])
		}
		if !bytes.Equal(result.header[16:], ipv4Payload()) {
			t.Fatalf("backend address block = %x, want %x", result.header[16:], ipv4Payload())
		}
		if result.data != "hello" {
			t.Fatalf("backend data = %q, want hello", result.data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for backend")
	}
}

func TestServerRejectsDisallowedSource(t *testing.T) {
	backendLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer backendLn.Close()

	appLn, cleanup := startTestServer(t, "10.0.0.0/8", backendLn.Addr().String())
	defer cleanup()

	client, err := net.DialTimeout("tcp", appLn.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(2 * time.Second))

	header := proxyHeaderV2(0x01, 0x02, ipv4Payload())
	if _, err := client.Write(header); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(client, make([]byte, 1)); err == nil {
		t.Fatal("expected connection to close for disallowed source")
	}

	_ = backendLn.(*net.TCPListener).SetDeadline(time.Now().Add(150 * time.Millisecond))
	if conn, err := backendLn.Accept(); err == nil {
		_ = conn.Close()
		t.Fatal("disallowed source reached the backend")
	}
}
