package gosttunnel

import (
	"errors"
	"io"
	"net"
	"sync"
)

// streamConn releases its generation reference exactly once and taints the
// generation on non-benign I/O errors.
type streamConn struct {
	net.Conn
	manager *Manager
	entry   *entry

	closeOnce sync.Once
	closeErr  error
}

func (c *streamConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if err != nil && !benignStreamError(err) {
		c.manager.taint(c.entry, "read", err)
	}
	return n, err
}

func (c *streamConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if err != nil && !benignStreamError(err) {
		c.manager.taint(c.entry, "write", err)
	}
	return n, err
}

func (c *streamConn) Close() error {
	c.closeOnce.Do(func() {
		c.closeErr = c.Conn.Close()
		c.manager.release(c.entry)
	})
	return c.closeErr
}

// CloseWrite preserves half-close support when the underlying stream supports
// it (GOST's smux streams do).
func (c *streamConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

func benignStreamError(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed)
}
