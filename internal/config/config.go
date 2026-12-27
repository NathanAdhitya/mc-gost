// Package config validates the remote mc-gost JSON config and produces the
// exact KCP metadata layers GOST expects.
package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"mc-gost/internal/security"
)

// MaxBody is the maximum accepted config body size.
const MaxBody = 64 << 10

// Config is the validated, merged effective configuration.
type Config struct {
	Version     int    `json:"version"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Crypt       string `json:"crypt"`
	Key         string `json:"key"`
	DataShard   int    `json:"datashard"`
	ParityShard int    `json:"parityshard"`
	NoComp      bool   `json:"nocomp"`
	SmuxVer     int    `json:"smuxver"`
	Mode        string `json:"mode"`
	MTU         int    `json:"mtu"`
	SndWnd      int    `json:"sndwnd"`
	RcvWnd      int    `json:"rcvwnd"`
	NoDelay     int    `json:"nodelay"`
	Interval    int    `json:"interval"`
	Resend      int    `json:"resend"`
	NC          int    `json:"nc"`
	AckNoDelay  bool   `json:"acknodelay"`
	DSCP        int    `json:"dscp"`

	Warnings []string `json:"-"`
}

// Overrides are the user-tunable fields. A nil field means "use the server
// value". Every field is clamped to its safe range.
type Overrides struct {
	MTU        *int  `json:"mtu,omitempty"`
	SndWnd     *int  `json:"sndwnd,omitempty"`
	RcvWnd     *int  `json:"rcvwnd,omitempty"`
	NoDelay    *int  `json:"nodelay,omitempty"`
	Interval   *int  `json:"interval,omitempty"`
	Resend     *int  `json:"resend,omitempty"`
	NC         *int  `json:"nc,omitempty"`
	AckNoDelay *bool `json:"acknodelay,omitempty"`
	DSCP       *int  `json:"dscp,omitempty"`
}

type wire struct {
	Version     *int    `json:"version"`
	Host        *string `json:"host"`
	Port        *int    `json:"port"`
	Crypt       *string `json:"crypt"`
	Key         *string `json:"key"`
	DataShard   *int    `json:"datashard"`
	ParityShard *int    `json:"parityshard"`
	NoComp      *bool   `json:"nocomp"`
	SmuxVer     *int    `json:"smuxver"`
	Mode        *string `json:"mode"`
	MTU         *int    `json:"mtu"`
	SndWnd      *int    `json:"sndwnd"`
	RcvWnd      *int    `json:"rcvwnd"`
	NoDelay     *int    `json:"nodelay"`
	Interval    *int    `json:"interval"`
	Resend      *int    `json:"resend"`
	NC          *int    `json:"nc"`
	AckNoDelay  *bool   `json:"acknodelay"`
	DSCP        *int    `json:"dscp"`
}

// Parse strictly decodes and validates a server config. Unknown fields,
// trailing data, wrong types, and out-of-range server values fail closed.
func Parse(body []byte) (Config, error) {
	return parse(body, Overrides{}, nil)
}

// ParseWithOverrides parses and applies user overrides. Server values are
// validated strictly; override values are clamped.
func ParseWithOverrides(body []byte, ov Overrides) (Config, error) {
	return parse(body, ov, nil)
}

// ParseWithOverridesAndPolicy parses and applies user overrides using policy.
// Without developer mode it is identical to ParseWithOverrides. In developer
// mode a non-public tunnel endpoint is accepted with a warning.
func ParseWithOverridesAndPolicy(body []byte, ov Overrides, policy *security.Policy) (Config, error) {
	return parse(body, ov, policy)
}

func parse(body []byte, ov Overrides, policy *security.Policy) (Config, error) {
	if len(body) > MaxBody {
		return Config{}, fmt.Errorf("config body larger than %d bytes", MaxBody)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var w wire
	if err := dec.Decode(&w); err != nil {
		return Config{}, fmt.Errorf("invalid config JSON: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return Config{}, errors.New("invalid config JSON: trailing data")
	}

	c := Config{
		Version:  1,
		Port:     443,
		Crypt:    "aes",
		Mode:     "",
		MTU:      1350,
		SndWnd:   1024,
		RcvWnd:   1024,
		NoDelay:  0,
		Interval: 30,
		Resend:   2,
		NC:       1,
		SmuxVer:  1,
	}

	if w.Version == nil {
		return Config{}, errors.New("config: version is required")
	}
	if *w.Version != 1 {
		return Config{}, fmt.Errorf("config: unsupported version %d", *w.Version)
	}
	c.Version = *w.Version

	if w.Host == nil {
		return Config{}, errors.New("config: host is required")
	}
	host, err := EndpointHostWithPolicy(*w.Host, policy)
	if err != nil {
		return Config{}, fmt.Errorf("config: host: %w", err)
	}
	c.Host = host

	if w.Port == nil {
		return Config{}, errors.New("config: port is required")
	}
	if *w.Port < 1 || *w.Port > 65535 {
		return Config{}, errors.New("config: port must be 1-65535")
	}
	c.Port = *w.Port

	if w.Crypt == nil {
		return Config{}, errors.New("config: crypt is required")
	}
	crypt := strings.ToLower(*w.Crypt)
	if !allowedCrypt[crypt] || crypt == "none" {
		return Config{}, fmt.Errorf("config: crypt %q is not allowed", *w.Crypt)
	}
	c.Crypt = crypt

	if w.Key == nil {
		return Config{}, errors.New("config: key is required")
	}
	if n := len(*w.Key); n < 8 || n > 256 {
		return Config{}, fmt.Errorf("config: key must be 8-256 bytes, got %d", n)
	}
	c.Key = *w.Key

	if w.DataShard != nil {
		c.DataShard = *w.DataShard
	}
	if w.ParityShard != nil {
		c.ParityShard = *w.ParityShard
	}
	if err := checkFEC(c.DataShard, c.ParityShard); err != nil {
		return Config{}, err
	}

	if w.NoComp != nil {
		c.NoComp = *w.NoComp
	}
	if w.SmuxVer != nil {
		if *w.SmuxVer != 1 && *w.SmuxVer != 2 {
			return Config{}, errors.New("config: smuxver must be 1 or 2")
		}
		c.SmuxVer = *w.SmuxVer
	}
	if w.Mode != nil {
		mode := strings.ToLower(*w.Mode)
		if !allowedMode[mode] {
			return Config{}, fmt.Errorf("config: unknown mode %q", *w.Mode)
		}
		c.Mode = mode
	}
	if c.Mode != "" {
		applyMode(&c, c.Mode)
	}
	if w.MTU != nil {
		if *w.MTU < 576 || *w.MTU > 1500 {
			return Config{}, errors.New("config: mtu must be 576-1500")
		}
		c.MTU = *w.MTU
	}
	if w.SndWnd != nil {
		if *w.SndWnd < 64 || *w.SndWnd > 2048 {
			return Config{}, errors.New("config: sndwnd must be 64-2048")
		}
		c.SndWnd = *w.SndWnd
	}
	if w.RcvWnd != nil {
		if *w.RcvWnd < 64 || *w.RcvWnd > 2048 {
			return Config{}, errors.New("config: rcvwnd must be 64-2048")
		}
		c.RcvWnd = *w.RcvWnd
	}
	if w.NoDelay != nil {
		if *w.NoDelay != 0 && *w.NoDelay != 1 {
			return Config{}, errors.New("config: nodelay must be 0 or 1")
		}
		c.NoDelay = *w.NoDelay
	}
	if w.Interval != nil {
		if *w.Interval < 10 || *w.Interval > 100 {
			return Config{}, errors.New("config: interval must be 10-100")
		}
		c.Interval = *w.Interval
	}
	if w.Resend != nil {
		if *w.Resend < 0 || *w.Resend > 2 {
			return Config{}, errors.New("config: resend must be 0-2")
		}
		c.Resend = *w.Resend
	}
	if w.NC != nil {
		if *w.NC != 0 && *w.NC != 1 {
			return Config{}, errors.New("config: nc must be 0 or 1")
		}
		c.NC = *w.NC
	}
	if w.AckNoDelay != nil {
		c.AckNoDelay = *w.AckNoDelay
	}
	if w.DSCP != nil {
		if *w.DSCP < 0 || *w.DSCP > 63 {
			return Config{}, errors.New("config: dscp must be 0-63")
		}
		c.DSCP = *w.DSCP
	}

	applyOverrides(&c, ov)
	if c.MTU < 1280 {
		c.Warnings = append(c.Warnings, "MTU below 1280 may break some networks")
	}
	return c, nil
}

func applyMode(c *Config, mode string) {
	switch mode {
	case "normal":
		c.NoDelay, c.Interval, c.Resend, c.NC = 0, 40, 2, 1
	case "fast":
		c.NoDelay, c.Interval, c.Resend, c.NC = 0, 30, 2, 1
	case "fast2":
		c.NoDelay, c.Interval, c.Resend, c.NC = 1, 20, 2, 1
	case "fast3":
		c.NoDelay, c.Interval, c.Resend, c.NC = 1, 10, 2, 1
	}
}

func applyOverrides(c *Config, ov Overrides) {
	if ov.MTU != nil {
		c.MTU = clamp(*ov.MTU, 576, 1500)
	}
	if ov.SndWnd != nil {
		c.SndWnd = clamp(*ov.SndWnd, 64, 2048)
	}
	if ov.RcvWnd != nil {
		c.RcvWnd = clamp(*ov.RcvWnd, 64, 2048)
	}
	if ov.NoDelay != nil {
		c.NoDelay = clamp(*ov.NoDelay, 0, 1)
	}
	if ov.Interval != nil {
		c.Interval = clamp(*ov.Interval, 10, 100)
	}
	if ov.Resend != nil {
		c.Resend = clamp(*ov.Resend, 0, 2)
	}
	if ov.NC != nil {
		c.NC = clamp(*ov.NC, 0, 1)
	}
	if ov.AckNoDelay != nil {
		c.AckNoDelay = *ov.AckNoDelay
	}
	if ov.DSCP != nil {
		c.DSCP = clamp(*ov.DSCP, 0, 63)
	}
}

// ClampOverrides returns overrides with every set value inside its safe range.
// Unset fields stay nil.
func ClampOverrides(ov Overrides) Overrides {
	out := ov
	if ov.MTU != nil {
		v := clamp(*ov.MTU, 576, 1500)
		out.MTU = &v
	}
	if ov.SndWnd != nil {
		v := clamp(*ov.SndWnd, 64, 2048)
		out.SndWnd = &v
	}
	if ov.RcvWnd != nil {
		v := clamp(*ov.RcvWnd, 64, 2048)
		out.RcvWnd = &v
	}
	if ov.NoDelay != nil {
		v := clamp(*ov.NoDelay, 0, 1)
		out.NoDelay = &v
	}
	if ov.Interval != nil {
		v := clamp(*ov.Interval, 10, 100)
		out.Interval = &v
	}
	if ov.Resend != nil {
		v := clamp(*ov.Resend, 0, 2)
		out.Resend = &v
	}
	if ov.NC != nil {
		v := clamp(*ov.NC, 0, 1)
		out.NC = &v
	}
	if ov.DSCP != nil {
		v := clamp(*ov.DSCP, 0, 63)
		out.DSCP = &v
	}
	if ov.AckNoDelay != nil {
		v := *ov.AckNoDelay
		out.AckNoDelay = &v
	} else {
		out.AckNoDelay = nil
	}
	return out
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func checkFEC(data, parity int) error {
	if data == 0 && parity == 0 {
		return nil
	}
	if data < 1 || data > 128 || parity < 1 || parity > 128 {
		return errors.New("config: datashard and parityshard must both be 0, or both be 1-128")
	}
	if data+parity > 256 {
		return errors.New("config: datashard + parityshard must be at most 256")
	}
	return nil
}

// EndpointHost accepts a DNS name or a public IP literal. DNS answers are
// filtered again at dial time.
func EndpointHost(raw string) (string, error) {
	return EndpointHostWithPolicy(raw, nil)
}

// EndpointHostWithPolicy validates a tunnel endpoint using policy. Developer
// mode permits non-public hosts and logs a warning.
func EndpointHostWithPolicy(raw string, policy *security.Policy) (string, error) {
	return security.NormalizeEndpointHost(raw, policy)
}

var allowedCrypt = map[string]bool{
	"aes": true, "aes-128": true, "aes-192": true, "aes-256": true,
	"blowfish": true, "twofish": true, "cast5": true, "3des": true,
	"xtea": true, "salsa20": true, "sm4": true, "tea": true, "xor": true,
}

var allowedMode = map[string]bool{
	"": true, "normal": true, "fast": true, "fast2": true, "fast3": true,
}

// Fingerprint identifies an effective config, including the secret. It is
// used only as a cache key and is never logged.
func (c Config) Fingerprint() string {
	var b strings.Builder
	for _, v := range []string{
		c.Host, strconv.Itoa(c.Port), c.Crypt, c.Key,
		strconv.Itoa(c.DataShard), strconv.Itoa(c.ParityShard),
		strconv.FormatBool(c.NoComp), strconv.Itoa(c.SmuxVer), c.Mode,
		strconv.Itoa(c.MTU), strconv.Itoa(c.SndWnd), strconv.Itoa(c.RcvWnd),
		strconv.Itoa(c.NoDelay), strconv.Itoa(c.Interval), strconv.Itoa(c.Resend),
		strconv.Itoa(c.NC), strconv.FormatBool(c.AckNoDelay), strconv.Itoa(c.DSCP),
	} {
		b.WriteString(strconv.Itoa(len(v)))
		b.WriteByte(':')
		b.WriteString(v)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// Metadata returns the two agreeing KCP metadata layers. GOST overwrites
// nested values with flat keys, so every flat key present here must carry the
// same value as its nested counterpart.
func (c Config) Metadata() map[string]any {
	config := map[string]any{
		"key":         c.Key,
		"crypt":       c.Crypt,
		"mode":        "",
		"mtu":         c.MTU,
		"sndwnd":      c.SndWnd,
		"rcvwnd":      c.RcvWnd,
		"datashard":   c.DataShard,
		"parityshard": c.ParityShard,
		"dscp":        c.DSCP,
		"nocomp":      c.NoComp,
		"acknodelay":  c.AckNoDelay,
		"nodelay":     c.NoDelay,
		"interval":    c.Interval,
		"resend":      c.Resend,
		"nc":          c.NC,
		"sockbuf":     1 << 20,
		"smuxver":     c.SmuxVer,
		"smuxbuf":     1 << 20,
		"streambuf":   1 << 19,
		"keepalive":   10,
	}
	return map[string]any{
		"kcp.config":    config,
		"kcp.key":       c.Key,
		"kcp.crypt":     c.Crypt,
		"kcp.mode":      "",
		"kcp.keepalive": 10,
		"kcp.interval":  c.Interval,
		"kcp.mtu":       c.MTU,
		"kcp.rcvwnd":    c.RcvWnd,
		"kcp.sndwnd":    c.SndWnd,
		"kcp.smuxver":   c.SmuxVer,
		"kcp.smuxbuf":   1 << 20,
		"kcp.streambuf": 1 << 19,
		"kcp.nocomp":    c.NoComp,
	}
}

// RedactedKey masks the key for UI display.
func RedactedKey(key string) string {
	if key == "" {
		return ""
	}
	return "********"
}

// String returns a log-safe description of the config.
func (c Config) String() string {
	return fmt.Sprintf("tunnel %s:%d crypt=%s mode=%s mtu=%d", c.Host, c.Port, c.Crypt, c.Mode, c.MTU)
}
