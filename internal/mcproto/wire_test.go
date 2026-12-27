package mcproto

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestVarIntRoundTrip(t *testing.T) {
	values := []int32{
		0, 1, 127, 128, 255, 300, 16383, 16384,
		2147483647, -1, -2147483648,
	}
	for _, want := range values {
		encoded := AppendVarInt(nil, want)
		if len(encoded) < 1 || len(encoded) > MaxVarIntBytes {
			t.Fatalf("AppendVarInt(%d) produced %d bytes", want, len(encoded))
		}
		got, err := ReadVarInt(bytes.NewReader(encoded))
		if err != nil {
			t.Fatalf("ReadVarInt(%x): %v", encoded, err)
		}
		if got != want {
			t.Fatalf("ReadVarInt(%x) = %d, want %d", encoded, got, want)
		}
	}

	if got := AppendVarInt(nil, -1); !bytes.Equal(got, []byte{0xff, 0xff, 0xff, 0xff, 0x0f}) {
		t.Fatalf("AppendVarInt(-1) = %x", got)
	}
	prefix := append([]byte("pre"), 0xaa)
	if got := AppendVarInt(prefix, 300); !bytes.Equal(got[:4], append([]byte("pre"), 0xaa)) {
		t.Fatalf("AppendVarInt clobbered dst prefix: %x", got)
	}
}

func TestReadVarIntErrors(t *testing.T) {
	if _, err := ReadVarInt(bytes.NewReader([]byte{0x80})); !errors.Is(err, io.EOF) {
		t.Fatalf("truncated VarInt error = %v, want EOF", err)
	}
	if _, err := ReadVarInt(bytes.NewReader([]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0x00})); !errors.Is(err, ErrVarIntTooLong) {
		t.Fatalf("overlong VarInt error = %v, want ErrVarIntTooLong", err)
	}
	// A five-byte encoding that terminates on the fifth byte is valid.
	got, err := ReadVarInt(bytes.NewReader(AppendVarInt(nil, -1)))
	if err != nil || got != -1 {
		t.Fatalf("five-byte VarInt = %d, %v", got, err)
	}
}

func TestReadFrameWithRaw(t *testing.T) {
	suffix := []byte("trailing")
	for _, payload := range [][]byte{
		{0x00},
		bytes.Repeat([]byte{0xab}, 64),
		bytes.Repeat([]byte{0xcd}, 300),
	} {
		data := append(frame(payload), suffix...)
		br := bufio.NewReader(bytes.NewReader(data))
		got, raw, err := ReadFrameWithRaw(br, len(payload)+10)
		if err != nil {
			t.Fatalf("ReadFrameWithRaw(len=%d): %v", len(payload), err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("payload = %x, want %x", got, payload)
		}
		if !bytes.Equal(raw, frame(payload)) {
			t.Fatalf("raw = %x, want %x", raw, frame(payload))
		}
		rest, err := io.ReadAll(br)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(rest, suffix) {
			t.Fatalf("rest = %q, want %q", rest, suffix)
		}

		br = bufio.NewReader(bytes.NewReader(frame(payload)))
		got, err = ReadFrame(br, len(payload))
		if err != nil {
			t.Fatalf("ReadFrame(len=%d): %v", len(payload), err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("ReadFrame payload = %x, want %x", got, payload)
		}
	}
}

func TestReadFrameErrors(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		max  int
	}{
		{"zero length", []byte{0x00}, 64},
		{"negative length", AppendVarInt(nil, -1), 64},
		{"varint too long", []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0x00}, 64},
		{"above max", frame(make([]byte, 5)), 4},
		{"zero max", frame([]byte{0x00}), 0},
		{"negative max", frame([]byte{0x00}), -1},
		{"truncated header", []byte{0x80}, 64},
		{"truncated body", []byte{0x05, 0x00}, 64},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			payload, raw, err := ReadFrameWithRaw(bufio.NewReader(bytes.NewReader(tc.data)), tc.max)
			if err == nil {
				t.Fatalf("ReadFrameWithRaw accepted %x", tc.data)
			}
			if payload != nil || raw != nil {
				t.Fatalf("error returned payload=%x raw=%x", payload, raw)
			}
		})
	}
}

type shortWriter struct {
	buf   bytes.Buffer
	chunk int
	calls int
}

func (w *shortWriter) Write(p []byte) (int, error) {
	w.calls++
	if len(p) > w.chunk {
		p = p[:w.chunk]
	}
	return w.buf.Write(p)
}

type zeroWriter struct{}

func (zeroWriter) Write([]byte) (int, error) { return 0, nil }

type failWriter struct {
	allow int
	err   error
}

func (w *failWriter) Write(p []byte) (int, error) {
	if w.allow <= 0 {
		return 0, w.err
	}
	if len(p) > w.allow {
		p = p[:w.allow]
	}
	w.allow -= len(p)
	return len(p), nil
}

func TestWriteAll(t *testing.T) {
	payload := []byte("all-of-these-bytes")
	var buf bytes.Buffer
	if err := WriteAll(&buf, payload); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf.Bytes(), payload) {
		t.Fatalf("WriteAll = %x, want %x", buf.Bytes(), payload)
	}

	short := &shortWriter{chunk: 2}
	if err := WriteAll(short, payload); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(short.buf.Bytes(), payload) {
		t.Fatalf("short WriteAll = %x, want %x", short.buf.Bytes(), payload)
	}
	if short.calls <= 1 {
		t.Fatalf("short writer calls = %d, want multiple", short.calls)
	}

	if err := WriteAll(zeroWriter{}, payload); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("zero progress error = %v, want io.ErrShortWrite", err)
	}
	if err := WriteAll(zeroWriter{}, nil); err != nil {
		t.Fatalf("empty WriteAll: %v", err)
	}

	sentinel := errors.New("write all failure")
	if err := WriteAll(&failWriter{allow: 3, err: sentinel}, payload); !errors.Is(err, sentinel) {
		t.Fatalf("write failure = %v, want sentinel", err)
	}
}

func TestWriteFrame(t *testing.T) {
	payload := []byte{0x00, 0x01, 0x02, 0x03}
	var buf bytes.Buffer
	if err := WriteFrame(&buf, payload); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf.Bytes(), frame(payload)) {
		t.Fatalf("WriteFrame = %x, want %x", buf.Bytes(), frame(payload))
	}

	short := &shortWriter{chunk: 1}
	if err := WriteFrame(short, payload); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(short.buf.Bytes(), frame(payload)) {
		t.Fatalf("short WriteFrame = %x, want %x", short.buf.Bytes(), frame(payload))
	}
	if short.calls <= 1 {
		t.Fatalf("short writer calls = %d, want multiple", short.calls)
	}

	if err := WriteFrame(zeroWriter{}, payload); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("zero progress error = %v, want io.ErrShortWrite", err)
	}

	sentinel := errors.New("write failure")
	if err := WriteFrame(&failWriter{allow: 2, err: sentinel}, payload); !errors.Is(err, sentinel) {
		t.Fatalf("write failure = %v, want sentinel", err)
	}
}

func TestReadWithRawModern(t *testing.T) {
	handshake := modernFrame(778, "mc.example.com", 25565, 2)
	suffix := []byte("read-ahead-bytes")
	br := bufio.NewReader(bytes.NewReader(append(append([]byte{}, handshake...), suffix...)))
	hs, raw, err := ReadWithRaw(br)
	if err != nil {
		t.Fatalf("ReadWithRaw: %v", err)
	}
	if hs.RoutingHost != "mc.example.com" || hs.NextState != 2 {
		t.Fatalf("handshake = %+v", *hs)
	}
	if !bytes.Equal(raw, handshake) {
		t.Fatalf("raw = %x, want %x", raw, handshake)
	}
	if len(raw) > MaxHandshakeBytes {
		t.Fatalf("raw length %d exceeds %d", len(raw), MaxHandshakeBytes)
	}
	rest, err := io.ReadAll(br)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rest, suffix) {
		t.Fatalf("rest = %q, want %q", rest, suffix)
	}
}

func TestReadWithRawLegacy(t *testing.T) {
	ping := legacyPingBytes(78, "mc.example.com", 25565)
	suffix := []byte("legacy-read-ahead")
	br := bufio.NewReader(bytes.NewReader(append(append([]byte{}, ping...), suffix...)))
	hs, raw, err := ReadWithRaw(br)
	if err != nil {
		t.Fatalf("ReadWithRaw: %v", err)
	}
	if !hs.Legacy || hs.RoutingHost != "mc.example.com" {
		t.Fatalf("handshake = %+v", *hs)
	}
	if !bytes.Equal(raw, ping) {
		t.Fatalf("raw = %x, want %x", raw, ping)
	}
	if len(raw) > MaxHandshakeBytes {
		t.Fatalf("raw length %d exceeds %d", len(raw), MaxHandshakeBytes)
	}
	rest, err := io.ReadAll(br)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rest, suffix) {
		t.Fatalf("rest = %q, want %q", rest, suffix)
	}
}

func TestReadWithRawErrorsReturnNoRaw(t *testing.T) {
	inputs := [][]byte{
		nil,
		{0x00},
		AppendVarInt(nil, -1),
		{0xff, 0xff, 0xff, 0xff, 0xff, 0x01},
		AppendVarInt(nil, MaxFrame+1),
		{0xfe, 0x01, 0xfa},
	}
	for _, data := range inputs {
		hs, raw, err := ReadWithRaw(bufio.NewReader(bytes.NewReader(data)))
		if err == nil {
			t.Fatalf("ReadWithRaw accepted %x", data)
		}
		if hs != nil || raw != nil {
			t.Fatalf("ReadWithRaw returned handshake=%v raw=%x with error %v", hs, raw, err)
		}
	}
}
