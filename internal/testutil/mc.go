// Package testutil contains shared helpers for Go tests. Only _test.go files
// may import it; it must never become a production dependency.
package testutil

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"testing"
	"unicode/utf16"

	"mc-gost/internal/mcproto"
)

const (
	defaultMinecraftPort uint16 = 25565
	legacyPingChannel           = "MC|PingHost"
	legacyPingProtocol          = 78
)

// Frame prefixes payload with a Minecraft VarInt frame length.
func Frame(payload []byte) []byte {
	framed := mcproto.AppendVarInt(nil, int32(len(payload)))
	return append(framed, payload...)
}

// Handshake builds a modern handshake frame for host, protocol version, and
// next state on the default Minecraft port.
func Handshake(host string, protocol, nextState int32) []byte {
	payload := mcproto.AppendVarInt(nil, 0)
	payload = mcproto.AppendVarInt(payload, protocol)
	payload = mcproto.AppendVarInt(payload, int32(len(host)))
	payload = append(payload, host...)
	payload = append(payload, byte(defaultMinecraftPort>>8), byte(defaultMinecraftPort&0xff))
	payload = mcproto.AppendVarInt(payload, nextState)
	return Frame(payload)
}

// StatusRequest returns a framed status request packet.
func StatusRequest() []byte {
	return Frame([]byte{0x00})
}

// LoginStart returns a framed login start packet for name.
func LoginStart(name string) []byte {
	payload := mcproto.AppendVarInt(nil, 0)
	payload = mcproto.AppendVarInt(payload, int32(len(name)))
	payload = append(payload, name...)
	return Frame(payload)
}

// PingPayload returns a fresh status ping payload.
func PingPayload() []byte {
	return []byte{0x01, 1, 2, 3, 4, 5, 6, 7, 8}
}

// Ping returns a framed status ping packet.
func Ping() []byte {
	return Frame(PingPayload())
}

// LegacyPing builds a 1.6 ping for host and port.
func LegacyPing(host string, port int32) []byte {
	channel := utf16.Encode([]rune(legacyPingChannel))
	name := utf16.Encode([]rune(host))
	b := []byte{0xfe, 0x01, 0xfa}
	b = binary.BigEndian.AppendUint16(b, uint16(len(channel)))
	for _, u := range channel {
		b = binary.BigEndian.AppendUint16(b, u)
	}
	b = append(b, legacyPingProtocol)
	b = binary.BigEndian.AppendUint16(b, uint16(len(name)))
	for _, u := range name {
		b = binary.BigEndian.AppendUint16(b, u)
	}
	return binary.BigEndian.AppendUint32(b, uint32(port))
}

// ReadFrame reads one Minecraft frame using the production bounded reader.
func ReadFrame(t testing.TB, br *bufio.Reader, max int) []byte {
	t.Helper()
	payload, err := mcproto.ReadFrame(br, max)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	return payload
}

// StatusResponseBody decodes a status response payload (packet ID 0x00 and a
// VarInt-length-prefixed JSON string). It returns the JSON body and the number
// of bytes consumed by the JSON length VarInt.
func StatusResponseBody(t testing.TB, payload []byte) ([]byte, int) {
	t.Helper()
	if len(payload) == 0 || payload[0] != 0x00 {
		t.Fatalf("status response payload = %x, want packet ID 0x00", payload)
	}
	r := bytes.NewReader(payload[1:])
	n, err := mcproto.ReadVarInt(r)
	if err != nil {
		t.Fatalf("read status JSON length: %v", err)
	}
	headerBytes := len(payload[1:]) - r.Len()
	if n <= 0 {
		t.Fatalf("status JSON length %d is not positive (payload %x)", n, payload)
	}
	if int(n) != r.Len() {
		t.Fatalf("status JSON length %d != body length %d (payload %x)", n, r.Len(), payload)
	}
	return payload[len(payload)-r.Len():], headerBytes
}
