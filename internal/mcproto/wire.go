package mcproto

import (
	"bufio"
	"errors"
	"fmt"
	"io"
)

const (
	// MaxVarIntBytes is the largest encoded width of a Minecraft VarInt.
	MaxVarIntBytes = 5
)

var (
	// ErrVarIntTooLong is returned when a VarInt does not terminate within
	// MaxVarIntBytes bytes.
	ErrVarIntTooLong = errors.New("VarInt longer than 5 bytes")
)

// ReadVarInt reads one Minecraft VarInt from r. It rejects encodings longer
// than MaxVarIntBytes bytes.
func ReadVarInt(r io.ByteReader) (int32, error) {
	value, _, err := readVarInt(r, nil)
	return value, err
}

// readVarInt decodes one Minecraft VarInt. When record is non-nil it must have
// room for MaxVarIntBytes bytes and receives the exact consumed encoding.
func readVarInt(r io.ByteReader, record []byte) (int32, int, error) {
	var value uint32
	for i := 0; i < MaxVarIntBytes; i++ {
		b, err := r.ReadByte()
		if err != nil {
			return 0, 0, err
		}
		if record != nil {
			record[i] = b
		}
		value |= uint32(b&0x7f) << (7 * i)
		if b&0x80 == 0 {
			return int32(value), i + 1, nil
		}
	}
	return 0, 0, ErrVarIntTooLong
}

// AppendVarInt appends the Minecraft VarInt encoding of v to dst, including
// the five-byte encoding of negative values.
func AppendVarInt(dst []byte, v int32) []byte {
	u := uint32(v)
	for {
		b := byte(u & 0x7f)
		u >>= 7
		if u != 0 {
			b |= 0x80
		}
		dst = append(dst, b)
		if u == 0 {
			return dst
		}
	}
}

// ReadFrame reads one length-prefixed Minecraft frame from br and returns its
// payload. max bounds the payload size. A frame must have a positive length no
// greater than max.
func ReadFrame(br *bufio.Reader, max int) ([]byte, error) {
	payload, _, err := readFrame(br, max, false)
	return payload, err
}

// ReadFrameWithRaw reads one length-prefixed Minecraft frame and returns both
// its payload and the exact raw bytes consumed, including the length prefix.
// max bounds the payload size.
func ReadFrameWithRaw(br *bufio.Reader, max int) ([]byte, []byte, error) {
	return readFrame(br, max, true)
}

func readFrame(br *bufio.Reader, max int, wantRaw bool) ([]byte, []byte, error) {
	var prefix [MaxVarIntBytes]byte
	n, prefixLen, err := readVarInt(br, prefix[:])
	if err != nil {
		return nil, nil, err
	}
	if n <= 0 || int64(n) > int64(max) {
		return nil, nil, fmt.Errorf("packet length %d out of range", n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(br, payload); err != nil {
		return nil, nil, err
	}
	if !wantRaw {
		return payload, nil, nil
	}
	raw := make([]byte, 0, prefixLen+len(payload))
	raw = append(raw, prefix[:prefixLen]...)
	raw = append(raw, payload...)
	return payload, raw, nil
}

// WriteFrame writes payload with a Minecraft VarInt length prefix. It retries
// short writes and returns io.ErrShortWrite if the writer makes no progress.
func WriteFrame(w io.Writer, payload []byte) error {
	frame := make([]byte, 0, MaxVarIntBytes+len(payload))
	frame = AppendVarInt(frame, int32(len(payload)))
	frame = append(frame, payload...)
	return WriteAll(w, frame)
}

// WriteAll writes all of p to w, retrying short writes. It returns
// io.ErrShortWrite if w makes no progress.
func WriteAll(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		if err != nil {
			return err
		}
		if n <= 0 || n > len(p) {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}
