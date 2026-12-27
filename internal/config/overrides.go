package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// MaxOverrides is the maximum size of the headless --overrides JSON argument.
const MaxOverrides = 4 << 10

// Wire keys must match ModConfig.OVERRIDE_KEYS in the mod launcher.
type overridesWire struct {
	MTU        json.RawMessage `json:"mtu"`
	SndWnd     json.RawMessage `json:"sndwnd"`
	RcvWnd     json.RawMessage `json:"rcvwnd"`
	NoDelay    json.RawMessage `json:"nodelay"`
	Interval   json.RawMessage `json:"interval"`
	Resend     json.RawMessage `json:"resend"`
	NC         json.RawMessage `json:"nc"`
	AckNoDelay json.RawMessage `json:"acknodelay"`
	DSCP       json.RawMessage `json:"dscp"`
}

// overrideField describes one user-overridable field and its bounds. The same
// table drives strict server validation, override clamping, and override
// application so those ranges cannot drift apart.
type overrideField struct {
	name      string
	min, max  int
	zeroOrOne bool
	isBool    bool
	wireInt   func(*wire) *int
	wireBool  func(*wire) *bool
	cfgInt    func(*Config) *int
	cfgBool   func(*Config) *bool
	ovInt     func(*Overrides) **int
	ovBool    func(*Overrides) **bool
}

func (f overrideField) validateServer(v int) error {
	if v >= f.min && v <= f.max {
		return nil
	}
	if f.zeroOrOne {
		return fmt.Errorf("config: %s must be 0 or 1", f.name)
	}
	return fmt.Errorf("config: %s must be %d-%d", f.name, f.min, f.max)
}

var overrideFields = []overrideField{
	{
		name: "mtu", min: 576, max: 1500,
		wireInt: func(w *wire) *int { return w.MTU },
		cfgInt:  func(c *Config) *int { return &c.MTU },
		ovInt:   func(o *Overrides) **int { return &o.MTU },
	},
	{
		name: "sndwnd", min: 64, max: 2048,
		wireInt: func(w *wire) *int { return w.SndWnd },
		cfgInt:  func(c *Config) *int { return &c.SndWnd },
		ovInt:   func(o *Overrides) **int { return &o.SndWnd },
	},
	{
		name: "rcvwnd", min: 64, max: 2048,
		wireInt: func(w *wire) *int { return w.RcvWnd },
		cfgInt:  func(c *Config) *int { return &c.RcvWnd },
		ovInt:   func(o *Overrides) **int { return &o.RcvWnd },
	},
	{
		name: "nodelay", min: 0, max: 1, zeroOrOne: true,
		wireInt: func(w *wire) *int { return w.NoDelay },
		cfgInt:  func(c *Config) *int { return &c.NoDelay },
		ovInt:   func(o *Overrides) **int { return &o.NoDelay },
	},
	{
		name: "interval", min: 10, max: 100,
		wireInt: func(w *wire) *int { return w.Interval },
		cfgInt:  func(c *Config) *int { return &c.Interval },
		ovInt:   func(o *Overrides) **int { return &o.Interval },
	},
	{
		name: "resend", min: 0, max: 2,
		wireInt: func(w *wire) *int { return w.Resend },
		cfgInt:  func(c *Config) *int { return &c.Resend },
		ovInt:   func(o *Overrides) **int { return &o.Resend },
	},
	{
		name: "nc", min: 0, max: 1, zeroOrOne: true,
		wireInt: func(w *wire) *int { return w.NC },
		cfgInt:  func(c *Config) *int { return &c.NC },
		ovInt:   func(o *Overrides) **int { return &o.NC },
	},
	{
		name: "acknodelay", min: 0, max: 1, isBool: true,
		wireBool: func(w *wire) *bool { return w.AckNoDelay },
		cfgBool:  func(c *Config) *bool { return &c.AckNoDelay },
		ovBool:   func(o *Overrides) **bool { return &o.AckNoDelay },
	},
	{
		name: "dscp", min: 0, max: 63,
		wireInt: func(w *wire) *int { return w.DSCP },
		cfgInt:  func(c *Config) *int { return &c.DSCP },
		ovInt:   func(o *Overrides) **int { return &o.DSCP },
	},
}

// Clone returns overrides with independent pointer fields.
func (ov Overrides) Clone() Overrides {
	var out Overrides
	for _, f := range overrideFields {
		if f.isBool {
			if p := *f.ovBool(&ov); p != nil {
				v := *p
				*f.ovBool(&out) = &v
			}
			continue
		}
		if p := *f.ovInt(&ov); p != nil {
			v := *p
			*f.ovInt(&out) = &v
		}
	}
	return out
}

// Equal reports whether two overrides have identical set/unset fields and
// values. A nil pointer differs from a pointer to zero or false.
func (ov Overrides) Equal(other Overrides) bool {
	for _, f := range overrideFields {
		if f.isBool {
			a, b := *f.ovBool(&ov), *f.ovBool(&other)
			if (a == nil) != (b == nil) {
				return false
			}
			if a != nil && *a != *b {
				return false
			}
			continue
		}
		a, b := *f.ovInt(&ov), *f.ovInt(&other)
		if (a == nil) != (b == nil) {
			return false
		}
		if a != nil && *a != *b {
			return false
		}
	}
	return true
}

// Clamp returns a cloned copy with every set value inside its safe range.
// Unset fields stay nil and explicit zero/false values remain set.
func (ov Overrides) Clamp() Overrides {
	out := ov.Clone()
	for _, f := range overrideFields {
		if f.isBool {
			continue
		}
		if p := *f.ovInt(&out); p != nil {
			v := clamp(*p, f.min, f.max)
			*f.ovInt(&out) = &v
		}
	}
	return out
}

// Apply copies set overrides into c, clamping them to the same bounds used for
// strict server validation. Unset fields leave c unchanged.
func (ov Overrides) Apply(c *Config) {
	if c == nil {
		return
	}
	for _, f := range overrideFields {
		if f.isBool {
			if p := *f.ovBool(&ov); p != nil {
				*f.cfgBool(c) = *p
			}
			continue
		}
		if p := *f.ovInt(&ov); p != nil {
			*f.cfgInt(c) = clamp(*p, f.min, f.max)
		}
	}
}

// ParseOverrides strictly parses the headless override JSON and clamps every
// supplied value. Unknown keys, wrong types, null values, trailing data, and
// oversized input fail closed. Absent keys stay nil; explicit zero/false values
// remain set.
func ParseOverrides(body []byte) (Overrides, error) {
	if len(body) > MaxOverrides {
		return Overrides{}, fmt.Errorf("overrides: larger than %d bytes", MaxOverrides)
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Overrides{}, errors.New("overrides: must be a JSON object")
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var wire overridesWire
	if err := dec.Decode(&wire); err != nil {
		return Overrides{}, fmt.Errorf("overrides: invalid JSON: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return Overrides{}, errors.New("overrides: invalid JSON: trailing data")
	}

	var ov Overrides
	var err error
	if ov.MTU, err = parseOverrideInt("mtu", wire.MTU); err != nil {
		return Overrides{}, err
	}
	if ov.SndWnd, err = parseOverrideInt("sndwnd", wire.SndWnd); err != nil {
		return Overrides{}, err
	}
	if ov.RcvWnd, err = parseOverrideInt("rcvwnd", wire.RcvWnd); err != nil {
		return Overrides{}, err
	}
	if ov.NoDelay, err = parseOverrideInt("nodelay", wire.NoDelay); err != nil {
		return Overrides{}, err
	}
	if ov.Interval, err = parseOverrideInt("interval", wire.Interval); err != nil {
		return Overrides{}, err
	}
	if ov.Resend, err = parseOverrideInt("resend", wire.Resend); err != nil {
		return Overrides{}, err
	}
	if ov.NC, err = parseOverrideInt("nc", wire.NC); err != nil {
		return Overrides{}, err
	}
	if ov.AckNoDelay, err = parseOverrideBool("acknodelay", wire.AckNoDelay); err != nil {
		return Overrides{}, err
	}
	if ov.DSCP, err = parseOverrideInt("dscp", wire.DSCP); err != nil {
		return Overrides{}, err
	}
	return ClampOverrides(ov), nil
}

func parseOverrideInt(field string, raw json.RawMessage) (*int, error) {
	if raw == nil {
		return nil, nil
	}
	v, err := strconv.Atoi(string(bytes.TrimSpace(raw)))
	if err != nil {
		return nil, fmt.Errorf("overrides: %s must be an integer", field)
	}
	return &v, nil
}

func parseOverrideBool(field string, raw json.RawMessage) (*bool, error) {
	if raw == nil {
		return nil, nil
	}
	switch string(bytes.TrimSpace(raw)) {
	case "true":
		v := true
		return &v, nil
	case "false":
		v := false
		return &v, nil
	default:
		return nil, fmt.Errorf("overrides: %s must be a boolean", field)
	}
}
