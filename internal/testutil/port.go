package testutil

import (
	"net"
	"strconv"
	"testing"
)

// EphemeralPortAttempts bounds retries when releasing an ephemeral port and
// binding it in another goroutine or process can collide.
const EphemeralPortAttempts = 10

// FreeLoopbackAddr reserves and releases an ephemeral IPv4 loopback address.
func FreeLoopbackAddr(t testing.TB) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve loopback port: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("release loopback port: %v", err)
	}
	return addr
}

// FreeLoopbackPort reserves and releases an ephemeral IPv4 loopback TCP port.
func FreeLoopbackPort(t testing.TB) int {
	t.Helper()
	_, portStr, err := net.SplitHostPort(FreeLoopbackAddr(t))
	if err != nil {
		t.Fatalf("split loopback address: %v", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("parse loopback port: %v", err)
	}
	return port
}

// RetryFreeLoopbackPort invokes fn with a freshly reserved loopback port until
// fn returns nil or attempts are exhausted. It returns the successful port and
// fails t if every attempt fails.
func RetryFreeLoopbackPort(t testing.TB, what string, attempts int, fn func(port int) error) int {
	t.Helper()
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		port := FreeLoopbackPort(t)
		err := fn(port)
		if err == nil {
			return port
		}
		lastErr = err
	}
	t.Fatalf("%s after %d attempts: %v", what, attempts, lastErr)
	return 0
}
