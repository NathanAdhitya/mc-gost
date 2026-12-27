package discovery

import (
	"strings"
	"testing"

	"mc-gost/internal/security"
)

func TestParseConfigURL(t *testing.T) {
	const url = "https://config.example.com/config.json"

	cases := []struct {
		name    string
		records []string
		want    string
		wantErr string
	}{
		{
			name:    "single record",
			records: []string{"gost=" + url + ";"},
			want:    url,
		},
		{
			name:    "no trailing semicolon",
			records: []string{"gost=" + url},
			want:    url,
		},
		{
			name:    "surrounding whitespace",
			records: []string{"  gost=" + url + ";   v=spf1 -all  "},
			want:    url,
		},
		{
			name:    "parentheses and quotes",
			records: []string{`( "gost=` + url + `;" )`},
			want:    url,
		},
		{
			name:    "parentheses without quotes",
			records: []string{"(gost=" + url + ";)"},
			want:    url,
		},
		{
			name:    "multiple character strings",
			records: []string{`"gost=https://config." "example.com/config.json;"`},
			want:    url,
		},
		{
			name:    "multiple records",
			records: []string{"v=spf1 include:_spf.example.com ~all", "gost=" + url + ";"},
			want:    url,
		},
		{
			name:    "unrelated records",
			records: []string{"v=spf1 -all;", "google-site-verification=abc123"},
			wantErr: "no gost=",
		},
		{
			name:    "bare unrelated record",
			records: []string{"some verification text", "gost=" + url + ";"},
			want:    url,
		},
		{
			name:    "missing gost",
			records: []string{"v=spf1 -all;"},
			wantErr: "no gost=",
		},
		{
			name:    "empty records",
			records: nil,
			wantErr: "no gost=",
		},
		{
			name:    "empty gost value",
			records: []string{"gost=;"},
			wantErr: "empty gost=",
		},
		{
			name:    "whitespace gost value",
			records: []string{"gost=   ;"},
			wantErr: "empty gost=",
		},
		{
			name:    "bare gost directive",
			records: []string{"gost;gost=" + url + ";"},
			wantErr: "malformed TXT directive",
		},
		{
			name:    "conflicting gost directives",
			records: []string{"gost=" + url + ";", "gost=https://config.example.com/other.json;"},
			wantErr: "conflicting gost=",
		},
		{
			name:    "duplicate identical gost directives",
			records: []string{"gost=" + url + ";gost=" + url + ";"},
			wantErr: "conflicting gost=",
		},
		{
			name:    "case sensitive key",
			records: []string{"GOST=" + url + ";"},
			wantErr: "no gost=",
		},
		{
			name:    "semicolon in url",
			records: []string{"gost=https://config.example.com/a;b;"},
			wantErr: "malformed TXT directive",
		},
		{
			name:    "too many records",
			records: make([]string, maxTXTRecords+1),
			wantErr: "records",
		},
		{
			name:    "oversized payload",
			records: []string{strings.Repeat("a", maxTXTBytes+1)},
			wantErr: "bytes",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseConfigURL(tc.records)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("got %q, want error containing %q", got, tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %q does not contain %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func FuzzParseTXT(f *testing.F) {
	f.Add("gost=https://config.example.com/config.json;")
	f.Add(`( "gost=https://config." "example.com/config.json;" )`)
	f.Add("v=spf1 -all; google-site-verification=abc")
	f.Add("")
	f.Add("gost=;")
	f.Add(strings.Repeat("x", maxTXTBytes))

	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 2*maxTXTBytes {
			t.Skip()
		}
		records := strings.Split(input, "\x00")
		_, _ = parseConfigURL(records)
	})
}

func FuzzValidateConfigURL(f *testing.F) {
	f.Add("https://config.example.com/mc-gost/config.json")
	f.Add("http://config.example.com/config.json")
	f.Add("https://user@config.example.com:8443/config.json#frag")
	f.Add("https://config.example.net/config.json")
	f.Fuzz(func(t *testing.T, raw string) {
		u, err := security.ValidateConfigURL(raw, "mc.example.com", nil)
		if err != nil {
			return
		}
		if u.Scheme != "https" || u.Hostname() == "" {
			t.Fatalf("accepted invalid URL: %+v", u)
		}
		if !security.SameSite(u.Hostname(), "mc.example.com") {
			t.Fatalf("accepted cross-site URL: %v", u)
		}
	})
}
