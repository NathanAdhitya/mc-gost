package proxy

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"sync"
	"time"
)

// recorder keeps every byte read from the client so the handshake and any
// read-ahead can be replayed to the tunnel unchanged.
type recorder struct {
	r   io.Reader
	buf bytes.Buffer
	max int
}

func (r *recorder) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		if r.max == 0 {
			r.max = 16 << 10
		}
		room := r.max - r.buf.Len()
		if room > n {
			room = n
		}
		if room > 0 {
			r.buf.Write(p[:room])
		}
	}
	return n, err
}

func (r *recorder) Bytes() []byte { return r.buf.Bytes() }
func (r *recorder) Len() int      { return r.buf.Len() }

// readPacket reads one length-prefixed packet and returns its payload
// (packet ID plus fields). max bounds the payload size.
func readPacket(br io.ByteReader, max int) ([]byte, error) {
	n, err := readVarInt(br)
	if err != nil {
		return nil, err
	}
	if n <= 0 || n > int32(max) {
		return nil, fmt.Errorf("packet length %d out of range", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(byteReaderAdapter{br}, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// byteReaderAdapter lets io.ReadFull use any io.ByteReader as an io.Reader.
// bufio.Reader implements both; this adapter keeps readPacket testable.
type byteReaderAdapter struct{ r io.ByteReader }

func (a byteReaderAdapter) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	b, err := a.r.ReadByte()
	if err != nil {
		return 0, err
	}
	p[0] = b
	n := 1
	for n < len(p) {
		b, err = a.r.ReadByte()
		if err != nil {
			if err == io.EOF && n > 0 {
				return n, io.ErrUnexpectedEOF
			}
			return n, err
		}
		p[n] = b
		n++
	}
	return n, nil
}

func writePacket(w io.Writer, payload []byte) error {
	frame := appendVarInt(nil, len(payload))
	frame = append(frame, payload...)
	for len(frame) > 0 {
		n, err := w.Write(frame)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		frame = frame[n:]
	}
	return nil
}

func readVarInt(r io.ByteReader) (int32, error) {
	var value uint32
	for i := 0; i < 5; i++ {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		value |= uint32(b&0x7f) << (7 * i)
		if b&0x80 == 0 {
			return int32(value), nil
		}
	}
	return 0, errors.New("VarInt longer than 5 bytes")
}

func appendVarInt(dst []byte, v int) []byte {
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

// bucket is a small token bucket. It is not a hot path.
type bucket struct {
	mu     sync.Mutex
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
}

func (b *bucket) allow(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.last.IsZero() {
		b.last = now
	}
	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens = math.Min(b.burst, b.tokens+elapsed*b.rate)
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
