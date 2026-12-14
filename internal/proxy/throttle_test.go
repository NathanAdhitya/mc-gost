package proxy

import (
	"bufio"
	"context"
	"sync/atomic"
	"testing"
	"time"

	"mc-gost/internal/config"
)

func TestStatusThrottleStopsDiscovery(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	disc := &fakeDiscovery{get: func(ctx context.Context, _, _ string) (config.Config, error) {
		calls.Add(1)
		select {
		case <-release:
			return config.Config{}, context.Canceled
		case <-ctx.Done():
			return config.Config{}, ctx.Err()
		}
	}}
	s := startTestServer(t, Options{
		Discovery:        disc,
		Tunnels:          &fakeTunnels{},
		HandshakeTimeout: 200 * time.Millisecond,
		StatusPerSecond:  0.001,
		StatusBurst:      1,
	})
	defer close(release)

	first := dialServer(t, s)
	br := bufio.NewReader(first)
	if _, err := first.Write(append(handshakeBytes("mc.example.com", 763, 1), statusRequestBytes()...)); err != nil {
		t.Fatal(err)
	}
	_ = readTestPacket(t, br)
	first.Close()
	waitFor(t, func() bool { return calls.Load() == 1 })

	second := dialServer(t, s)
	defer second.Close()
	if _, err := second.Write(handshakeBytes("mc.example.com", 763, 1)); err != nil {
		t.Fatal(err)
	}
	_ = second.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 1)
	if _, err := second.Read(buf); err == nil {
		t.Fatal("throttled status connection stayed open")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("discovery calls = %d, want 1", got)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
