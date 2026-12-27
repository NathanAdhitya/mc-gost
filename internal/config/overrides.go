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

// intBounds holds the accepted range for one overridable integer field. The
// same bounds drive strict server validation and override clamping so the two
// ranges cannot drift apart.
type intBounds struct {
	min, max  int
	zeroOrOne bool
}

func (b intBounds) clamp(v int) int {
	if v < b.min {
		return b.min
	}
	if v > b.max {
		return b.max
	}
	return v
}

func (b intBounds) validateServer(name string, v int) error {
	if v >= b.min && v <= b.max {
		return nil
	}
	if b.zeroOrOne {
		return fmt.Errorf("config: %s must be 0 or 1", name)
	}
	return fmt.Errorf("config: %s must be %d-%d", name, b.min, b.max)
}

var (
	mtuBounds      = intBounds{min: 576, max: 1500}
	sndWndBounds   = intBounds{min: 64, max: 2048}
	rcvWndBounds   = intBounds{min: 64, max: 2048}
	noDelayBounds  = intBounds{min: 0, max: 1, zeroOrOne: true}
	intervalBounds = intBounds{min: 10, max: 100}
	resendBounds   = intBounds{min: 0, max: 2}
	ncBounds       = intBounds{min: 0, max: 1, zeroOrOne: true}
	dscpBounds     = intBounds{min: 0, max: 63}
)

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func equalIntPtr(a, b *int) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	return a == nil || *a == *b
}

func equalBoolPtr(a, b *bool) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	return a == nil || *a == *b
}

// Clone returns overrides with independent pointer fields.
func (ov Overrides) Clone() Overrides {
	return Overrides{
		MTU:        cloneIntPtr(ov.MTU),
		SndWnd:     cloneIntPtr(ov.SndWnd),
		RcvWnd:     cloneIntPtr(ov.RcvWnd),
		NoDelay:    cloneIntPtr(ov.NoDelay),
		Interval:   cloneIntPtr(ov.Interval),
		Resend:     cloneIntPtr(ov.Resend),
		NC:         cloneIntPtr(ov.NC),
		AckNoDelay: cloneBoolPtr(ov.AckNoDelay),
		DSCP:       cloneIntPtr(ov.DSCP),
	}
}

// Equal reports whether two overrides have identical set/unset fields and
// values. A nil pointer differs from a pointer to zero or false.
func (ov Overrides) Equal(other Overrides) bool {
	return equalIntPtr(ov.MTU, other.MTU) &&
		equalIntPtr(ov.SndWnd, other.SndWnd) &&
		equalIntPtr(ov.RcvWnd, other.RcvWnd) &&
		equalIntPtr(ov.NoDelay, other.NoDelay) &&
		equalIntPtr(ov.Interval, other.Interval) &&
		equalIntPtr(ov.Resend, other.Resend) &&
		equalIntPtr(ov.NC, other.NC) &&
		equalBoolPtr(ov.AckNoDelay, other.AckNoDelay) &&
		equalIntPtr(ov.DSCP, other.DSCP)
}

// Clamp returns a cloned copy with every set value inside its safe range.
// Unset fields stay nil and explicit zero/false values remain set.
func (ov Overrides) Clamp() Overrides {
	out := ov.Clone()
	if out.MTU != nil {
		*out.MTU = mtuBounds.clamp(*out.MTU)
	}
	if out.SndWnd != nil {
		*out.SndWnd = sndWndBounds.clamp(*out.SndWnd)
	}
	if out.RcvWnd != nil {
		*out.RcvWnd = rcvWndBounds.clamp(*out.RcvWnd)
	}
	if out.NoDelay != nil {
		*out.NoDelay = noDelayBounds.clamp(*out.NoDelay)
	}
	if out.Interval != nil {
		*out.Interval = intervalBounds.clamp(*out.Interval)
	}
	if out.Resend != nil {
		*out.Resend = resendBounds.clamp(*out.Resend)
	}
	if out.NC != nil {
		*out.NC = ncBounds.clamp(*out.NC)
	}
	if out.DSCP != nil {
		*out.DSCP = dscpBounds.clamp(*out.DSCP)
	}
	return out
}

// Apply copies set overrides into c, clamping them to the same bounds used for
// strict server validation. Unset fields leave c unchanged.
func (ov Overrides) Apply(c *Config) {
	if c == nil {
		return
	}
	if ov.MTU != nil {
		c.MTU = mtuBounds.clamp(*ov.MTU)
	}
	if ov.SndWnd != nil {
		c.SndWnd = sndWndBounds.clamp(*ov.SndWnd)
	}
	if ov.RcvWnd != nil {
		c.RcvWnd = rcvWndBounds.clamp(*ov.RcvWnd)
	}
	if ov.NoDelay != nil {
		c.NoDelay = noDelayBounds.clamp(*ov.NoDelay)
	}
	if ov.Interval != nil {
		c.Interval = intervalBounds.clamp(*ov.Interval)
	}
	if ov.Resend != nil {
		c.Resend = resendBounds.clamp(*ov.Resend)
	}
	if ov.NC != nil {
		c.NC = ncBounds.clamp(*ov.NC)
	}
	if ov.AckNoDelay != nil {
		c.AckNoDelay = *ov.AckNoDelay
	}
	if ov.DSCP != nil {
		c.DSCP = dscpBounds.clamp(*ov.DSCP)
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
