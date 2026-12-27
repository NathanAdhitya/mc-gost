package proxy

import (
	"net"
	"testing"

	"mc-gost/internal/testutil"
)

func TestLegacyPingForwardsCached(t *testing.T) {
	cfg := testConfig()
	disc := &fakeDiscovery{cached: &cfg}
	tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
	s := startTestServer(t, Options{Discovery: disc, Tunnels: tun})
	client := dialServer(t, s)
	defer client.Close()

	ping := testutil.LegacyPing("mc.example.com", 25565)
	if _, err := client.Write(ping); err != nil {
		t.Fatal(err)
	}
	upstream := waitTunnel(t, tun)
	readExact(t, upstream, ping)
}

func TestLegacyReplayWithReadAheadExactly(t *testing.T) {
	cfg := testConfig()
	disc := &fakeDiscovery{cached: &cfg}
	tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
	s := startTestServer(t, Options{Discovery: disc, Tunnels: tun})
	client := dialServer(t, s)
	defer client.Close()

	ping := testutil.LegacyPing("mc.example.com", 25565)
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

	ping := testutil.LegacyPing("mc.example.com", 25565)
	marker := []byte("legacy-read-ahead")
	all := append(append([]byte{}, ping...), marker...)
	writeFragmented(t, client, all)

	upstream := waitTunnel(t, tun)
	readExact(t, upstream, all)
	expectNoMoreData(t, upstream)
}
