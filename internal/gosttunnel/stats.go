package gosttunnel

import (
	"sort"
	"time"

	"github.com/xtaci/kcp-go/v5"
)

// Stats is a point-in-time snapshot of tunnel activity for the UI.
//
// KCP counters come from kcp-go's process-global SNMP collector. They are
// cumulative since process start and aggregate every KCP session in this
// process. kcp-go v5 does not expose per-session SNMP, and the GOST KCP
// dialer hides its smux/UDPSession behind a private map, so per-generation
// payload bytes and session state come from this Manager instead.
type Stats struct {
	Generations      int       `json:"generations"`
	Healthy          int       `json:"healthy"`
	Opening          int       `json:"opening"`
	Tainted          int       `json:"tainted"`
	ActiveStreams    int       `json:"activeStreams"`
	TotalStreams     uint64    `json:"totalStreams"`
	TotalGenerations uint64    `json:"totalGenerations"`
	Taints           uint64    `json:"taints"`
	DialAttempts     uint64    `json:"dialAttempts"`
	DialFailures     uint64    `json:"dialFailures"`
	LastDialMs       float64   `json:"lastDialMs"`
	AvgDialMs        float64   `json:"avgDialMs"`
	UpBytes          uint64    `json:"upBytes"`
	DownBytes        uint64    `json:"downBytes"`
	Sessions         []Session `json:"sessions"`
	KCP              KCPStats  `json:"kcp"`
}

// Session is one cached or draining KCP generation.
type Session struct {
	Generation uint64 `json:"generation"`
	Endpoint   string `json:"endpoint"`
	State      string `json:"state"`
	Streams    int64  `json:"streams"`
	UpBytes    uint64 `json:"upBytes"`
	DownBytes  uint64 `json:"downBytes"`
	AgeSeconds int64  `json:"ageSeconds"`
}

// KCPStats mirrors the subset of kcp.DefaultSnmp that is useful in the UI.
// BytesSent/BytesReceived are application bytes handed to KCP (after optional
// compression); OutBytes/InBytes are UDP wire bytes including KCP/FEC overhead.
type KCPStats struct {
	BytesSent        uint64 `json:"bytesSent"`
	BytesReceived    uint64 `json:"bytesReceived"`
	InBytes          uint64 `json:"inBytes"`
	OutBytes         uint64 `json:"outBytes"`
	InPkts           uint64 `json:"inPkts"`
	OutPkts          uint64 `json:"outPkts"`
	InSegs           uint64 `json:"inSegs"`
	OutSegs          uint64 `json:"outSegs"`
	RetransSegs      uint64 `json:"retransSegs"`
	FastRetransSegs  uint64 `json:"fastRetransSegs"`
	EarlyRetransSegs uint64 `json:"earlyRetransSegs"`
	LostSegs         uint64 `json:"lostSegs"`
	RepeatSegs       uint64 `json:"repeatSegs"`
	FECRecovered     uint64 `json:"fecRecovered"`
	FECErrs          uint64 `json:"fecErrs"`
	CurrEstab        uint64 `json:"currEstab"`
	ActiveOpens      uint64 `json:"activeOpens"`
	InErrs           uint64 `json:"inErrs"`
	KCPInErrors      uint64 `json:"kcpInErrors"`
	InCsumErrors     uint64 `json:"inCsumErrors"`
}

// Stats returns a snapshot of tunnel generations, payload bytes, and KCP
// counters. It is safe to call concurrently with Dial, Close, and Clear.
func (m *Manager) Stats() Stats {
	st := Stats{
		ActiveStreams: int(m.activeStreams.Load()),
		TotalStreams:  m.totalStreams.Load(),
		Taints:        m.taints.Load(),
		DialAttempts:  m.dialAttempts.Load(),
		DialFailures:  m.dialFailures.Load(),
		UpBytes:       m.upBytes.Load(),
		DownBytes:     m.downBytes.Load(),
		KCP:           kcpSnmp(),
	}
	if st.DialAttempts > 0 {
		st.LastDialMs = float64(m.lastDialNanos.Load()) / 1e6
		st.AvgDialMs = float64(m.dialNanos.Load()) / float64(st.DialAttempts) / 1e6
	}

	now := time.Now()
	m.mu.Lock()
	st.TotalGenerations = m.generation
	st.Generations = len(m.entries)
	sessions := make([]Session, 0, len(m.entries))
	for e := range m.entries {
		switch e.health {
		case healthHealthy:
			st.Healthy++
		case healthOpening:
			st.Opening++
		case healthTainted:
			st.Tainted++
		}
		var age int64
		if !e.created.IsZero() {
			age = int64(now.Sub(e.created).Seconds())
			if age < 0 {
				age = 0
			}
		}
		sessions = append(sessions, Session{
			Generation: e.generation,
			Endpoint:   e.endpoint,
			State:      e.health.String(),
			Streams:    e.activeStreams.Load(),
			UpBytes:    e.upBytes.Load(),
			DownBytes:  e.downBytes.Load(),
			AgeSeconds: age,
		})
	}
	m.mu.Unlock()

	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].Generation < sessions[j].Generation
	})
	st.Sessions = sessions
	return st
}

func kcpSnmp() KCPStats {
	return kcpStatsFrom(kcp.DefaultSnmp.Copy())
}

func kcpStatsFrom(s *kcp.Snmp) KCPStats {
	if s == nil {
		return KCPStats{}
	}
	return KCPStats{
		BytesSent:        s.BytesSent,
		BytesReceived:    s.BytesReceived,
		InBytes:          s.InBytes,
		OutBytes:         s.OutBytes,
		InPkts:           s.InPkts,
		OutPkts:          s.OutPkts,
		InSegs:           s.InSegs,
		OutSegs:          s.OutSegs,
		RetransSegs:      s.RetransSegs,
		FastRetransSegs:  s.FastRetransSegs,
		EarlyRetransSegs: s.EarlyRetransSegs,
		LostSegs:         s.LostSegs,
		RepeatSegs:       s.RepeatSegs,
		FECRecovered:     s.FECRecovered,
		FECErrs:          s.FECErrs,
		CurrEstab:        s.CurrEstab,
		ActiveOpens:      s.ActiveOpens,
		InErrs:           s.InErrs,
		KCPInErrors:      s.KCPInErrors,
		InCsumErrors:     s.InCsumErrors,
	}
}
