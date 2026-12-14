//go:build !linux

package perf

import (
	"errors"
	"net"
)

func setTCPCC(net.Conn, string) error {
	return errors.New("TCP congestion control is only supported on Linux")
}

func validateTCPCC(string) error {
	return errors.New("TCP congestion control is only supported on Linux")
}
