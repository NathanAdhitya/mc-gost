package config

import (
	"encoding/hex"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"mc-gost/internal/security"
)

func validJSON(extra string) string {
	body := `{"version":1,"host":"tunnel.example.com","port":8443,"crypt":"aes","key":"0123456789abcdef","datashard":10,"parityshard":3,"nocomp":false,"smuxver":1,"mode":"fast","mtu":1350,"sndwnd":1024,"rcvwnd":1024,"nodelay":0,"interval":30,"resend":2,"nc":1,"acknodelay":false,"dscp":0`
	if extra != "" {
		body += "," + extra
	}
	return body + "}"
}

func intp(v int) *int { return &v }

func TestParse(t *testing.T) {
	c, err := Parse([]byte(validJSON("")), Overrides{}, nil)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if c.Host != "tunnel.example.com" || c.Port != 8443 || c.MTU != 1350 {
		t.Fatalf("unexpected config: %+v", c)
	}
	if c.Key != "0123456789abcdef" {
		t.Fatal("key not preserved")
	}
}

func TestParseDefaultsAndPresets(t *testing.T) {
	body := `{"version":1,"host":"tunnel.example.com","port":8443,"crypt":"AES","key":"0123456789abcdef","mode":"fast3"}`
	c, err := Parse([]byte(body), Overrides{}, nil)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if c.Crypt != "aes" {
		t.Errorf("crypt = %q", c.Crypt)
	}
	if c.NoDelay != 1 || c.Interval != 10 || c.Resend != 2 || c.NC != 1 {
		t.Errorf("fast3 preset not applied: %+v", c)
	}
	if c.MTU != 1350 || c.SndWnd != 1024 || c.RcvWnd != 1024 || c.SmuxVer != 1 {
		t.Errorf("defaults not applied: %+v", c)
	}
}

func TestExplicitValuesBeatPreset(t *testing.T) {
	body := `{"version":1,"host":"tunnel.example.com","port":8443,"crypt":"aes","key":"0123456789abcdef","mode":"fast3","interval":55,"mtu":1200}`
	c, err := Parse([]byte(body), Overrides{}, nil)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if c.Interval != 55 || c.MTU != 1200 {
		t.Errorf("explicit values not applied: %+v", c)
	}
	if len(c.Warnings) == 0 {
		t.Error("expected MTU warning")
	}
}

func TestOverridesBeatServerAndClamp(t *testing.T) {
	c, err := Parse([]byte(validJSON("")), Overrides{
		MTU:      intp(9000),
		SndWnd:   intp(1),
		Interval: intp(5),
		DSCP:     intp(99),
		NoDelay:  intp(7),
	}, nil)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if c.MTU != 1500 || c.SndWnd != 64 || c.Interval != 10 || c.DSCP != 63 || c.NoDelay != 1 {
		t.Errorf("overrides not clamped: %+v", c)
	}
}

func TestOverridesDoNotTouchAuthoritative(t *testing.T) {
	ov := Overrides{}
	c, err := Parse([]byte(validJSON("")), ov, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Crypt != "aes" || c.Key == "" || c.Port != 8443 {
		t.Fatalf("authoritative fields changed: %+v", c)
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]string{
		"unknown field": validJSON(`"target":"evil.example.net"`),
		"trailing":      validJSON("") + `{}`,
		"version":       strings.Replace(validJSON(""), `"version":1`, `"version":2`, 1),
		"missing host":  `{"version":1,"port":8443,"crypt":"aes","key":"0123456789abcdef"}`,
		"private host":  `{"version":1,"host":"127.0.0.1","port":8443,"crypt":"aes","key":"0123456789abcdef"}`,
		"port":          `{"version":1,"host":"tunnel.example.com","port":0,"crypt":"aes","key":"0123456789abcdef"}`,
		"crypt none":    `{"version":1,"host":"tunnel.example.com","port":8443,"crypt":"none","key":"0123456789abcdef"}`,
		"short key":     `{"version":1,"host":"tunnel.example.com","port":8443,"crypt":"aes","key":"short"}`,
		"fec one sided": validJSON(`"datashard":0,"parityshard":3`),
		"fec sum":       validJSON(`"datashard":128,"parityshard":129`),
		"mode":          validJSON(`"mode":"turbo"`),
		"mtu low":       validJSON(`"mtu":500`),
		"interval high": validJSON(`"interval":101`),
		"dscp":          validJSON(`"dscp":64`),
		"smuxver":       validJSON(`"smuxver":3`),
		"float":         validJSON(`"mtu":1350.5`),
		"wrong type":    validJSON(`"nocomp":"yes"`),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(body), Overrides{}, nil); err == nil {
				t.Fatalf("accepted invalid config: %s", body)
			}
		})
	}
}

func TestParseDeveloperModePrivateEndpoint(t *testing.T) {
	body := `{"version":1,"host":"127.0.0.1","port":8443,"crypt":"aes","key":"0123456789abcdef"}`
	if _, err := Parse([]byte(body), Overrides{}, nil); err == nil {
		t.Fatal("strict parse accepted a loopback tunnel endpoint")
	}
	var warning string
	p := security.NewPolicy(func(format string, args ...any) {
		warning = fmt.Sprintf(format, args...)
	})
	p.SetDeveloperMode(true)
	cfg, err := Parse([]byte(body), Overrides{}, p)
	if err != nil {
		t.Fatalf("developer parse rejected loopback endpoint: %v", err)
	}
	if cfg.Host != "127.0.0.1" {
		t.Fatalf("host = %q", cfg.Host)
	}
	if !strings.Contains(warning, "developer mode:") {
		t.Fatalf("warning = %q", warning)
	}
}

func TestMetadataLayersAgree(t *testing.T) {
	c, err := Parse([]byte(validJSON("")), Overrides{MTU: intp(1300), Interval: intp(45)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	md := c.Metadata()
	nested, ok := md["kcp.config"].(map[string]any)
	if !ok {
		t.Fatal("kcp.config missing")
	}
	checks := []struct {
		nestedKey string
		flatKey   string
		want      any
	}{
		{"key", "kcp.key", c.Key},
		{"crypt", "kcp.crypt", c.Crypt},
		{"mtu", "kcp.mtu", c.MTU},
		{"sndwnd", "kcp.sndwnd", c.SndWnd},
		{"rcvwnd", "kcp.rcvwnd", c.RcvWnd},
		{"interval", "kcp.interval", c.Interval},
		{"smuxver", "kcp.smuxver", c.SmuxVer},
		{"nocomp", "kcp.nocomp", c.NoComp},
		{"keepalive", "kcp.keepalive", 10},
		{"smuxbuf", "kcp.smuxbuf", 1 << 20},
		{"streambuf", "kcp.streambuf", 1 << 19},
	}
	for _, ch := range checks {
		if nested[ch.nestedKey] != ch.want {
			t.Errorf("nested %s = %v, want %v", ch.nestedKey, nested[ch.nestedKey], ch.want)
		}
		if md[ch.flatKey] != ch.want {
			t.Errorf("flat %s = %v, want %v", ch.flatKey, md[ch.flatKey], ch.want)
		}
	}
	if md["kcp.mode"] != "" || nested["mode"] != "" {
		t.Error("kcp.mode must be empty so Init does not overwrite tuning")
	}
	if nested["sockbuf"] != 1<<20 {
		t.Error("sockbuf missing from nested config")
	}
	for _, k := range []string{"nodelay", "resend", "nc", "acknodelay", "dscp", "datashard", "parityshard"} {
		if _, ok := nested[k]; !ok {
			t.Errorf("nested config missing %s", k)
		}
	}
}

func TestFingerprintIncludesKey(t *testing.T) {
	a, _ := Parse([]byte(validJSON("")), Overrides{}, nil)
	b := a
	b.Key = "different-key-123"
	if a.Fingerprint() == b.Fingerprint() {
		t.Fatal("fingerprint ignored key change")
	}
	if RedactedKey(a.Key) == a.Key {
		t.Fatal("key not redacted")
	}
}

func TestMetadataExactFlatKeysTypesAndAgreement(t *testing.T) {
	wantOrder := []string{
		"key", "crypt", "mode", "keepalive", "interval", "mtu", "rcvwnd",
		"sndwnd", "smuxver", "smuxbuf", "streambuf", "nocomp",
	}
	if len(kcpFlatKeys) != len(wantOrder) {
		t.Fatalf("flat key table has %d keys, want %d", len(kcpFlatKeys), len(wantOrder))
	}
	for i, want := range wantOrder {
		if kcpFlatKeys[i] != want {
			t.Errorf("flat key[%d] = %q, want %q", i, kcpFlatKeys[i], want)
		}
	}

	c := Config{
		Version: 1, Host: "tunnel.example.com", Port: 8443,
		Crypt: "aes", Key: "0123456789abcdef",
		DataShard: 10, ParityShard: 3, NoComp: true, SmuxVer: 2, Mode: "fast",
		MTU: 1300, SndWnd: 512, RcvWnd: 768,
		NoDelay: 1, Interval: 45, Resend: 1, NC: 1,
		AckNoDelay: true, DSCP: 42,
	}
	md := c.Metadata()
	if len(md) != 1+len(wantOrder) {
		t.Fatalf("metadata has %d keys, want %d", len(md), 1+len(wantOrder))
	}
	nested, ok := md["kcp.config"].(map[string]any)
	if !ok {
		t.Fatal("kcp.config missing or not a map")
	}

	expectedNested := []struct {
		key  string
		want any
	}{
		{"key", c.Key},
		{"crypt", c.Crypt},
		{"mode", ""},
		{"mtu", c.MTU},
		{"sndwnd", c.SndWnd},
		{"rcvwnd", c.RcvWnd},
		{"datashard", c.DataShard},
		{"parityshard", c.ParityShard},
		{"dscp", c.DSCP},
		{"nocomp", c.NoComp},
		{"acknodelay", c.AckNoDelay},
		{"nodelay", c.NoDelay},
		{"interval", c.Interval},
		{"resend", c.Resend},
		{"nc", c.NC},
		{"sockbuf", 1 << 20},
		{"smuxver", c.SmuxVer},
		{"smuxbuf", 1 << 20},
		{"streambuf", 1 << 19},
		{"keepalive", 10},
	}
	if len(nested) != len(expectedNested) {
		t.Fatalf("nested config has %d keys, want %d", len(nested), len(expectedNested))
	}
	for _, tc := range expectedNested {
		got, ok := nested[tc.key]
		if !ok {
			t.Errorf("nested config missing %q", tc.key)
			continue
		}
		if reflect.TypeOf(got) != reflect.TypeOf(tc.want) {
			t.Errorf("nested %q type = %T, want %T", tc.key, got, tc.want)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("nested %q = %v, want %v", tc.key, got, tc.want)
		}
	}

	for _, key := range wantOrder {
		flatKey := "kcp." + key
		got, ok := md[flatKey]
		if !ok {
			t.Errorf("flat %q missing", flatKey)
			continue
		}
		want := nested[key]
		if !reflect.DeepEqual(got, want) {
			t.Errorf("flat %q = %v, nested %q = %v", flatKey, got, key, want)
		}
		if reflect.TypeOf(got) != reflect.TypeOf(want) {
			t.Errorf("flat %q type = %T, nested %q type = %T", flatKey, got, key, want)
		}
	}

	for _, key := range []string{
		"nodelay", "resend", "nc", "acknodelay", "dscp", "datashard", "parityshard", "sockbuf",
	} {
		if _, ok := nested[key]; !ok {
			t.Errorf("nested-only key %q missing from nested config", key)
		}
		if _, ok := md["kcp."+key]; ok {
			t.Errorf("nested-only key %q must not be flat", key)
		}
	}
}

func TestFingerprintCoversEveryConfigField(t *testing.T) {
	base := Config{
		Version: 1, Host: "tunnel.example.com", Port: 8443,
		Crypt: "aes", Key: "0123456789abcdef",
		DataShard: 10, ParityShard: 3, NoComp: false, SmuxVer: 1, Mode: "fast",
		MTU: 1350, SndWnd: 1024, RcvWnd: 1024,
		NoDelay: 0, Interval: 30, Resend: 2, NC: 1,
		AckNoDelay: false, DSCP: 0,
	}
	fp := base.Fingerprint()
	if len(fp) != 64 {
		t.Fatalf("fingerprint length = %d, want 64", len(fp))
	}
	if _, err := hex.DecodeString(fp); err != nil {
		t.Fatalf("fingerprint is not hex: %v", err)
	}
	if base.Fingerprint() != fp {
		t.Fatal("fingerprint is not deterministic")
	}

	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"Version", func(c *Config) { c.Version = 2 }},
		{"Host", func(c *Config) { c.Host = "other.example.com" }},
		{"Port", func(c *Config) { c.Port = 8444 }},
		{"Crypt", func(c *Config) { c.Crypt = "xor" }},
		{"Key", func(c *Config) { c.Key = "fedcba9876543210" }},
		{"DataShard", func(c *Config) { c.DataShard = 11 }},
		{"ParityShard", func(c *Config) { c.ParityShard = 4 }},
		{"NoComp", func(c *Config) { c.NoComp = true }},
		{"SmuxVer", func(c *Config) { c.SmuxVer = 2 }},
		{"Mode", func(c *Config) { c.Mode = "fast3" }},
		{"MTU", func(c *Config) { c.MTU = 1301 }},
		{"SndWnd", func(c *Config) { c.SndWnd = 1025 }},
		{"RcvWnd", func(c *Config) { c.RcvWnd = 1025 }},
		{"NoDelay", func(c *Config) { c.NoDelay = 1 }},
		{"Interval", func(c *Config) { c.Interval = 31 }},
		{"Resend", func(c *Config) { c.Resend = 1 }},
		{"NC", func(c *Config) { c.NC = 0 }},
		{"AckNoDelay", func(c *Config) { c.AckNoDelay = true }},
		{"DSCP", func(c *Config) { c.DSCP = 1 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mutated := base
			tc.mutate(&mutated)
			if mutated.Fingerprint() == fp {
				t.Errorf("changing %s did not change fingerprint", tc.name)
			}
		})
	}

	withWarnings := base
	withWarnings.Warnings = []string{"MTU below 1280 may break some networks"}
	if withWarnings.Fingerprint() != fp {
		t.Error("Warnings changed fingerprint")
	}
	withWarnings.Warnings = append(withWarnings.Warnings, "another warning")
	if withWarnings.Fingerprint() != fp {
		t.Error("appending Warnings changed fingerprint")
	}
}
