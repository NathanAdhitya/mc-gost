// Package logging provides a bounded in-memory log ring, optional rotating
// file output, and redaction helpers. It never logs packet payloads or keys.
package logging

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Entry is one log line.
type Entry struct {
	ID      int64     `json:"id"`
	Time    time.Time `json:"time"`
	Level   string    `json:"level"`
	Message string    `json:"message"`
}

const maxMessage = 4096

const ellipsis = "…"

// truncateMessage bounds a message to maxMessage bytes without splitting a
// UTF-8 sequence. The ellipsis is included in the bound.
func truncateMessage(message string) string {
	if len(message) <= maxMessage {
		return message
	}
	cut := maxMessage - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(message[cut]) {
		cut--
	}
	return message[:cut] + ellipsis
}

// Ring is a bounded in-memory log buffer.
type Ring struct {
	mu      sync.Mutex
	entries []Entry
	max     int
	nextID  int64
}

// NewRing creates a ring holding at most max entries.
func NewRing(max int) *Ring {
	if max <= 0 {
		max = 2000
	}
	return &Ring{max: max}
}

// Add appends a message. Messages are truncated to 4 KiB.
func (r *Ring) Add(level, message string) {
	if r == nil {
		return
	}
	message = truncateMessage(message)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	r.entries = append(r.entries, Entry{
		ID:      r.nextID,
		Time:    time.Now(),
		Level:   level,
		Message: message,
	})
	if len(r.entries) > r.max {
		copy(r.entries, r.entries[len(r.entries)-r.max:])
		r.entries = r.entries[:r.max]
	}
}

// Entries returns a copy of every retained entry.
func (r *Ring) Entries() []Entry {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Entry, len(r.entries))
	copy(out, r.entries)
	return out
}

// Since returns entries with ID greater than id.
func (r *Ring) Since(id int64) []Entry {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, e := range r.entries {
		if e.ID > id {
			out := make([]Entry, len(r.entries)-i)
			copy(out, r.entries[i:])
			return out
		}
	}
	return nil
}

// Clear removes all entries.
func (r *Ring) Clear() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.entries = nil
	r.mu.Unlock()
}

// File is a size-rotating log file. Files are created with mode 0600.
type File struct {
	mu         sync.Mutex
	path       string
	maxSize    int64
	maxBackups int
	f          *os.File
	size       int64
}

// NewFile opens or creates path. maxSize is in bytes; zero means 5 MiB.
func NewFile(path string, maxSize int64, maxBackups int) (*File, error) {
	if maxSize <= 0 {
		maxSize = 5 << 20
	}
	if maxBackups <= 0 {
		maxBackups = 3
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &File{path: path, maxSize: maxSize, maxBackups: maxBackups, f: f, size: info.Size()}, nil
}

// Write appends p, rotating first if needed.
func (f *File) Write(p []byte) (int, error) {
	if f == nil {
		return len(p), nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.f == nil {
		return 0, os.ErrClosed
	}
	if f.size+int64(len(p)) > f.maxSize {
		if err := f.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := f.f.Write(p)
	f.size += int64(n)
	return n, err
}

// rotate renames the current file to path.1 and opens a fresh file. On error
// the file is left closed and Write reports the error instead of panicking.
func (f *File) rotate() error {
	if f.f != nil {
		f.f.Close() // best effort; a failed close must not block rotation
		f.f = nil
	}
	for i := f.maxBackups - 1; i >= 1; i-- {
		os.Rename(fmt.Sprintf("%s.%d", f.path, i), fmt.Sprintf("%s.%d", f.path, i+1))
	}
	os.Rename(f.path, f.path+".1")
	file, err := os.OpenFile(f.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		f.size = 0
		return fmt.Errorf("logging: rotate %s: %w", f.path, err)
	}
	f.f = file
	f.size = 0
	return nil
}

// Close closes the underlying file. It is safe to call more than once.
func (f *File) Close() error {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.f == nil {
		return nil
	}
	err := f.f.Close()
	f.f = nil
	return err
}

// Path returns the log file path.
func (f *File) Path() string {
	if f == nil {
		return ""
	}
	return f.path
}

// Logger writes to a ring and, optionally, a file or a caller-provided writer.
type Logger struct {
	ring   *Ring
	file   *File
	writer io.Writer
	mu     sync.Mutex
}

// New creates a logger. Either argument may be nil.
func New(ring *Ring, file *File) *Logger {
	return &Logger{ring: ring, file: file}
}

// NewWriter creates a logger that writes bounded lines to w. It creates no
// ring or log file; headless mode uses this with os.Stderr.
func NewWriter(w io.Writer) *Logger {
	return &Logger{writer: w}
}

// Ring returns the log ring.
func (l *Logger) Ring() *Ring {
	if l == nil {
		return nil
	}
	return l.ring
}

// FilePath returns the active log file path, if any.
func (l *Logger) FilePath() string {
	if l == nil || l.file == nil {
		return ""
	}
	return l.file.Path()
}

func (l *Logger) log(level, format string, args ...any) {
	if l == nil {
		return
	}
	msg := format
	if len(args) > 0 {
		msg = fmt.Sprintf(format, args...)
	}
	msg = truncateMessage(msg)
	if l.ring != nil {
		l.ring.Add(level, msg)
	}
	if l.file != nil || l.writer != nil {
		line := fmt.Sprintf("%s %-5s %s\n", time.Now().Format(time.RFC3339), strings.ToUpper(level), msg)
		l.mu.Lock()
		if l.file != nil {
			_, _ = io.WriteString(l.file, line)
		}
		if l.writer != nil {
			_, _ = io.WriteString(l.writer, line)
		}
		l.mu.Unlock()
	}
}

func (l *Logger) Debugf(format string, args ...any) { l.log("debug", format, args...) }
func (l *Logger) Infof(format string, args ...any)  { l.log("info", format, args...) }
func (l *Logger) Warnf(format string, args ...any)  { l.log("warn", format, args...) }
func (l *Logger) Errorf(format string, args ...any) { l.log("error", format, args...) }

// Close flushes and closes the optional file.
func (l *Logger) Close() {
	if l == nil {
		return
	}
	_ = l.file.Close()
}

// RedactKey masks a KCP key for display. An empty key stays empty.
func RedactKey(key string) string {
	if key == "" {
		return ""
	}
	return "********"
}

// RedactURL removes userinfo, query, and fragment from a URL for logs.
func RedactURL(raw string) string {
	if raw == "" {
		return ""
	}
	cut := len(raw)
	for i := 0; i < len(raw); i++ {
		if raw[i] == '?' || raw[i] == '#' {
			cut = i
			break
		}
	}
	out := raw[:cut]
	// Strip userinfo from scheme://userinfo@host. Only the authority can
	// contain userinfo; an '@' in the path is not userinfo.
	if i := strings.Index(out, "://"); i >= 0 {
		start := i + 3
		end := len(out)
		if j := strings.IndexAny(out[start:], "/"); j >= 0 {
			end = start + j
		}
		authority := out[start:end]
		if at := strings.LastIndexByte(authority, '@'); at >= 0 {
			out = out[:start] + authority[at+1:] + out[end:]
		}
	}
	return out
}
