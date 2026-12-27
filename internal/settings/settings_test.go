package settings

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"mc-gost/internal/config"
)

func intp(v int) *int    { return &v }
func boolp(v bool) *bool { return &v }

func TestLoadMissingFileReturnsDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := Default(); !reflect.DeepEqual(got, want) {
		t.Errorf("Load = %+v, want %+v", got, want)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	want := Settings{
		ListenPort: 25560,
		Overrides: config.Overrides{
			MTU:        intp(1400),
			SndWnd:     intp(512),
			RcvWnd:     intp(768),
			NoDelay:    intp(1),
			Interval:   intp(20),
			Resend:     intp(1),
			NC:         intp(0),
			AckNoDelay: boolp(true),
			DSCP:       intp(46),
		},
		StartMinimized:      true,
		DNSWarningDismissed: true,
		DNSFilterCheck:      false,
		LastHost:            "mc.example.com",
	}
	if err := want.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round-trip = %+v, want %+v", got, want)
	}
}

func TestSaveFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix file modes are not meaningful on Windows")
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := Default().Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("file mode = %o, want 600", got)
	}
}

func TestLoadDefaultsForOmittedFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"lastHost":"mc.example.com"}`), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.ListenPort != DefaultListenPort {
		t.Errorf("ListenPort = %d, want %d", got.ListenPort, DefaultListenPort)
	}
	if !got.DNSFilterCheck {
		t.Error("DNSFilterCheck = false for omitted field, want default true")
	}
	if got.LastHost != "mc.example.com" {
		t.Errorf("LastHost = %q", got.LastHost)
	}
}

func TestLoadExplicitDNSFilterCheckFalse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"dnsFilterCheck":false}`), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.DNSFilterCheck {
		t.Error("DNSFilterCheck = true for explicit false")
	}
}

func TestLoadRejectsInvalidFiles(t *testing.T) {
	tests := []struct {
		name string
		data string
	}{
		{"empty", ""},
		{"malformed", `{"listenPort":`},
		{"unknown field", `{"listenPort":25565,"unknown":true}`},
		{"port zero", `{"listenPort":0}`},
		{"port negative", `{"listenPort":-1}`},
		{"port too large", `{"listenPort":65536}`},
		{"dns filter wrong type", `{"dnsFilterCheck":"yes"}`},
		{"trailing data", `{"listenPort":25565}{"listenPort":25566}`},
		{"oversized", `{` + strings.Repeat(" ", maxFileSize) + `}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			if err := os.WriteFile(path, []byte(tt.data), 0o600); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}
			got, err := Load(path)
			if err == nil {
				t.Fatal("Load returned nil error")
			}
			if want := Default(); !reflect.DeepEqual(got, want) {
				t.Errorf("Load = %+v, want defaults %+v", got, want)
			}
		})
	}
}

func TestSaveAtomicReplace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	old := Default()
	old.LastHost = "old.example.com"
	if err := old.Save(path); err != nil {
		t.Fatalf("initial Save: %v", err)
	}

	newSettings := Default()
	newSettings.LastHost = "new.example.com"
	newSettings.ListenPort = 25570
	if err := newSettings.Save(path); err != nil {
		t.Fatalf("second Save: %v", err)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.LastHost != "new.example.com" || got.ListenPort != 25570 {
		t.Errorf("Load after replace = %+v", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "settings.json" {
		t.Errorf("directory entries = %v, want only settings.json", entries)
	}
}

func TestSaveFailureKeepsExistingFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permissions do not prevent create on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := Default().Save(path); err != nil {
		t.Fatalf("initial Save: %v", err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}

	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	changed := Default()
	changed.LastHost = "new.example.com"
	if err := changed.Save(path); err == nil {
		t.Fatal("Save succeeded in a read-only directory")
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile after failed Save: %v", err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Error("existing settings file changed after failed Save")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "settings.json" {
		t.Errorf("directory entries after failed Save = %v, want only settings.json", entries)
	}
}
