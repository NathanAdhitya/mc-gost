package mcproto

import (
	"bufio"
	"bytes"
	"strings"
	"testing"
)

// FuzzReadWithRaw asserts that arbitrary input can never panic
// ReadWithRaw, that errors never return partial raw replay bytes, and that a
// successful parse returns exactly the consumed prefix, bounded by
// MaxHandshakeBytes.
func FuzzReadWithRaw(f *testing.F) {
	seeds := [][]byte{
		modernFrame(778, "mc.example.com", 25565, 1),
		modernFrame(5, "mc.example.com.", 25565, 2),
		modernFrame(778, longHost(MaxHost), 25565, 3),
		legacyPingBytes(78, "mc.example.com", 25565),
		{0xfe},
		{0xfe, 0x01},
		{0xfe, 0x01, 0xfa},
		{0x00},
		{0xff, 0xff, 0xff, 0xff, 0xff, 0x01},
		{},
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		h, raw, err := ReadWithRaw(bufio.NewReader(bytes.NewReader(data)))
		if err != nil {
			if h != nil || raw != nil {
				t.Fatalf("ReadWithRaw returned handshake=%+v raw=%x with error %v", h, raw, err)
			}
			return
		}
		if h == nil {
			t.Fatal("ReadWithRaw returned a nil handshake without an error")
		}
		if len(raw) == 0 || len(raw) > MaxHandshakeBytes {
			t.Fatalf("raw handshake length = %d, want 1..%d", len(raw), MaxHandshakeBytes)
		}
		if len(raw) > len(data) || !bytes.Equal(raw, data[:len(raw)]) {
			t.Fatalf("raw handshake = %x, want consumed prefix of input", raw)
		}
	})
}

// FuzzRead asserts that arbitrary input can never panic handshake parsing and
// that every successful parse retains a bounded amount of data: at most one
// MaxHost raw host plus one normalized routing result.
func FuzzRead(f *testing.F) {
	padded := longHost(MaxHost)
	seeds := [][]byte{
		modernFrame(778, "mc.example.com", 25565, 1),
		modernFrame(5, "mc.example.com.", 25565, 2),
		modernFrame(778, padded, 25565, 3),
		legacyPingBytes(78, "mc.example.com", 25565),
		{0xfe},
		{0xfe, 0x01},
		{0xfe, 0x01, 0xfa},
		{0x00},
		{0xff, 0xff, 0xff, 0xff, 0xff, 0x01},
		{},
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		h, _, err := readHandshake(bufio.NewReader(bytes.NewReader(data)), false)
		if err != nil {
			if h != nil {
				t.Fatalf("readHandshake returned handshake %+v with error %v", *h, err)
			}
			return
		}
		if h == nil {
			t.Fatal("readHandshake returned a nil handshake without an error")
		}
		if len(h.RawHost) > MaxHost {
			t.Fatalf("retained raw host of %d bytes, limit %d", len(h.RawHost), MaxHost)
		}
		if h.RoutingHost == "" {
			t.Fatalf("successful parse has empty routing host: %+v", *h)
		}
		if len(h.RoutingHost) > 253 {
			t.Fatalf("routing host of %d bytes, limit 253", len(h.RoutingHost))
		}
		if strings.TrimSpace(h.RoutingHost) != h.RoutingHost {
			t.Fatalf("routing host is not trimmed: %q", h.RoutingHost)
		}
		if h.Legacy {
			if h.NextState != 1 {
				t.Fatalf("legacy handshake next state = %d, want 1", h.NextState)
			}
			if len(h.RawHost) > maxLegacyHostUnits*3 {
				t.Fatalf("legacy raw host of %d bytes, limit %d", len(h.RawHost), maxLegacyHostUnits*3)
			}
		} else if h.NextState < 0 {
			t.Fatalf("modern handshake next state = %d", h.NextState)
		}
	})
}
