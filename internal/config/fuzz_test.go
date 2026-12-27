package config

import (
	"reflect"
	"testing"
)

func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		validJSON(""),
		`{}`,
		`{"version":1,"host":"tunnel.example.com","port":8443,"crypt":"aes","key":"0123456789abcdef","mtu":1350}`,
		`{"version":1,"host":"tunnel.example.com","port":8443,"crypt":"aes","key":"short"}`,
		`{"unknown":true}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > MaxBody+1 {
			return
		}
		c, err := Parse(data, Overrides{}, nil)
		if err != nil {
			return
		}
		if c.Key == "" || c.Host == "" || c.Port < 1 {
			t.Fatalf("accepted invalid config: %+v", c)
		}
		if len(c.Metadata()) == 0 {
			t.Fatal("metadata missing")
		}
	})
}

func FuzzParseOverrides(f *testing.F) {
	for _, seed := range []string{
		`{}`,
		`{"mtu":1350}`,
		`{"mtu":0,"acknodelay":false}`,
		`{"unknown":1}`,
		`{"mtu":99999,"sndwnd":-5}`,
		`{"mtu":null}`,
		`{"mtu":1350.5}`,
		`{} trailing`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > MaxOverrides+1 {
			return
		}
		ov, err := ParseOverrides(data)
		if err != nil {
			return
		}
		// Accepted values must already be clamped into their safe ranges.
		if !reflect.DeepEqual(ov, ClampOverrides(ov)) {
			t.Fatalf("override not clamped: %+v", ov)
		}
	})
}
