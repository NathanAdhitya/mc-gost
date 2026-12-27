package proxy

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"mc-gost/internal/config"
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

func TestLegacyPingWithoutCacheStartsDiscoveryAndCloses(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	disc := &fakeDiscovery{
		get: func(ctx context.Context, _, _ string) (config.Config, error) {
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-release:
				return config.Config{}, errors.New("discovery failed")
			case <-ctx.Done():
				return config.Config{}, ctx.Err()
			}
		},
	}
	tun := &fakeTunnels{queue: make(chan net.Conn, 1)}
	s := startTestServer(t, Options{Discovery: disc, Tunnels: tun})
	client := dialServer(t, s)
	defer client.Close()

	if _, err := client.Write(testutil.LegacyPing("mc.example.com", 25565)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("legacy ping did not start discovery")
	}
	_ = client.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 1)
	if n, err := client.Read(buf); err == nil || n != 0 {
		close(release)
		t.Fatalf("legacy ping without cache read n=%d err=%v, want immediate close without synthetic data", n, err)
	}
	if got := tun.dials.Load(); got != 0 {
		close(release)
		t.Fatalf("legacy ping without cache opened %d tunnel(s)", got)
	}
	close(release)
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
