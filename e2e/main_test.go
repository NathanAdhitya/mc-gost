package e2e_test

import (
	"fmt"
	"net"
	"os"
	"testing"
)

// TestMain gives the whole test binary a scripted resolver. GOST's KCP dialer
// resolves tunnel.example.com with net.ResolveUDPAddr before it calls the
// injected base dialer, and KCP's read loop then requires server packets to
// come from that resolved address. Pointing the process resolver at the
// scripted loopback DNS record makes this deterministic without global
// resolver swaps during individual tests. The server deliberately stays alive
// for the whole binary, and the resolver is not restored, so no write races
// with lingering KCP reader goroutines.
func TestMain(m *testing.M) {
	globalDNS, err := newDNSFixture()
	if err != nil {
		fmt.Fprintf(os.Stderr, "start global DNS fixture: %v\n", err)
		os.Exit(1)
	}
	net.DefaultResolver = newTestResolver(globalDNS.addr)
	code := m.Run()
	globalDNS.Close()
	os.Exit(code)
}
