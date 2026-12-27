package proxy

import (
	"fmt"
	"net"
	"sync"
	"unicode/utf8"

	"mc-gost/internal/config"
)

// statusState owns the snapshot-visible metadata, last error, and config
// warning deduplication state.
type statusState struct {
	mu       sync.Mutex
	lastHost string
	tunnel   string
	crypt    string
	mode     string
	mtu      int
	key      string
	lastErr  string
	warned   map[string]bool
}

func newStatusState() *statusState {
	return &statusState{warned: make(map[string]bool)}
}

func (st *statusState) setHost(host string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.lastHost = host
}

func (st *statusState) setTunnel(cfg config.Config) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.tunnel = net.JoinHostPort(cfg.Host, fmt.Sprint(cfg.Port))
	mode := cfg.Mode
	if mode == "" {
		mode = "default"
	}
	st.crypt, st.mode, st.mtu, st.key = cfg.Crypt, mode, cfg.MTU, config.RedactedKey(cfg.Key)
}

func (st *statusState) setLastError(msg string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.lastErr = truncate(msg, 512)
}

func (st *statusState) markWarned(host string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.warned[host] {
		return false
	}
	if len(st.warned) >= 1024 {
		clear(st.warned)
	}
	st.warned[host] = true
	return true
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n < 0 {
		n = 0
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}
