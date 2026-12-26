package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/netip"
)

var proxyV2Signature = [...]byte{
	0x0D, 0x0A, 0x0D, 0x0A, 0x00, 0x0D, 0x0A, 0x51, 0x55, 0x49, 0x54, 0x0A,
}

const (
	proxyV2FixedLen = 16
	proxyV2MaxLen   = 4096
)

var errNotProxyV2 = errors.New("not a PROXY v2 header")

// readProxyV2UDPHeader reads a PROXY v2 header and rewrites its transport
// protocol from DGRAM (UDP) to STREAM (TCP). When the source address is IPv6,
// an IPv4-mapped IPv6 destination address (GOST turns the IPv6 wildcard local
// address into IPv4zero) is rewritten to the IPv6 unspecified address. TLVs,
// ports, and all other address bytes are preserved.
func readProxyV2UDPHeader(r io.Reader) ([]byte, error) {
	prefix := make([]byte, proxyV2FixedLen)
	if _, err := io.ReadFull(r, prefix); err != nil {
		return nil, fmt.Errorf("read PROXY v2 header prefix: %w", err)
	}
	if !bytes.Equal(prefix[:len(proxyV2Signature)], proxyV2Signature[:]) {
		return nil, errNotProxyV2
	}
	if version := prefix[12] >> 4; version != 2 {
		return nil, fmt.Errorf("unsupported PROXY protocol version %d", version)
	}
	if command := prefix[12] & 0x0F; command != 0x01 {
		return nil, fmt.Errorf("unsupported PROXY v2 command %d", command)
	}

	family := prefix[13] >> 4
	proto := prefix[13] & 0x0F

	var minPayloadLen int
	switch family {
	case 0x01: // AF_INET
		minPayloadLen = 12
	case 0x02: // AF_INET6
		minPayloadLen = 36
	default:
		return nil, fmt.Errorf("unsupported PROXY address family %d", family)
	}

	switch proto {
	case 0x01: // STREAM (TCP): already what we want
	case 0x02: // DGRAM (UDP): rewrite to STREAM
		prefix[13] = family<<4 | 0x01
	default:
		return nil, fmt.Errorf("unsupported PROXY transport protocol %d", proto)
	}

	payloadLen := int(binary.BigEndian.Uint16(prefix[14:16]))
	if payloadLen < minPayloadLen {
		return nil, fmt.Errorf("PROXY v2 payload length %d is smaller than the address block", payloadLen)
	}
	if proxyV2FixedLen+payloadLen > proxyV2MaxLen {
		return nil, fmt.Errorf("PROXY v2 header length %d exceeds limit", proxyV2FixedLen+payloadLen)
	}

	header := make([]byte, proxyV2FixedLen+payloadLen)
	copy(header, prefix)
	if _, err := io.ReadFull(r, header[proxyV2FixedLen:]); err != nil {
		return nil, fmt.Errorf("read PROXY v2 address block: %w", err)
	}
	if family == 0x02 {
		rewriteIPv6Destination(header[proxyV2FixedLen:])
	}
	return header, nil
}

// rewriteIPv6Destination turns an IPv4-mapped destination in an AF_INET6
// header into the IPv6 unspecified address when the source itself is IPv6.
func rewriteIPv6Destination(payload []byte) {
	src, ok := netip.AddrFromSlice(payload[:16])
	if !ok || !src.Is6() || src.Is4In6() {
		return
	}
	dst, ok := netip.AddrFromSlice(payload[16:32])
	if !ok || !dst.Is4In6() {
		return
	}
	clear(payload[16:32])
}
