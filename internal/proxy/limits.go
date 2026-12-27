package proxy

import (
	"sync"
	"time"
)

type domainLimit struct {
	sem  chan struct{}
	refs int
}

// limiter owns the global and per-domain connection semaphores.
type limiter struct {
	global         chan struct{}
	perDomainLimit int
	mu             sync.Mutex
	domains        map[string]*domainLimit
}

func newLimiter(globalLimit, perDomainLimit int) *limiter {
	return &limiter{
		global:         make(chan struct{}, globalLimit),
		perDomainLimit: perDomainLimit,
		domains:        make(map[string]*domainLimit),
	}
}

func (l *limiter) acquireGlobal() bool {
	select {
	case l.global <- struct{}{}:
		return true
	default:
		return false
	}
}

func (l *limiter) releaseGlobal() { <-l.global }

func (l *limiter) acquireDomain(host string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	d := l.domains[host]
	if d == nil {
		d = &domainLimit{sem: make(chan struct{}, l.perDomainLimit)}
		l.domains[host] = d
	}
	select {
	case d.sem <- struct{}{}:
		d.refs++
		return true
	default:
		return false
	}
}

func (l *limiter) releaseDomain(host string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	d := l.domains[host]
	if d == nil {
		return
	}
	select {
	case <-d.sem:
	default:
	}
	d.refs--
	if d.refs <= 0 {
		delete(l.domains, host)
	}
}

// statusThrottle owns the global status token bucket and bounded per-host
// status buckets.
type statusThrottle struct {
	mu        sync.Mutex
	perSecond float64
	burst     float64
	global    *bucket
	hosts     map[string]*bucket
}

func newStatusThrottle(perSecond, burst, globalPerSecond, globalBurst float64) *statusThrottle {
	return &statusThrottle{
		perSecond: perSecond,
		burst:     burst,
		global:    &bucket{rate: globalPerSecond, burst: globalBurst, tokens: globalBurst},
		hosts:     make(map[string]*bucket),
	}
}

func (t *statusThrottle) allow(host string) bool {
	now := time.Now()
	if !t.global.allow(now) {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	hb := t.hosts[host]
	if hb == nil {
		hb = &bucket{rate: t.perSecond, burst: t.burst, tokens: t.burst}
		if len(t.hosts) >= 1024 {
			clear(t.hosts)
		}
		t.hosts[host] = hb
	}
	return hb.allow(now)
}
