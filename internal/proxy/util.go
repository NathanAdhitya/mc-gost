package proxy

import (
	"fmt"
	"math"
	"sync"
	"time"
)

// buildReplay concatenates the exact consumed handshake bytes and an optional
// status-request frame into one bounded replay buffer.
func buildReplay(handshake, request []byte) ([]byte, error) {
	total := len(handshake) + len(request)
	if total > maxReplayBytes {
		return nil, fmt.Errorf("replay buffer %d bytes exceeds %d", total, maxReplayBytes)
	}
	replay := make([]byte, total)
	copy(replay, handshake)
	copy(replay[len(handshake):], request)
	return replay, nil
}

// bucket is a small token bucket. It is not a hot path.
type bucket struct {
	mu     sync.Mutex
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
}

func (b *bucket) allow(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.last.IsZero() {
		b.last = now
	}
	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens = math.Min(b.burst, b.tokens+elapsed*b.rate)
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
