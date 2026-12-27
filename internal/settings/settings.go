// Package settings persists local UI settings and KCP tuning overrides.
package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"mc-gost/internal/config"
)

// DefaultListenPort is the default local Minecraft listener port.
const DefaultListenPort = 25565

// maxFileSize bounds the settings file read.
const maxFileSize = 64 << 10

// Settings is the persisted local state.
type Settings struct {
	ListenPort          int              `json:"listenPort"`
	Overrides           config.Overrides `json:"overrides"`
	StartMinimized      bool             `json:"startMinimized"`
	DNSWarningDismissed bool             `json:"dnsWarningDismissed"`
	DNSFilterCheck      bool             `json:"dnsFilterCheck"`
	LastHost            string           `json:"lastHost"`
}

// Default returns the built-in settings.
func Default() Settings {
	return Settings{ListenPort: DefaultListenPort, DNSFilterCheck: true}
}

// Path returns the default settings path for the current user.
func Path() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "mc-gost", "settings.json"), nil
}

// Load reads settings. A missing file returns defaults. A malformed file
// returns defaults and an error so the UI can warn without failing startup.
func Load(path string) (Settings, error) {
	s := Default()
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return Default(), fmt.Errorf("settings: %w", err)
	}
	if len(data) > maxFileSize {
		return Default(), fmt.Errorf("settings: file larger than %d bytes", maxFileSize)
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Default(), fmt.Errorf("settings: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return Default(), errors.New("settings: trailing data")
	}
	if s.ListenPort < 1 || s.ListenPort > 65535 {
		return Default(), errors.New("settings: listen port out of range")
	}
	return s, nil
}

// Save writes settings atomically with mode 0600.
func (s Settings) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".settings-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	enc := json.NewEncoder(tmp)
	enc.SetIndent("", "  ")
	if err := enc.Encode(s); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
