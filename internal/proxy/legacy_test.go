package proxy

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
	"unicode/utf16"
)

func TestLegacyPingForwardsCached(t *testing.T) {
	cfg := testConfig()
	disc := &fakeDiscovery{cached: &cfg}
	tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
	s := startTestServer(t, Options{Discovery: disc, Tunnels: tun})
	client := dialServer(t, s)
	defer client.Close()

	ping := legacyPing("mc.example.com", 25565)
	if _, err := client.Write(ping); err != nil {
		t.Fatal(err)
	}
	var upstream net.Conn
	select {
	case upstream = <-tun.queue:
	case <-time.After(2 * time.Second):
		t.Fatal("legacy ping did not reach the tunnel")
	}
	defer upstream.Close()
	got := make([]byte, len(ping))
	if _, err := io.ReadFull(upstream, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != string(ping) {
		t.Fatalf("legacy bytes differ:\n got %x\nwant %x", got, ping)
	}
}

func TestLegacyReplayWithReadAheadExactly(t *testing.T) {
	cfg := testConfig()
	disc := &fakeDiscovery{cached: &cfg}
	tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
	s := startTestServer(t, Options{Discovery: disc, Tunnels: tun})
	client := dialServer(t, s)
	defer client.Close()

	ping := legacyPing("mc.example.com", 25565)
	marker := []byte("legacy-single-write-read-ahead")
	all := append(append([]byte{}, ping...), marker...)
	if _, err := client.Write(all); err != nil {
		t.Fatal(err)
	}

	upstream := waitTunnel(t, tun)
	readExact(t, upstream, all)
	expectNoMoreData(t, upstream)
}

func TestLegacyReplayWithReadAheadAndFragmentedWrites(t *testing.T) {
	cfg := testConfig()
	disc := &fakeDiscovery{cached: &cfg}
	tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
	s := startTestServer(t, Options{Discovery: disc, Tunnels: tun})
	client := dialServer(t, s)
	defer client.Close()

	ping := legacyPing("mc.example.com", 25565)
	marker := []byte("legacy-read-ahead")
	all := append(append([]byte{}, ping...), marker...)
	writeFragmented(t, client, all)

	upstream := waitTunnel(t, tun)
	readExact(t, upstream, all)
	expectNoMoreData(t, upstream)
}

func legacyPing(host string, port uint16) []byte {
	channel := utf16.Encode([]rune("MC|PingHost"))
	name := utf16.Encode([]rune(host))
	b := []byte{0xfe, 0x01, 0xfa}
	b = binary.BigEndian.AppendUint16(b, uint16(len(channel)))
	for _, u := range channel {
		b = binary.BigEndian.AppendUint16(b, u)
	}
	b = append(b, 78)
	b = binary.BigEndian.AppendUint16(b, uint16(len(name)))
	for _, u := range name {
		b = binary.BigEndian.AppendUint16(b, u)
	}
	return binary.BigEndian.AppendUint32(b, uint32(port))
}
