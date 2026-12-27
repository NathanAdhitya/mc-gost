package proxy

import (
	"context"
	"sync"
	"time"

	"mc-gost/internal/logging"
)

// discoveryCoord coordinates background discovery singleflight state and a
// bounded recent-error map.
type discoveryCoord struct {
	mu          sync.Mutex
	discovering map[string]bool
	errs        map[string]error
	discovery   Discoverer
	timeout     time.Duration
	log         *logging.Logger
}

func newDiscoveryCoord(discovery Discoverer, timeout time.Duration, log *logging.Logger) *discoveryCoord {
	return &discoveryCoord{
		discovering: make(map[string]bool),
		errs:        make(map[string]error),
		discovery:   discovery,
		timeout:     timeout,
		log:         log,
	}
}

func (d *discoveryCoord) start(host, fallback string) {
	d.mu.Lock()
	if d.discovering[host] {
		d.mu.Unlock()
		return
	}
	d.discovering[host] = true
	d.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), d.timeout+5*time.Second)
		defer cancel()
		cfg, err := d.discovery.Get(ctx, host, fallback)
		d.mu.Lock()
		delete(d.discovering, host)
		if err != nil {
			if len(d.errs) >= 256 {
				clear(d.errs)
			}
			d.errs[host] = err
		} else {
			delete(d.errs, host)
		}
		d.mu.Unlock()
		if err != nil {
			d.log.Warnf("discovery for %s failed: %v", host, err)
		} else {
			d.log.Infof("discovery for %s: %s", host, cfg)
		}
	}()
}

func (d *discoveryCoord) recentError(host string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.errs[host]
}
