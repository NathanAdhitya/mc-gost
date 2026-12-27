package proxy

import (
	"fmt"
	"net"
	"sync"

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

type statusView struct {
	lastHost string
	tunnel   string
	crypt    string
	mode     string
	mtu      int
	key      string
	lastErr  string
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

func (st *statusState) viewLocked() statusView {
	return statusView{
		lastHost: st.lastHost,
		tunnel:   st.tunnel,
		crypt:    st.crypt,
		mode:     st.mode,
		mtu:      st.mtu,
		key:      st.key,
		lastErr:  st.lastErr,
	}
}

func buildSnapshot(lc lifecycleView, tr trackerView, st statusView) Snapshot {
	state := "Waiting"
	switch {
	case lc.closed:
		state = "Stopped"
	case lc.bindErr != "":
		state = "Error"
	case !lc.started:
		state = "Starting"
	case lc.paused:
		state = "Paused"
	case tr.active > 0 && tr.connected > 0:
		state = "Connected"
	case tr.active > 0:
		state = "Connecting"
	}
	return Snapshot{
		State:     state,
		Listening: lc.listening,
		LastHost:  st.lastHost,
		Tunnel:    st.tunnel,
		Crypt:     st.crypt,
		Mode:      st.mode,
		MTU:       st.mtu,
		Key:       st.key,
		Active:    tr.active,
		LastError: st.lastErr,
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
