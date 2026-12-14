// Package mcproto parses exactly one Minecraft Java handshake so the proxy can
// route a connection. It is deliberately small and bounded: it never buffers
// more than one frame, never logs packet contents, and never rewrites the raw
// bytes the caller must replay upstream.
package mcproto

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"unicode/utf16"
	"unicode/utf8"

	"mc-gost/internal/security"
)

const (
	// MaxFrame is the largest handshake frame accepted, in bytes. It matches
	// the first-packet read limit in DESIGN.md section 6.1.
	MaxFrame = 4096
	// MaxHost is the largest handshake host string accepted, in bytes,
	// including Minecraft 26.4 query properties and forwarding data.
	MaxHost = 1024

	// maxVarIntBytes is the maximum Minecraft VarInt width.
	maxVarIntBytes = 5
	// maxLegacyHostUnits bounds a legacy 1.6 ping host in UTF-16 code units.
	maxLegacyHostUnits = 255
	// legacyPingPrefix starts a legacy 1.6 ping.
	legacyPingPrefix = 0xfe
	// legacyChannel is the 1.6 ping plugin channel.
	legacyChannel = "MC|PingHost"
)

var (
	errTruncated     = errors.New("mcproto: truncated handshake")
	errVarIntTooLong = errors.New("mcproto: VarInt longer than 5 bytes")
	errLegacyNoHost  = errors.New("mcproto: legacy ping has no host, cannot route")
)

// Handshake is the routing information extracted from one client handshake.
type Handshake struct {
	// ProtocolVersion is the client protocol version. Negative values are
	// preserved; Minecraft clients may send them.
	ProtocolVersion int32
	// RawHost is the host string exactly as sent by the client, up to MaxHost
	// bytes. It is preserved for diagnostics and must not be used for routing.
	RawHost string
	// RoutingHost is the normalized, validated primary hostname.
	RoutingHost string
	// FallbackHost is the normalized Minecraft 26.4 "_o" hostname when it
	// shares the primary's registrable domain, or empty otherwise.
	FallbackHost string
	// Port is the client's advertised server port.
	Port uint16
	// NextState is the client-requested state: 1 status, 2 login, 3 transfer.
	NextState int32
	// Legacy reports whether the handshake was a legacy 1.6 ping.
	Legacy bool
}

// Read consumes exactly one modern Minecraft handshake frame or one
// supported legacy 1.6 ping from br. It does not set deadlines and does
// not replay bytes; the proxy records the underlying connection.
func Read(br *bufio.Reader) (*Handshake, error) {
	// A legacy 1.6 ping always starts with FE 01 FA. A modern frame length
	// VarInt can also start with FE 01 (frame length 254), but its next byte
	// is the packet id 0x00, so requiring the third byte keeps 254-byte
	// modern handshakes routable.
	if head, _ := br.Peek(3); len(head) == 3 && head[0] == legacyPingPrefix && head[1] == 0x01 && head[2] == 0xfa {
		return readLegacy(br)
	}
	return readModern(br)
}

// readModern reads a VarInt length-prefixed packet frame and parses the
// handshake payload inside it.
func readModern(br *bufio.Reader) (*Handshake, error) {
	frameLen, err := readVarInt(br)
	if err != nil {
		return nil, fmt.Errorf("mcproto: frame length: %w", err)
	}
	if frameLen <= 0 {
		return nil, fmt.Errorf("mcproto: invalid frame length %d", frameLen)
	}
	if frameLen > MaxFrame {
		return nil, fmt.Errorf("mcproto: frame length %d exceeds %d", frameLen, MaxFrame)
	}

	// A stack buffer keeps the peak heap allocation per handshake tiny. Only
	// the returned strings survive this call.
	var frame [MaxFrame]byte
	body := frame[:frameLen]
	if _, err := io.ReadFull(br, body); err != nil {
		return nil, fmt.Errorf("mcproto: read frame: %w", err)
	}
	return parseModern(body)
}

func parseModern(body []byte) (*Handshake, error) {
	p := payload{buf: body}

	packetID, err := p.varInt()
	if err != nil {
		return nil, err
	}
	if packetID != 0 {
		return nil, fmt.Errorf("mcproto: unexpected packet id %d", packetID)
	}

	protocolVersion, err := p.varInt()
	if err != nil {
		return nil, err
	}

	hostLen, err := p.varInt()
	if err != nil {
		return nil, err
	}
	if hostLen < 0 {
		return nil, fmt.Errorf("mcproto: negative host length %d", hostLen)
	}
	if hostLen > MaxHost {
		return nil, fmt.Errorf("mcproto: host length %d exceeds %d", hostLen, MaxHost)
	}
	hostBytes, err := p.bytes(int(hostLen))
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(hostBytes) {
		return nil, errors.New("mcproto: host is not valid UTF-8")
	}

	port, err := p.uint16()
	if err != nil {
		return nil, err
	}
	nextState, err := p.varInt()
	if err != nil {
		return nil, err
	}
	if nextState < 0 {
		return nil, fmt.Errorf("mcproto: negative next state %d", nextState)
	}
	if left := p.remaining(); left != 0 {
		return nil, fmt.Errorf("mcproto: %d extra bytes in handshake frame", left)
	}

	rawHost := string(hostBytes)
	route, err := security.ParseHost(rawHost)
	if err != nil {
		// The raw host is untrusted input; keep it out of error text so it
		// cannot leak into logs or the UI.
		return nil, fmt.Errorf("mcproto: handshake host rejected: %w", err)
	}
	return &Handshake{
		ProtocolVersion: protocolVersion,
		RawHost:         rawHost,
		RoutingHost:     route.Name,
		FallbackHost:    route.Fallback,
		Port:            port,
		NextState:       nextState,
	}, nil
}

// readVarInt decodes one Minecraft VarInt (at most 5 bytes).
func readVarInt(r io.ByteReader) (int32, error) {
	var value uint32
	for i := 0; i < maxVarIntBytes; i++ {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		value |= uint32(b&0x7f) << (7 * i)
		if b&0x80 == 0 {
			return int32(value), nil
		}
	}
	return 0, errVarIntTooLong
}

// readLegacy parses the 1.6 ping:
//
//	0xFE 0x01 0xFA <channel length:u16be> <channel:utf16be>
//	<protocol:u8> <host length:u16be> <host:utf16be> <port:i32be>
//
// Older FE pings carry no host and cannot be routed; they are errors.
func readLegacy(br *bufio.Reader) (*Handshake, error) {
	prefix, err := br.ReadByte()
	if err != nil {
		return nil, fmt.Errorf("mcproto: legacy ping: %w", err)
	}
	if prefix != legacyPingPrefix {
		return nil, fmt.Errorf("mcproto: legacy ping: unexpected prefix 0x%02x", prefix)
	}

	marker, err := br.ReadByte()
	if err != nil {
		return nil, fmt.Errorf("mcproto: legacy ping: %w", err)
	}
	if marker != 0x01 {
		return nil, errLegacyNoHost
	}

	marker, err = br.ReadByte()
	if err != nil {
		return nil, fmt.Errorf("mcproto: legacy ping: %w", err)
	}
	if marker != 0xfa {
		return nil, errLegacyNoHost
	}

	channel, err := readLegacyString(br, len(legacyChannel))
	if err != nil {
		return nil, err
	}
	if channel != legacyChannel {
		return nil, errors.New("mcproto: unexpected legacy ping channel")
	}

	protocol, err := br.ReadByte()
	if err != nil {
		return nil, fmt.Errorf("mcproto: legacy ping: %w", err)
	}

	host, err := readLegacyString(br, maxLegacyHostUnits)
	if err != nil {
		return nil, err
	}

	port, err := readBE32(br)
	if err != nil {
		return nil, err
	}
	if port < 0 || port > 0xffff {
		return nil, fmt.Errorf("mcproto: legacy ping port %d out of range", port)
	}

	route, err := security.ParseHost(host)
	if err != nil {
		return nil, fmt.Errorf("mcproto: handshake host rejected: %w", err)
	}
	return &Handshake{
		ProtocolVersion: int32(protocol),
		RawHost:         host,
		RoutingHost:     route.Name,
		FallbackHost:    route.Fallback,
		Port:            uint16(port),
		NextState:       1,
		Legacy:          true,
	}, nil
}

// readLegacyString reads a UTF-16BE string with a uint16 code-unit prefix.
// maxUnits must not exceed maxLegacyHostUnits.
func readLegacyString(br *bufio.Reader, maxUnits int) (string, error) {
	units, err := readBE16(br)
	if err != nil {
		return "", err
	}
	if int(units) > maxUnits {
		return "", fmt.Errorf("mcproto: legacy string length %d exceeds %d", units, maxUnits)
	}
	var buf [maxLegacyHostUnits * 2]byte
	n := int(units) * 2
	if _, err := io.ReadFull(br, buf[:n]); err != nil {
		return "", fmt.Errorf("mcproto: legacy string: %w", err)
	}
	return decodeUTF16BE(buf[:n])
}

func readBE16(br *bufio.Reader) (uint16, error) {
	var b [2]byte
	if _, err := io.ReadFull(br, b[:]); err != nil {
		return 0, fmt.Errorf("mcproto: legacy ping: %w", err)
	}
	return binary.BigEndian.Uint16(b[:]), nil
}

func readBE32(br *bufio.Reader) (int32, error) {
	var b [4]byte
	if _, err := io.ReadFull(br, b[:]); err != nil {
		return 0, fmt.Errorf("mcproto: legacy ping: %w", err)
	}
	return int32(binary.BigEndian.Uint32(b[:])), nil
}

// decodeUTF16BE converts bounded big-endian UTF-16 code units to a Go string
// and rejects unpaired surrogates instead of emitting U+FFFD.
func decodeUTF16BE(b []byte) (string, error) {
	if len(b)%2 != 0 {
		return "", errors.New("mcproto: odd UTF-16 byte length")
	}
	var units [maxLegacyHostUnits]uint16
	n := len(b) / 2
	if n > len(units) {
		return "", errors.New("mcproto: legacy string too long")
	}
	for i := 0; i < n; i++ {
		units[i] = binary.BigEndian.Uint16(b[i*2:])
	}
	for i := 0; i < n; i++ {
		u := units[i]
		if u < 0xd800 || u > 0xdfff {
			continue
		}
		if u >= 0xdc00 { // low surrogate without a preceding high surrogate
			return "", errors.New("mcproto: malformed UTF-16")
		}
		if i+1 >= n || units[i+1] < 0xdc00 || units[i+1] > 0xdfff {
			return "", errors.New("mcproto: malformed UTF-16")
		}
		i++
	}
	return string(utf16.Decode(units[:n])), nil
}

// payload is a bounded cursor over one handshake frame.
type payload struct {
	buf []byte
}

// varInt decodes one VarInt from the payload cursor.
func (p *payload) varInt() (int32, error) {
	return readVarInt(p)
}

// ReadByte implements io.ByteReader for the frame cursor.
func (p *payload) ReadByte() (byte, error) {
	if len(p.buf) == 0 {
		return 0, errTruncated
	}
	b := p.buf[0]
	p.buf = p.buf[1:]
	return b, nil
}

// bytes consumes exactly n bytes, or fails without advancing.
func (p *payload) bytes(n int) ([]byte, error) {
	if n < 0 || len(p.buf) < n {
		return nil, errTruncated
	}
	b := p.buf[:n]
	p.buf = p.buf[n:]
	return b, nil
}

func (p *payload) uint16() (uint16, error) {
	b, err := p.bytes(2)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(b), nil
}

func (p *payload) remaining() int {
	return len(p.buf)
}
