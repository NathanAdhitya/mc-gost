package testutil

import (
	"testing"
	"time"
)

// defaultPollInterval is the delay between condition checks in WaitFor/Poll.
const defaultPollInterval = 5 * time.Millisecond

// WaitFor polls cond until it returns true or timeout elapses, then fails t.
func WaitFor(t testing.TB, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	if !Poll(timeout, cond) {
		t.Fatalf("timed out waiting for %s", what)
	}
}

// Poll calls cond until it returns true or timeout elapses. It returns whether
// cond became true.
func Poll(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(defaultPollInterval)
	}
}
