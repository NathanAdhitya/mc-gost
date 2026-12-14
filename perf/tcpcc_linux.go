//go:build linux

package perf

import (
	"fmt"
	"net"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func setTCPCC(conn net.Conn, cc string) error {
	if cc == "" {
		return nil
	}
	tc, ok := conn.(*net.TCPConn)
	if !ok {
		return fmt.Errorf("not a TCP connection")
	}
	raw, err := tc.SyscallConn()
	if err != nil {
		return err
	}
	var sockErr error
	if err := raw.Control(func(fd uintptr) {
		sockErr = unix.SetsockoptString(int(fd), unix.IPPROTO_TCP, unix.TCP_CONGESTION, cc)
	}); err != nil {
		return err
	}
	if sockErr != nil {
		return fmt.Errorf("%s: %w", cc, sockErr)
	}
	return nil
}

func validateTCPCC(cc string) error {
	body, err := os.ReadFile("/proc/sys/net/ipv4/tcp_available_congestion_control")
	if err != nil {
		return nil // Let the per-socket setsockopt produce the exact error.
	}
	available := strings.Fields(string(body))
	for _, name := range available {
		if name == cc {
			return nil
		}
	}
	return fmt.Errorf("TCP congestion control %q is not available (available: %s); load it with sudo modprobe tcp_%s",
		cc, strings.Join(available, " "), cc)
}
