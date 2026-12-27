package logging

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func TestRingCapAndIDs(t *testing.T) {
	r := NewRing(0) // defaults to 2000
	for i := 0; i < 2100; i++ {
		r.Add("info", fmt.Sprintf("message %d", i))
	}
	entries := r.Entries()
	if len(entries) != 2000 {
		t.Fatalf("len(entries) = %d, want 2000", len(entries))
	}
	if entries[0].ID != 101 {
		t.Errorf("first ID = %d, want 101", entries[0].ID)
	}
	if entries[len(entries)-1].ID != 2100 {
		t.Errorf("last ID = %d, want 2100", entries[len(entries)-1].ID)
	}
	for i := 1; i < len(entries); i++ {
		if entries[i].ID != entries[i-1].ID+1 {
			t.Fatalf("IDs not monotonic at %d: %d then %d", i, entries[i-1].ID, entries[i].ID)
		}
	}
}

func TestRingSince(t *testing.T) {
	r := NewRing(10)
	for i := 0; i < 3; i++ {
		r.Add("info", fmt.Sprintf("m%d", i))
	}
	tests := []struct {
		name string
		id   int64
		want []int64
	}{
		{"all", 0, []int64{1, 2, 3}},
		{"middle", 1, []int64{2, 3}},
		{"latest", 3, nil},
		{"newer than latest", 10, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := r.Since(tt.id)
			if len(got) != len(tt.want) {
				t.Fatalf("len(Since(%d)) = %d, want %d", tt.id, len(got), len(tt.want))
			}
			for i := range got {
				if got[i].ID != tt.want[i] {
					t.Errorf("Since(%d)[%d].ID = %d, want %d", tt.id, i, got[i].ID, tt.want[i])
				}
			}
		})
	}
}

func TestRingClear(t *testing.T) {
	r := NewRing(10)
	r.Add("info", "before clear")
	lastID := r.Entries()[0].ID

	r.Clear()
	if got := len(r.Entries()); got != 0 {
		t.Fatalf("len(entries) after Clear = %d, want 0", got)
	}
	if got := r.Since(0); len(got) != 0 {
		t.Fatalf("Since(0) after Clear = %d entries, want 0", len(got))
	}

	r.Add("info", "after clear")
	next := r.Entries()[0]
	if next.ID <= lastID {
		t.Fatalf("ID after Clear = %d, want greater than %d", next.ID, lastID)
	}
}

func TestMessageTruncation(t *testing.T) {
	tests := []struct {
		name string
		msg  string
	}{
		{"short", "hello"},
		{"exactly at limit", strings.Repeat("a", maxMessage)},
		{"one byte over", strings.Repeat("a", maxMessage+1)},
		{"long ASCII", strings.Repeat("a", 10*maxMessage)},
		{"multibyte runes", strings.Repeat("€", 2000)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := NewRing(1)
			r.Add("info", tt.msg)
			got := r.Entries()[0].Message
			if len(got) > maxMessage {
				t.Errorf("len(message) = %d, want at most %d", len(got), maxMessage)
			}
			if !utf8.ValidString(got) {
				t.Errorf("truncated message is not valid UTF-8")
			}
			if len(tt.msg) > maxMessage && !strings.HasSuffix(got, ellipsis) {
				t.Errorf("truncated message does not end with ellipsis")
			}
			if len(tt.msg) <= maxMessage && got != tt.msg {
				t.Errorf("message changed despite fitting in the limit")
			}
		})
	}
}

func TestRedactKey(t *testing.T) {
	tests := []struct {
		name string
		key  string
		want string
	}{
		{"empty", "", ""},
		{"one byte", "k", "********"},
		{"typical", "0123456789abcdef", "********"},
		{"long", strings.Repeat("k", 256), "********"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RedactKey(tt.key)
			if got != tt.want {
				t.Errorf("RedactKey(%q) = %q, want %q", tt.key, got, tt.want)
			}
			if tt.key != "" && strings.Contains(got, tt.key) {
				t.Errorf("RedactKey leaked the key")
			}
		})
	}
}

func TestRedactURL(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"plain", "https://config.example.com/config.json", "https://config.example.com/config.json"},
		{"query", "https://config.example.com/config.json?token=abc", "https://config.example.com/config.json"},
		{"fragment", "https://config.example.com/config.json#secret", "https://config.example.com/config.json"},
		{"userinfo", "https://user:pass@config.example.com/config.json", "https://config.example.com/config.json"},
		{"port", "https://config.example.com:8443/config.json", "https://config.example.com:8443/config.json"},
		{"all", "https://user:pass@config.example.com:8443/config.json?token=abc#secret", "https://config.example.com:8443/config.json"},
		{"at in path", "https://config.example.com/user@example.com", "https://config.example.com/user@example.com"},
		{"query only", "https://config.example.com?token=abc", "https://config.example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RedactURL(tt.in); got != tt.want {
				t.Errorf("RedactURL(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestFileCreationMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix file modes are not meaningful on Windows")
	}
	path := filepath.Join(t.TempDir(), "app.log")
	f, err := NewFile(path, 0, 0)
	if err != nil {
		t.Fatalf("NewFile: %v", err)
	}
	defer f.Close()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("file mode = %o, want 600", got)
	}
	if f.Path() != path {
		t.Errorf("Path() = %q, want %q", f.Path(), path)
	}
}

func TestFileRotation(t *testing.T) {
	const maxSize = 128
	path := filepath.Join(t.TempDir(), "app.log")
	f, err := NewFile(path, maxSize, 2)
	if err != nil {
		t.Fatalf("NewFile: %v", err)
	}
	line := []byte(strings.Repeat("x", 49) + "\n") // 50 bytes
	for i := 0; i < 6; i++ {
		n, err := f.Write(line)
		if err != nil {
			t.Fatalf("Write %d: %v", i, err)
		}
		if n != len(line) {
			t.Fatalf("Write %d wrote %d bytes, want %d", i, n, len(line))
		}
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	active, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat active file: %v", err)
	}
	if active.Size() > maxSize {
		t.Errorf("active file size = %d, want at most %d", active.Size(), maxSize)
	}
	backup, err := os.Stat(path + ".1")
	if err != nil {
		t.Fatalf("Stat rotated file: %v", err)
	}
	if backup.Size() == 0 || backup.Size() > maxSize {
		t.Errorf("rotated file size = %d, want 1-%d", backup.Size(), maxSize)
	}
	if runtime.GOOS != "windows" {
		if got := backup.Mode().Perm(); got != 0o600 {
			t.Errorf("rotated file mode = %o, want 600", got)
		}
	}
}

func TestFileConcurrentWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	f, err := NewFile(path, 512, 5)
	if err != nil {
		t.Fatalf("NewFile: %v", err)
	}
	defer f.Close()

	const writers = 8
	const perWriter = 50
	payload := []byte(strings.Repeat("y", 31) + "\n")
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				n, err := f.Write(payload)
				if err != nil {
					t.Errorf("Write: %v", err)
					return
				}
				if n != len(payload) {
					t.Errorf("Write wrote %d bytes, want %d", n, len(payload))
					return
				}
			}
		}()
	}
	wg.Wait()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Size() == 0 || info.Size() > 512 {
		t.Errorf("active file size = %d, want 1-512", info.Size())
	}
}

func TestFileWriteAfterFailedRotate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("removing an open file is not possible on Windows")
	}
	dir := filepath.Join(t.TempDir(), "logs")
	f, err := NewFile(filepath.Join(dir, "app.log"), 1, 1)
	if err != nil {
		t.Fatalf("NewFile: %v", err)
	}
	// Force rotation to fail: the directory disappears, so the rename and
	// reopen fail even though the original file descriptor is still open.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	if _, err := f.Write([]byte("xx")); err == nil {
		t.Fatal("Write after failed rotation returned nil error")
	}
	if _, err := f.Write([]byte("xx")); err == nil {
		t.Fatal("second Write after failed rotation returned nil error")
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close after failed rotation: %v", err)
	}
}

func TestLoggerWritesRingAndFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	file, err := NewFile(path, 0, 0)
	if err != nil {
		t.Fatalf("NewFile: %v", err)
	}
	ring := NewRing(10)
	logger := New(ring, file)

	logger.Infof("hello %s", "world")
	logger.Errorf("boom")
	logger.Debugf("100%% %s", "sure")

	if logger.Ring() != ring {
		t.Error("Ring() does not return the configured ring")
	}
	if logger.FilePath() != path {
		t.Errorf("FilePath() = %q, want %q", logger.FilePath(), path)
	}
	entries := ring.Entries()
	if len(entries) != 3 {
		t.Fatalf("len(entries) = %d, want 3", len(entries))
	}
	if entries[0].Level != "info" || entries[0].Message != "hello world" {
		t.Errorf("first entry = %+v", entries[0])
	}
	if entries[1].Level != "error" || entries[1].Message != "boom" {
		t.Errorf("second entry = %+v", entries[1])
	}
	if entries[2].Message != "100% sure" {
		t.Errorf("formatted message = %q", entries[2].Message)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	for _, want := range []string{"INFO  hello world", "ERROR boom", "DEBUG 100% sure"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("log file does not contain %q:\n%s", want, data)
		}
	}

	logger.Close()
	logger.Close() // safe to call again
	var nilLogger *Logger
	nilLogger.Infof("ignored")
	nilLogger.Close()
	if nilLogger.Ring() != nil || nilLogger.FilePath() != "" {
		t.Error("nil logger accessors are not safe")
	}
}

func TestLoggerBoundsFileMessages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	file, err := NewFile(path, 0, 0)
	if err != nil {
		t.Fatalf("NewFile: %v", err)
	}
	logger := New(NewRing(1), file)
	defer logger.Close()

	logger.Infof("%s", strings.Repeat("z", 10*maxMessage))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if len(data) > maxMessage+64 {
		t.Errorf("log line length = %d, want at most %d", len(data), maxMessage+64)
	}
}

func TestWriterLogger(t *testing.T) {
	var buf bytes.Buffer
	logger := NewWriter(&buf)
	if logger.Ring() != nil {
		t.Error("writer logger created a ring")
	}
	if logger.FilePath() != "" {
		t.Errorf("writer logger FilePath = %q, want empty", logger.FilePath())
	}
	logger.Infof("hello %s", "world")
	logger.Warnf("key=%s", RedactKey("super-secret-key"))
	logger.Infof("%s", strings.Repeat("z", 10*maxMessage))

	out := buf.String()
	if !strings.Contains(out, "INFO  hello world") {
		t.Errorf("writer output missing info line:\n%s", out)
	}
	if !strings.Contains(out, "WARN  key=********") {
		t.Errorf("writer output missing redacted warning:\n%s", out)
	}
	if strings.Contains(out, "super-secret-key") {
		t.Errorf("writer output leaked key:\n%s", out)
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if len(line) > maxMessage+64 {
			t.Errorf("writer line length = %d, want at most %d", len(line), maxMessage+64)
		}
	}

	var nilWriter *Logger
	nilWriter.Infof("ignored")
	nilWriter.Close()
	NewWriter(nil).Infof("nil writer is ignored")
	NewWriter(errWriter{}).Infof("write errors are ignored")
}

type errWriter struct{}

func (errWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }
