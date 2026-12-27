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
