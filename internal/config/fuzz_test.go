package config

import "testing"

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
		c, err := Parse(data)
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
