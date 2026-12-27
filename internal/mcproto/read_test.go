package mcproto

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
)

// frame prefixes a packet payload with its VarInt frame length.
func frame(payload []byte) []byte {
	return append(AppendVarInt(nil, int32(len(payload))), payload...)
}

// modernPayload builds the handshake packet payload without the frame length.
func modernPayload(packetID, protocol, hostLen int32, host []byte, port uint16, nextState int32) []byte {
	b := AppendVarInt(nil, packetID)
	b = AppendVarInt(b, protocol)
	b = AppendVarInt(b, hostLen)
	b = append(b, host...)
	b = append(b, byte(port>>8), byte(port))
	return AppendVarInt(b, nextState)
}

// modernFrame builds a complete modern handshake frame.
func modernFrame(protocol int32, host string, port uint16, nextState int32) []byte {
	return frame(modernPayload(0, protocol, int32(len(host)), []byte(host), port, nextState))
}

func appendBE16(b []byte, v int) []byte {
	return append(b, byte(v>>8), byte(v))
}

func appendBE32(b []byte, v int32) []byte {
	u := uint32(v)
	return append(b, byte(u>>24), byte(u>>16), byte(u>>8), byte(u))
}

func appendUTF16(b []byte, units []uint16) []byte {
	for _, u := range units {
		b = append(b, byte(u>>8), byte(u))
	}
	return b
}

// legacyBuild and legacyPingBytes intentionally stay local to package mcproto:
// the shared internal/testutil fixtures import mcproto, so using them from
// these same-package tests would create an import cycle.

// legacyBuild builds a 1.6 ping from raw UTF-16 code units.
func legacyBuild(channel, host []uint16, protocol byte, port int32) []byte {
	b := []byte{0xfe, 0x01, 0xfa}
	b = appendBE16(b, len(channel))
	b = appendUTF16(b, channel)
	b = append(b, protocol)
	b = appendBE16(b, len(host))
	b = appendUTF16(b, host)
	return appendBE32(b, port)
}

// legacyPingBytes builds a 1.6 ping for host.
func legacyPingBytes(protocol byte, host string, port int32) []byte {
	return legacyBuild(
		utf16.Encode([]rune(legacyChannel)),
		utf16.Encode([]rune(host)),
		protocol,
		port,
	)
}

func readData(data []byte) (*Handshake, error) {
	hs, _, err := readHandshake(bufio.NewReader(bytes.NewReader(data)), false)
	return hs, err
}

func readDataWithRaw(data []byte) (*Handshake, []byte, error) {
	return ReadWithRaw(bufio.NewReader(bytes.NewReader(data)))
}

// longHost builds a 26.4 host of exactly n bytes whose primary name routes.
func longHost(n int) string {
	const prefix = "mc.example.com?_pad="
	return prefix + strings.Repeat("a", n-len(prefix))
}

func TestReadProtocolVersions(t *testing.T) {
	versions := []int32{5, 47, 340, 754, 758, 760, 763, 770, 778}
	for _, version := range versions {
		t.Run("proto_"+strconv.Itoa(int(version)), func(t *testing.T) {
			frame := modernFrame(version, "mc.example.com", 25565, 2)
			got, err := readData(frame)
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			want := Handshake{
				ProtocolVersion: version,
				RawHost:         "mc.example.com",
				RoutingHost:     "mc.example.com",
				Port:            25565,
				NextState:       2,
			}
			if *got != want {
				t.Fatalf("got %+v, want %+v", *got, want)
			}
			gotRaw, raw, err := readDataWithRaw(frame)
			if err != nil {
				t.Fatalf("ReadWithRaw: %v", err)
			}
			if *gotRaw != *got || !bytes.Equal(raw, frame) {
				t.Fatalf("ReadWithRaw = %+v raw=%x, want %+v raw=%x", *gotRaw, raw, *got, frame)
			}
		})
	}
}

func TestReadModern(t *testing.T) {
	padHost := longHost(MaxHost)
	if len(padHost) != MaxHost {
		t.Fatalf("fixture length %d, want %d", len(padHost), MaxHost)
	}

	tests := []struct {
		name  string
		frame []byte
		want  Handshake
	}{
		{
			name:  "status",
			frame: modernFrame(778, "mc.example.com", 25565, 1),
			want:  Handshake{778, "mc.example.com", "mc.example.com", "", 25565, 1, false},
		},
		{
			name:  "login",
			frame: modernFrame(763, "mc.example.com", 25565, 2),
			want:  Handshake{763, "mc.example.com", "mc.example.com", "", 25565, 2, false},
		},
		{
			name:  "transfer",
			frame: modernFrame(778, "mc.example.com", 25565, 3),
			want:  Handshake{778, "mc.example.com", "mc.example.com", "", 25565, 3, false},
		},
		{
			name:  "unknown next state forwarded",
			frame: modernFrame(778, "mc.example.com", 25565, 7),
			want:  Handshake{778, "mc.example.com", "mc.example.com", "", 25565, 7, false},
		},
		{
			name:  "zero next state forwarded",
			frame: modernFrame(778, "mc.example.com", 25565, 0),
			want:  Handshake{778, "mc.example.com", "mc.example.com", "", 25565, 0, false},
		},
		{
			name:  "negative protocol accepted",
			frame: modernFrame(-1, "mc.example.com", 25565, 2),
			want:  Handshake{-1, "mc.example.com", "mc.example.com", "", 25565, 2, false},
		},
		{
			name:  "high protocol accepted",
			frame: modernFrame(0x7fffffff, "mc.example.com", 25565, 2),
			want:  Handshake{0x7fffffff, "mc.example.com", "mc.example.com", "", 25565, 2, false},
		},
		{
			name:  "zero port",
			frame: modernFrame(778, "mc.example.com", 0, 2),
			want:  Handshake{778, "mc.example.com", "mc.example.com", "", 0, 2, false},
		},
		{
			name:  "max port",
			frame: modernFrame(778, "mc.example.com", 65535, 2),
			want:  Handshake{778, "mc.example.com", "mc.example.com", "", 65535, 2, false},
		},
		{
			name:  "26.4 properties",
			frame: modernFrame(778, "mc.example.com?_id=abc&_o=alt.example.com", 25565, 2),
			want:  Handshake{778, "mc.example.com?_id=abc&_o=alt.example.com", "mc.example.com", "alt.example.com", 25565, 2, false},
		},
		{
			name:  "26.4 cross-site _o ignored",
			frame: modernFrame(778, "mc.example.com?_o=example.net", 25565, 1),
			want:  Handshake{778, "mc.example.com?_o=example.net", "mc.example.com", "", 25565, 1, false},
		},
		{
			name:  "id at host",
			frame: modernFrame(770, "abc@mc.example.com", 25565, 2),
			want:  Handshake{770, "abc@mc.example.com", "mc.example.com", "", 25565, 2, false},
		},
		{
			name:  "trailing dot",
			frame: modernFrame(47, "mc.example.com.", 25565, 2),
			want:  Handshake{47, "mc.example.com.", "mc.example.com", "", 25565, 2, false},
		},
		{
			name:  "uppercase",
			frame: modernFrame(5, "MC.Example.COM", 25565, 2),
			want:  Handshake{5, "MC.Example.COM", "mc.example.com", "", 25565, 2, false},
		},
		{
			name:  "idn",
			frame: modernFrame(754, "münchen.example.com", 25565, 2),
			want:  Handshake{754, "münchen.example.com", "xn--mnchen-3ya.example.com", "", 25565, 2, false},
		},
		{
			name:  "forge fml",
			frame: modernFrame(5, "mc.example.com\x00FML\x00", 25565, 2),
			want:  Handshake{5, "mc.example.com\x00FML\x00", "mc.example.com", "", 25565, 2, false},
		},
		{
			name:  "forge fml2",
			frame: modernFrame(340, "mc.example.com\x00FML2\x00", 25565, 2),
			want:  Handshake{340, "mc.example.com\x00FML2\x00", "mc.example.com", "", 25565, 2, false},
		},
		{
			name:  "forge fml3",
			frame: modernFrame(763, "mc.example.com\x00FML3\x00", 25565, 2),
			want:  Handshake{763, "mc.example.com\x00FML3\x00", "mc.example.com", "", 25565, 2, false},
		},
		{
			name:  "lexforge",
			frame: modernFrame(763, "mc.example.com\x00FORGE", 25565, 2),
			want:  Handshake{763, "mc.example.com\x00FORGE", "mc.example.com", "", 25565, 2, false},
		},
		{
			name:  "neoforge no marker",
			frame: modernFrame(770, "neoforge.example.com", 25565, 2),
			want:  Handshake{770, "neoforge.example.com", "neoforge.example.com", "", 25565, 2, false},
		},
		{
			name:  "fabric no marker",
			frame: modernFrame(770, "fabric.example.com", 25565, 2),
			want:  Handshake{770, "fabric.example.com", "fabric.example.com", "", 25565, 2, false},
		},
		{
			name:  "bungee forwarded",
			frame: modernFrame(763, "mc.example.com\x00192.0.2.1\x00uuid\x00[]", 25565, 2),
			want:  Handshake{763, "mc.example.com\x00192.0.2.1\x00uuid\x00[]", "mc.example.com", "", 25565, 2, false},
		},
		{
			name:  "nul injection after host",
			frame: modernFrame(763, "mc.example.com\x00evil.example.net", 25565, 2),
			want:  Handshake{763, "mc.example.com\x00evil.example.net", "mc.example.com", "", 25565, 2, false},
		},
		{
			name:  "tcpshield suffix",
			frame: modernFrame(763, "mc.example.com///203.0.113.5:51234///1700000000///sig", 25565, 2),
			want:  Handshake{763, "mc.example.com///203.0.113.5:51234///1700000000///sig", "mc.example.com", "", 25565, 2, false},
		},
		{
			name:  "tcpshield leading",
			frame: modernFrame(763, "///mc.example.com///203.0.113.5:51234///sig", 25565, 2),
			want:  Handshake{763, "///mc.example.com///203.0.113.5:51234///sig", "mc.example.com", "", 25565, 2, false},
		},
		{
			name:  "1024 byte host",
			frame: modernFrame(778, padHost, 25565, 2),
			want:  Handshake{778, padHost, "mc.example.com", "", 25565, 2, false},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readData(tt.frame)
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if *got != tt.want {
				t.Fatalf("got %+v, want %+v", *got, tt.want)
			}
			gotRaw, raw, err := readDataWithRaw(tt.frame)
			if err != nil {
				t.Fatalf("ReadWithRaw: %v", err)
			}
			if *gotRaw != *got || !bytes.Equal(raw, tt.frame) {
				t.Fatalf("ReadWithRaw = %+v raw=%x, want %+v raw=%x", *gotRaw, raw, *got, tt.frame)
			}
		})
	}
}

func TestFrameLengthFE01IsNotLegacy(t *testing.T) {
	// A modern frame whose declared length is 254 starts with FE 01 (its
	// length VarInt), which is also the legacy prefix. The packet id 0x00
	// must disambiguate it.
	host := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 50) + ".com"
	data := modernFrame(763, host, 25565, 2)
	if len(data) != 256 || data[0] != 0xfe || data[1] != 0x01 || data[2] != 0x00 {
		t.Fatalf("fixture is %d bytes with prefix %x", len(data), data[:3])
	}
	got, err := readData(data)
	if err != nil {
		t.Fatalf("254-byte modern frame rejected as legacy: %v", err)
	}
	if got.RawHost != host || got.NextState != 2 {
		t.Fatalf("got %+v", got)
	}
	gotRaw, raw, err := readDataWithRaw(data)
	if err != nil {
		t.Fatalf("ReadWithRaw: %v", err)
	}
	if *gotRaw != *got || !bytes.Equal(raw, data) {
		t.Fatalf("ReadWithRaw = %+v raw=%x, want %+v raw=%x", *gotRaw, raw, *got, data)
	}
}

func TestReadModernErrors(t *testing.T) {
	valid := modernFrame(778, "mc.example.com", 25565, 2)
	extraInFrame := frame(append(modernPayload(0, 778, int32(len("mc.example.com")), []byte("mc.example.com"), 25565, 2), 0x00))

	// A frame at the size cap whose payload is padded inside the frame.
	padded := modernPayload(0, 778, int32(len("mc.example.com")), []byte("mc.example.com"), 25565, 2)
	padded = append(padded, make([]byte, MaxFrame-len(padded))...)

	tests := []struct {
		name string
		data []byte
	}{
		{"empty input", nil},
		{"zero frame length", []byte{0x00}},
		{"truncated frame length varint", []byte{0x80}},
		{"negative frame length", AppendVarInt(nil, -1)},
		{"frame length varint too long", []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0x01}},
		{"frame length above cap", AppendVarInt(nil, MaxFrame+1)},
		{"frame at cap with padding", frame(padded)},
		{"truncated frame", valid[:len(valid)-1]},
		{"truncated after packet id", frame([]byte{0x00})},
		{"packet id not zero", frame(modernPayload(1, 778, int32(len("mc.example.com")), []byte("mc.example.com"), 25565, 2))},
		{"extra bytes inside frame", extraInFrame},
		{"negative next state", modernFrame(778, "mc.example.com", 25565, -1)},
		{"negative host length", frame(modernPayload(0, 778, -1, nil, 25565, 2))},
		{"host length 1025", frame(modernPayload(0, 778, MaxHost+1, nil, 25565, 2))},
		{"host truncated", frame(modernPayload(0, 778, 10, []byte("ab"), 25565, 2))},
		{"missing port", frame(modernPayload(0, 778, 1, []byte("a"), 25565, 2)[:5])},
		{"missing next state", frame(modernPayload(0, 778, 1, []byte("a"), 25565, 2)[:7])},
		{"oversized next state varint", frame(append(modernPayload(0, 778, 1, []byte("a"), 25565, 2)[:7], 0xff, 0xff, 0xff, 0xff, 0xff))},
		{"invalid utf8 host", frame(modernPayload(0, 778, 2, []byte{0xff, 0xfe}, 25565, 2))},
		{"empty host", modernFrame(778, "", 25565, 2)},
		{"nul only host", modernFrame(778, "\x00mc.example.com", 25565, 2)},
		{"ip literal", modernFrame(778, "127.0.0.1", 25565, 2)},
		{"ipv6 literal", modernFrame(778, "[::1]", 25565, 2)},
		{"localhost", modernFrame(778, "localhost", 25565, 2)},
		{"embedded port", modernFrame(778, "mc.example.com:25565", 25565, 2)},
		{"space in host", modernFrame(778, "mc .example.com", 25565, 2)},
		{"1025 byte host", modernFrame(778, longHost(MaxHost+1), 25565, 2)},
		{"multibyte host within 1024 characters but over 1024 bytes", modernFrame(778, strings.Repeat("é", MaxHost/2+1), 25565, 2)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readData(tt.data)
			if err == nil {
				t.Fatalf("Read accepted input: %+v", *got)
			}
			if got != nil {
				t.Fatalf("Read returned handshake %+v with error %v", *got, err)
			}
		})
	}
}

func TestReadLegacy(t *testing.T) {
	tests := []struct {
		name  string
		frame []byte
		want  Handshake
	}{
		{
			name:  "1.6 ping",
			frame: legacyPingBytes(78, "mc.example.com", 25565),
			want:  Handshake{78, "mc.example.com", "mc.example.com", "", 25565, 1, true},
		},
		{
			name:  "trailing dot",
			frame: legacyPingBytes(74, "MC.Example.COM.", 25565),
			want:  Handshake{74, "MC.Example.COM.", "mc.example.com", "", 25565, 1, true},
		},
		{
			name:  "forge marker",
			frame: legacyPingBytes(78, "mc.example.com\x00FML\x00", 25565),
			want:  Handshake{78, "mc.example.com\x00FML\x00", "mc.example.com", "", 25565, 1, true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readData(tt.frame)
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if *got != tt.want {
				t.Fatalf("got %+v, want %+v", *got, tt.want)
			}
			gotRaw, raw, err := readDataWithRaw(tt.frame)
			if err != nil {
				t.Fatalf("ReadWithRaw: %v", err)
			}
			if *gotRaw != *got || !bytes.Equal(raw, tt.frame) {
				t.Fatalf("ReadWithRaw = %+v raw=%x, want %+v raw=%x", *gotRaw, raw, *got, tt.frame)
			}
		})
	}
}

func TestReadLegacyErrors(t *testing.T) {
	channel := utf16.Encode([]rune(legacyChannel))
	host := utf16.Encode([]rune("mc.example.com"))

	tests := []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"prefix only", []byte{0xfe}},
		{"old ping", []byte{0xfe, 0x01}},
		{"old ping payload", []byte{0xfe, 0x01, 0x01, 0x00}},
		{"missing ping marker", []byte{0xfe, 0x02, 0xfa}},
		{"short channel", legacyBuild(channel[:10], host, 78, 25565)},
		{"wrong channel", legacyBuild(utf16.Encode([]rune("MC|PingHosT")), host, 78, 25565)},
		{"oversized channel", []byte{0xfe, 0x01, 0xfa, 0xff, 0xff}},
		{"oversized host", legacyBuild(channel, utf16.Encode([]rune(strings.Repeat("a", maxLegacyHostUnits+1))), 78, 25565)},
		{"empty host", legacyBuild(channel, nil, 78, 25565)},
		{"ip literal host", legacyPingBytes(78, "127.0.0.1", 25565)},
		{"game port out of range", legacyPingBytes(78, "mc.example.com", 65536)},
		{"negative game port", legacyPingBytes(78, "mc.example.com", -1)},
		{"lone high surrogate", legacyBuild(channel, []uint16{0xd800, 0x0061}, 78, 25565)},
		{"lone low surrogate", legacyBuild(channel, []uint16{0xdc00}, 78, 25565)},
		{"high surrogate then bmp", legacyBuild(channel, []uint16{0xd800, 0x0041}, 78, 25565)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readData(tt.data)
			if err == nil {
				t.Fatalf("Read accepted input: %+v", *got)
			}
			if got != nil {
				t.Fatalf("Read returned handshake %+v with error %v", *got, err)
			}
		})
	}
}

func TestReadLegacyTruncation(t *testing.T) {
	data := legacyPingBytes(78, "mc.example.com", 25565)
	for i := 0; i < len(data); i++ {
		if _, err := readData(data[:i]); err == nil {
			t.Fatalf("accepted %d of %d legacy bytes", i, len(data))
		}
	}
}

func TestReadVarIntErrorsPreserveCause(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		want string
	}{
		{
			name: "frame length too long",
			data: []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0x01},
			want: "mcproto: frame length: VarInt longer than 5 bytes",
		},
		{
			name: "payload too long",
			data: frame([]byte{0x00, 0xff, 0xff, 0xff, 0xff, 0xff}),
			want: "mcproto: VarInt longer than 5 bytes",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := readData(tt.data)
			if !errors.Is(err, ErrVarIntTooLong) {
				t.Fatalf("error = %v, want ErrVarIntTooLong", err)
			}
			if got := err.Error(); got != tt.want {
				t.Errorf("error = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestReadConsumesOneMessage verifies that handshake parsing leaves bytes after
// the handshake untouched for the proxy to replay or forward.
func TestReadConsumesOneMessage(t *testing.T) {
	suffix := []byte("trailing bytes")

	for _, tt := range []struct {
		name string
		data []byte
	}{
		{"modern", append(modernFrame(778, "mc.example.com", 25565, 2), suffix...)},
		{"legacy", append(legacyPingBytes(78, "mc.example.com", 25565), suffix...)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			br := bufio.NewReader(bytes.NewReader(tt.data))
			if _, _, err := readHandshake(br, false); err != nil {
				t.Fatalf("readHandshake: %v", err)
			}
			rest, err := io.ReadAll(br)
			if err != nil {
				t.Fatalf("read rest: %v", err)
			}
			if !bytes.Equal(rest, suffix) {
				t.Fatalf("rest = %q, want %q", rest, suffix)
			}
		})
	}
}
