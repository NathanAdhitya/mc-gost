package config

import (
	"strings"
	"testing"
)

func TestParseOverridesDefaultsAndExplicitValues(t *testing.T) {
	ov, err := ParseOverrides([]byte(`{}`))
	if err != nil {
		t.Fatalf("ParseOverrides empty: %v", err)
	}
	if ov != (Overrides{}) {
		t.Fatalf("empty overrides produced values: %+v", ov)
	}

	ov, err = ParseOverrides([]byte(`{
		"mtu": 0,
		"sndwnd": 0,
		"rcvwnd": 1,
		"nodelay": 0,
		"interval": 10,
		"resend": 0,
		"nc": 0,
		"acknodelay": false,
		"dscp": 0
	}`))
	if err != nil {
		t.Fatalf("ParseOverrides explicit: %v", err)
	}
	checkInt := func(name string, got *int, want int) {
		t.Helper()
		if got == nil || *got != want {
			t.Errorf("%s = %v, want %d", name, got, want)
		}
	}
	checkInt("mtu", ov.MTU, 576)
	checkInt("sndwnd", ov.SndWnd, 64)
	checkInt("rcvwnd", ov.RcvWnd, 64)
	checkInt("nodelay", ov.NoDelay, 0)
	checkInt("interval", ov.Interval, 10)
	checkInt("resend", ov.Resend, 0)
	checkInt("nc", ov.NC, 0)
	checkInt("dscp", ov.DSCP, 0)
	if ov.AckNoDelay == nil || *ov.AckNoDelay {
		t.Errorf("acknodelay = %v, want false", ov.AckNoDelay)
	}
}

func TestParseOverridesClampsEveryField(t *testing.T) {
	ov, err := ParseOverrides([]byte(`{
		"mtu": 99999,
		"sndwnd": -5,
		"rcvwnd": 99999,
		"nodelay": 7,
		"interval": 5,
		"resend": 99,
		"nc": -1,
		"acknodelay": true,
		"dscp": 999
	}`))
	if err != nil {
		t.Fatalf("ParseOverrides clamp: %v", err)
	}
	if ov.MTU == nil || *ov.MTU != 1500 {
		t.Errorf("mtu = %v, want 1500", ov.MTU)
	}
	if ov.SndWnd == nil || *ov.SndWnd != 64 {
		t.Errorf("sndwnd = %v, want 64", ov.SndWnd)
	}
	if ov.RcvWnd == nil || *ov.RcvWnd != 2048 {
		t.Errorf("rcvwnd = %v, want 2048", ov.RcvWnd)
	}
	if ov.NoDelay == nil || *ov.NoDelay != 1 {
		t.Errorf("nodelay = %v, want 1", ov.NoDelay)
	}
	if ov.Interval == nil || *ov.Interval != 10 {
		t.Errorf("interval = %v, want 10", ov.Interval)
	}
	if ov.Resend == nil || *ov.Resend != 2 {
		t.Errorf("resend = %v, want 2", ov.Resend)
	}
	if ov.NC == nil || *ov.NC != 0 {
		t.Errorf("nc = %v, want 0", ov.NC)
	}
	if ov.AckNoDelay == nil || !*ov.AckNoDelay {
		t.Errorf("acknodelay = %v, want true", ov.AckNoDelay)
	}
	if ov.DSCP == nil || *ov.DSCP != 63 {
		t.Errorf("dscp = %v, want 63", ov.DSCP)
	}
}

func TestParseOverridesRejectsInvalidInput(t *testing.T) {
	cases := map[string]string{
		"empty":             ``,
		"whitespace":        "  \n\t",
		"not object":        `[]`,
		"null body":         `null`,
		"string body":       `"x"`,
		"number body":       `1`,
		"unknown field":     `{"unknown":1}`,
		"authoritative":     `{"host":"tunnel.example.com"}`,
		"wrong type int":    `{"mtu":"1350"}`,
		"fraction":          `{"mtu":1350.5}`,
		"exponent":          `{"mtu":1e3}`,
		"null int":          `{"mtu":null}`,
		"overflow int":      `{"mtu":999999999999999999999999}`,
		"bool as int":       `{"nodelay":true}`,
		"int as bool":       `{"acknodelay":1}`,
		"null bool":         `{"acknodelay":null}`,
		"string bool":       `{"acknodelay":"false"}`,
		"array value":       `{"mtu":[1]}`,
		"object value":      `{"mtu":{}}`,
		"trailing object":   `{}{}`,
		"trailing token":    `{} trailing`,
		"trailing garbage":  `{"mtu":1350} x`,
		"syntax":            `{"mtu":}`,
		"duplicate-ish gap": `{,"mtu":1350}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if ov, err := ParseOverrides([]byte(body)); err == nil {
				t.Fatalf("accepted invalid overrides %q: %+v", body, ov)
			}
		})
	}
}

func TestParseOverridesBoundsInput(t *testing.T) {
	body := `{"mtu":1350}` + strings.Repeat(" ", MaxOverrides)
	if _, err := ParseOverrides([]byte(body)); err == nil {
		t.Fatal("accepted oversized overrides")
	}
}
