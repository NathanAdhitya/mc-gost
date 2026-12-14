package perf

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

const (
	kindPing byte = 0x10
	kindPong byte = 0x11
	kindData byte = 0x12

	maxFrame = 1 << 20
)

// ServerOptions configures the mock Minecraft upstream.
type ServerOptions struct {
	Listen   string
	Ready    string
	ProxyV2  bool
	TCPCC    string
	Workload Workload
}

// ClientOptions configures the mock Minecraft client.
type ClientOptions struct {
	Addr       string
	Out        string
	Condition  string
	Mode       string
	Repetition int
	TCPCC      string
	Workload   Workload
}

// RunServer listens, accepts exactly one mock client, serves the workload, and
// returns. The ready file is written after the listener is bound.
func RunServer(ctx context.Context, opts ServerOptions) error {
	if err := opts.Workload.Validate(); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", opts.Listen)
	if err != nil {
		return fmt.Errorf("perf server listen %s: %w", opts.Listen, err)
	}
	defer ln.Close()
	if err := writeReady(opts.Ready); err != nil {
		return err
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = ln.Close()
		case <-done:
		}
	}()
	conn, err := ln.Accept()
	if err != nil {
		return fmt.Errorf("perf server accept: %w", err)
	}
	defer conn.Close()
	setNoDelay(conn)
	if err := setTCPCC(conn, opts.TCPCC); err != nil {
		return fmt.Errorf("perf server TCP congestion control: %w", err)
	}
	if opts.ProxyV2 {
		if err := consumeProxyV2(conn); err != nil {
			return fmt.Errorf("perf server PROXY v2: %w", err)
		}
	}
	return serveConn(ctx, conn, opts.Workload)
}

// RunClient connects to the proxy or directly to the server, runs the workload,
// writes its JSON result, and returns it.
func RunClient(ctx context.Context, opts ClientOptions) (ClientResult, error) {
	if err := opts.Workload.Validate(); err != nil {
		return ClientResult{}, err
	}
	dialer := net.Dialer{Timeout: 2 * time.Second}
	var conn net.Conn
	var err error
	deadline := time.Now().Add(3 * time.Second)
	for {
		conn, err = dialer.DialContext(ctx, "tcp", opts.Addr)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			return ClientResult{}, fmt.Errorf("perf client dial %s: %w", opts.Addr, err)
		}
		select {
		case <-ctx.Done():
			return ClientResult{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	defer conn.Close()
	setNoDelay(conn)
	if err := setTCPCC(conn, opts.TCPCC); err != nil {
		return ClientResult{}, fmt.Errorf("perf client TCP congestion control: %w", err)
	}

	res := runClientConn(ctx, conn, opts.Workload)
	res.Condition = opts.Condition
	res.Mode = opts.Mode
	res.Repetition = opts.Repetition
	if opts.Out != "" {
		if err := writeJSON(opts.Out, res); err != nil && res.Error == "" {
			res.Error = err.Error()
		}
	}
	return res, nil
}

func serveConn(ctx context.Context, conn net.Conn, w Workload) error {
	var writeMu sync.Mutex
	write := func(payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return writeFrame(conn, payload)
	}

	stop := make(chan struct{})
	var stopOnce sync.Once
	stopData := func() { stopOnce.Do(func() { close(stop) }) }
	defer stopData()
	timer := time.AfterFunc(w.Duration, stopData)
	defer timer.Stop()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = sendData(stop, w.ServerChunk, w.ServerBytesSec, write)
	}()
	defer func() {
		stopData()
		wg.Wait()
	}()

	br := bufio.NewReaderSize(conn, 32<<10)
	readFrames := 0
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		payload, err := readFrame(br, maxFrame)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		readFrames++
		if readFrames <= 2 {
			// Handshake and Login Start are ignored by the mock upstream.
			continue
		}
		if len(payload) == 0 {
			continue
		}
		switch payload[0] {
		case kindPing:
			pong := append([]byte(nil), payload...)
			pong[0] = kindPong
			if err := write(pong); err != nil {
				return err
			}
		case kindData:
			// Received client traffic; no action.
		}
	}
}

func runClientConn(ctx context.Context, conn net.Conn, w Workload) ClientResult {
	res := ClientResult{}
	if err := writeLogin(conn); err != nil {
		res.Error = fmt.Sprintf("write login: %v", err)
		return res
	}

	var writeMu sync.Mutex
	var sentBytes, recvBytes atomic.Int64
	var pingSent, pingRecv atomic.Int64
	var rttMu sync.Mutex
	rtts := make([]float64, 0, 64)
	outstanding := make(map[uint64]time.Time)
	var seq atomic.Uint64
	stop := make(chan struct{})
	var wg sync.WaitGroup

	write := func(payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return writeFrame(conn, payload)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = sendData(stop, w.ClientChunk, w.ClientBytesSec, func(payload []byte) error {
			sentBytes.Add(int64(len(payload)))
			return write(payload)
		})
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(w.PingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s := seq.Add(1)
				now := time.Now()
				payload := make([]byte, 1+8+8)
				payload[0] = kindPing
				binary.BigEndian.PutUint64(payload[1:], s)
				binary.BigEndian.PutUint64(payload[9:], uint64(now.UnixNano()))
				writeMu.Lock()
				err := writeFrame(conn, payload)
				writeMu.Unlock()
				if err != nil {
					return
				}
				pingSent.Add(1)
				rttMu.Lock()
				outstanding[s] = now
				rttMu.Unlock()
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		br := bufio.NewReaderSize(conn, 32<<10)
		_ = conn.SetReadDeadline(time.Now().Add(w.Duration + 10*time.Second))
		for {
			payload, err := readFrame(br, maxFrame)
			if err != nil {
				return
			}
			if len(payload) == 0 {
				continue
			}
			switch payload[0] {
			case kindPong:
				if len(payload) < 17 {
					continue
				}
				s := binary.BigEndian.Uint64(payload[1:])
				rttMu.Lock()
				begin, ok := outstanding[s]
				if ok {
					delete(outstanding, s)
				}
				rttMu.Unlock()
				if ok {
					rtts = append(rtts, float64(time.Since(begin).Microseconds())/1000)
					pingRecv.Add(1)
				}
			case kindData:
				recvBytes.Add(int64(len(payload)))
			}
		}
	}()

	timer := time.NewTimer(w.Duration)
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
	timer.Stop()
	close(stop)
	// Give the last keepalive round trip time to arrive before counting
	// unresolved pings as missed.
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
	}
	_ = conn.Close()
	wg.Wait()

	rttMu.Lock()
	res.RTTsMs = append([]float64(nil), rtts...)
	missed := int(pingSent.Load() - pingRecv.Load())
	rttMu.Unlock()
	res.MissedPings = missed
	res.AppBytesSent = sentBytes.Load()
	res.AppBytesRecv = recvBytes.Load()
	res.DurationMs = w.Duration.Milliseconds()
	if ctx.Err() != nil {
		res.Error = ctx.Err().Error()
	}
	return res
}

// sendData sends kindData frames at approximately rate bytes/second. rate 0
// disables the sender. Every frame is counted by the caller's write function.
func sendData(stop <-chan struct{}, chunk, rate int, write func([]byte) error) error {
	if rate <= 0 {
		<-stop
		return nil
	}
	tick := 20 * time.Millisecond
	perTick := int(float64(rate) * tick.Seconds())
	if perTick < 1 {
		perTick = 1
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	state := uint64(time.Now().UnixNano()) | 1
	for {
		select {
		case <-stop:
			return nil
		case <-ticker.C:
			for remaining := perTick; remaining > 0; {
				n := chunk
				if n > remaining {
					n = remaining
				}
				payload := make([]byte, 1+n)
				payload[0] = kindData
				for i := 1; i < len(payload); i++ {
					state ^= state << 13
					state ^= state >> 7
					state ^= state << 17
					payload[i] = byte(state)
				}
				if err := write(payload); err != nil {
					return err
				}
				remaining -= n
			}
		}
	}
}

func writeLogin(conn net.Conn) error {
	host := []byte("mc.example.com")
	body := appendVarInt(nil, 0)
	body = appendVarInt(body, 763)
	body = appendVarInt(body, len(host))
	body = append(body, host...)
	body = append(body, 0x63, 0xdd) // port 25565
	body = appendVarInt(body, 2)    // login
	if err := writeFrame(conn, body); err != nil {
		return err
	}
	name := []byte("PerfBot")
	login := appendVarInt(nil, 0)
	login = appendVarInt(login, len(name))
	login = append(login, name...)
	return writeFrame(conn, login)
}

func writeFrame(w io.Writer, payload []byte) error {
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

func readFrame(r *bufio.Reader, max int) ([]byte, error) {
	n, err := readVarInt(r)
	if err != nil {
		return nil, err
	}
	if n < 0 || n > int32(max) {
		return nil, fmt.Errorf("frame length %d out of range", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func readVarInt(r io.ByteReader) (int32, error) {
	var v uint32
	for i := 0; i < 5; i++ {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		v |= uint32(b&0x7f) << (7 * i)
		if b&0x80 == 0 {
			return int32(v), nil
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

func setNoDelay(conn net.Conn) {
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
}

// consumeProxyV2 verifies and discards the HAProxy PROXY v2 header emitted by
// the GOST forwarder before the mock upstream reads Minecraft frames.
func consumeProxyV2(conn net.Conn) error {
	var head [16]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return err
	}
	want := []byte("\r\n\r\n\x00\r\nQUIT\n")
	if string(head[:12]) != string(want) {
		return fmt.Errorf("bad PROXY v2 signature")
	}
	if head[12] != 0x21 {
		return fmt.Errorf("PROXY v2 version/command 0x%02x", head[12])
	}
	n := int(binary.BigEndian.Uint16(head[14:16]))
	if n > 512 {
		return fmt.Errorf("PROXY v2 address length %d", n)
	}
	buf := make([]byte, n)
	_, err := io.ReadFull(conn, buf)
	return err
}

func writeReady(path string) error {
	if path == "" {
		return nil
	}
	return os.WriteFile(path, []byte("ready\n"), 0o600)
}

func writeJSON(path string, v any) error {
	body, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(body, '\n'), 0o600)
}
