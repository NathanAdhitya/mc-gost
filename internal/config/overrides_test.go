package config

import (
	"fmt"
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

type overrideFieldCase struct {
	name      string
	jsonKey   string
	min, max  int
	strictErr string
	isBool    bool
	ovInt     func(*Overrides) **int
	cfgInt    func(*Config) *int
	ovBool    func(*Overrides) **bool
	cfgBool   func(*Config) *bool
}

func overrideFieldCases() []overrideFieldCase {
	return []overrideFieldCase{
		{
			name: "mtu", jsonKey: "mtu", min: 576, max: 1500,
			strictErr: "config: mtu must be 576-1500",
			ovInt:     func(o *Overrides) **int { return &o.MTU },
			cfgInt:    func(c *Config) *int { return &c.MTU },
		},
		{
			name: "sndwnd", jsonKey: "sndwnd", min: 64, max: 2048,
			strictErr: "config: sndwnd must be 64-2048",
			ovInt:     func(o *Overrides) **int { return &o.SndWnd },
			cfgInt:    func(c *Config) *int { return &c.SndWnd },
		},
		{
			name: "rcvwnd", jsonKey: "rcvwnd", min: 64, max: 2048,
			strictErr: "config: rcvwnd must be 64-2048",
			ovInt:     func(o *Overrides) **int { return &o.RcvWnd },
			cfgInt:    func(c *Config) *int { return &c.RcvWnd },
		},
		{
			name: "nodelay", jsonKey: "nodelay", min: 0, max: 1,
			strictErr: "config: nodelay must be 0 or 1",
			ovInt:     func(o *Overrides) **int { return &o.NoDelay },
			cfgInt:    func(c *Config) *int { return &c.NoDelay },
		},
		{
			name: "interval", jsonKey: "interval", min: 10, max: 100,
			strictErr: "config: interval must be 10-100",
			ovInt:     func(o *Overrides) **int { return &o.Interval },
			cfgInt:    func(c *Config) *int { return &c.Interval },
		},
		{
			name: "resend", jsonKey: "resend", min: 0, max: 2,
			strictErr: "config: resend must be 0-2",
			ovInt:     func(o *Overrides) **int { return &o.Resend },
			cfgInt:    func(c *Config) *int { return &c.Resend },
		},
		{
			name: "nc", jsonKey: "nc", min: 0, max: 1,
			strictErr: "config: nc must be 0 or 1",
			ovInt:     func(o *Overrides) **int { return &o.NC },
			cfgInt:    func(c *Config) *int { return &c.NC },
		},
		{
			name: "acknodelay", jsonKey: "acknodelay", min: 0, max: 1,
			isBool:  true,
			ovBool:  func(o *Overrides) **bool { return &o.AckNoDelay },
			cfgBool: func(c *Config) *bool { return &c.AckNoDelay },
		},
		{
			name: "dscp", jsonKey: "dscp", min: 0, max: 63,
			strictErr: "config: dscp must be 0-63",
			ovInt:     func(o *Overrides) **int { return &o.DSCP },
			cfgInt:    func(c *Config) *int { return &c.DSCP },
		},
	}
}

func setOverrideTestValue(tc overrideFieldCase, ov *Overrides, v int) {
	if tc.isBool {
		b := v != 0
		*tc.ovBool(ov) = &b
		return
	}
	vv := v
	*tc.ovInt(ov) = &vv
}

func overrideTestValue(tc overrideFieldCase, ov *Overrides) (int, bool) {
	if tc.isBool {
		p := *tc.ovBool(ov)
		if p == nil {
			return 0, false
		}
		if *p {
			return 1, true
		}
		return 0, true
	}
	p := *tc.ovInt(ov)
	if p == nil {
		return 0, false
	}
	return *p, true
}

func overrideTestPtr(tc overrideFieldCase, ov *Overrides) any {
	if tc.isBool {
		return *tc.ovBool(ov)
	}
	return *tc.ovInt(ov)
}

func TestOverrideBoundsSharedAcrossValidationClampAndApply(t *testing.T) {
	for _, tc := range overrideFieldCases() {
		t.Run(tc.name, func(t *testing.T) {
			valueJSON := func(v int) string {
				if tc.isBool {
					return fmt.Sprintf("%t", v != 0)
				}
				return fmt.Sprintf("%d", v)
			}
			getConfig := func(c Config) int {
				if tc.isBool {
					if *tc.cfgBool(&c) {
						return 1
					}
					return 0
				}
				return *tc.cfgInt(&c)
			}
			setConfig := func(c *Config, v int) {
				if tc.isBool {
					*tc.cfgBool(c) = v != 0
					return
				}
				*tc.cfgInt(c) = v
			}

			// Strict server parsing accepts the exact bounds.
			for _, v := range []int{tc.min, tc.max} {
				body := validJSON(fmt.Sprintf(`%q:%s`, tc.jsonKey, valueJSON(v)))
				cfg, err := Parse([]byte(body))
				if err != nil {
					t.Fatalf("Parse(%s=%d): %v", tc.jsonKey, v, err)
				}
				if got := getConfig(cfg); got != v {
					t.Errorf("Parse(%s=%d) = %d", tc.jsonKey, v, got)
				}
			}

			if !tc.isBool {
				// Strict server parsing rejects out-of-range values with the
				// existing error text.
				for _, v := range []int{tc.min - 1, tc.max + 1} {
					body := validJSON(fmt.Sprintf(`%q:%d`, tc.jsonKey, v))
					_, err := Parse([]byte(body))
					if err == nil {
						t.Fatalf("Parse(%s=%d) accepted out-of-range value", tc.jsonKey, v)
					}
					if err.Error() != tc.strictErr {
						t.Errorf("Parse(%s=%d) error = %q, want %q", tc.jsonKey, v, err, tc.strictErr)
					}
				}

				tests := []struct {
					in   int
					want int
				}{
					{tc.min - 100, tc.min},
					{tc.min, tc.min},
					{tc.max, tc.max},
					{tc.max + 100, tc.max},
				}
				for _, test := range tests {
					ov := Overrides{}
					setOverrideTestValue(tc, &ov, test.in)

					clamped := ov.Clamp()
					got, ok := overrideTestValue(tc, &clamped)
					if !ok || got != test.want {
						t.Errorf("Clamp(%d) = %d (set=%v), want %d", test.in, got, ok, test.want)
					}
					if after, _ := overrideTestValue(tc, &ov); after != test.in {
						t.Errorf("Clamp mutated input %d to %d", test.in, after)
					}

					cfg := Config{}
					initial := tc.max
					if test.want == tc.max {
						initial = tc.min
					}
					setConfig(&cfg, initial)
					ov.Apply(&cfg)
					if got := getConfig(cfg); got != test.want {
						t.Errorf("Apply(%d) on %d = %d, want %d", test.in, initial, got, test.want)
					}

					parsed, err := ParseWithOverrides([]byte(validJSON("")), ov)
					if err != nil {
						t.Fatalf("ParseWithOverrides(%d): %v", test.in, err)
					}
					if got := getConfig(parsed); got != test.want {
						t.Errorf("ParseWithOverrides(%d) = %d, want %d", test.in, got, test.want)
					}
				}
			} else {
				for _, v := range []int{0, 1} {
					ov := Overrides{}
					setOverrideTestValue(tc, &ov, v)

					clamped := ov.Clamp()
					got, ok := overrideTestValue(tc, &clamped)
					if !ok || got != v {
						t.Errorf("Clamp(bool=%d) = %d (set=%v)", v, got, ok)
					}

					cfg := Config{}
					setConfig(&cfg, 1-v)
					ov.Apply(&cfg)
					if got := getConfig(cfg); got != v {
						t.Errorf("Apply(bool=%d) = %d", v, got)
					}

					parsed, err := ParseWithOverrides([]byte(validJSON("")), ov)
					if err != nil {
						t.Fatalf("ParseWithOverrides(bool=%d): %v", v, err)
					}
					if got := getConfig(parsed); got != v {
						t.Errorf("ParseWithOverrides(bool=%d) = %d", v, got)
					}
				}
			}
		})
	}
}

func TestOverridesCloneIndependent(t *testing.T) {
	fields := overrideFieldCases()

	var original Overrides
	for _, tc := range fields {
		setOverrideTestValue(tc, &original, tc.max)
	}
	clone := original.Clone()
	if !original.Equal(clone) {
		t.Fatal("clone is not equal to original")
	}
	for _, tc := range fields {
		if got, ok := overrideTestValue(tc, &clone); !ok || got != tc.max {
			t.Errorf("clone %s = %d (set=%v), want %d", tc.name, got, ok, tc.max)
		}
		if overrideTestPtr(tc, &original) == overrideTestPtr(tc, &clone) {
			t.Errorf("clone %s shares pointer with original", tc.name)
		}
	}

	// Mutating every clone field must not affect the original.
	for _, tc := range fields {
		setOverrideTestValue(tc, &clone, tc.min)
	}
	for _, tc := range fields {
		if got, ok := overrideTestValue(tc, &original); !ok || got != tc.max {
			t.Errorf("mutating clone changed original %s = %d (set=%v), want %d", tc.name, got, ok, tc.max)
		}
	}

	// Explicit zero/false values stay set and independent when cloned.
	var explicitZero Overrides
	for _, tc := range fields {
		setOverrideTestValue(tc, &explicitZero, tc.min)
	}
	zeroClone := explicitZero.Clone()
	if !explicitZero.Equal(zeroClone) {
		t.Fatal("zero-value clone is not equal to original")
	}
	for _, tc := range fields {
		if got, ok := overrideTestValue(tc, &zeroClone); !ok || got != tc.min {
			t.Errorf("zero clone %s = %d (set=%v), want %d", tc.name, got, ok, tc.min)
		}
		if overrideTestPtr(tc, &explicitZero) == overrideTestPtr(tc, &zeroClone) {
			t.Errorf("zero clone %s shares pointer with original", tc.name)
		}
	}

	empty := (Overrides{}).Clone()
	if !(Overrides{}).Equal(empty) {
		t.Error("empty clone did not stay empty")
	}
}

func TestOverridesEqual(t *testing.T) {
	if !(Overrides{}).Equal(Overrides{}) {
		t.Fatal("empty overrides not equal")
	}
	for _, tc := range overrideFieldCases() {
		t.Run(tc.name, func(t *testing.T) {
			var unset, zero, min, min2, max Overrides
			setOverrideTestValue(tc, &zero, 0)
			setOverrideTestValue(tc, &min, tc.min)
			setOverrideTestValue(tc, &min2, tc.min)
			setOverrideTestValue(tc, &max, tc.max)

			if unset.Equal(zero) {
				t.Error("nil equals pointer to zero/false")
			}
			if zero.Equal(unset) {
				t.Error("pointer to zero/false equals nil")
			}
			if !unset.Equal(Overrides{}) {
				t.Error("unset not equal to empty overrides")
			}
			if !min.Equal(min2) {
				t.Error("separate pointers with same value not equal")
			}
			if min.Equal(max) || max.Equal(min) {
				t.Error("different explicit values compared equal")
			}
			if tc.min == 0 && !zero.Equal(min) {
				t.Error("pointer to zero/false not equal to explicit min value")
			}
		})
	}
}
