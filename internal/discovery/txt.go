package discovery

import (
	"errors"
	"fmt"
	"strings"
)

const (
	// maxTXTBytes bounds the total TXT payload considered for one lookup.
	maxTXTBytes = 4 << 10
	// maxTXTRecords bounds the TXT record count considered for one lookup.
	maxTXTRecords = 16
)

var (
	errNoGost       = errors.New("no gost= directive in TXT")
	errMalformedTXT = errors.New("malformed TXT directive (semicolons inside a gost= URL are not allowed)")
	errEmptyGost    = errors.New("empty gost= directive in TXT")
	errConflicting  = errors.New("conflicting gost= directives in TXT")
)

// parseConfigURL extracts exactly one case-sensitive gost= directive from the
// TXT records for one hostname. Each element of records is one TXT record and
// may contain zone-style quotes or parentheses; character-strings within a
// record are concatenated. The returned value is not yet URL-validated.
func parseConfigURL(records []string) (string, error) {
	if len(records) > maxTXTRecords {
		return "", fmt.Errorf("TXT answer has %d records (max %d)", len(records), maxTXTRecords)
	}
	total := 0
	for _, record := range records {
		total += len(record)
		if total > maxTXTBytes {
			return "", fmt.Errorf("TXT answer exceeds %d bytes", maxTXTBytes)
		}
	}

	var values []string
	for _, record := range records {
		text := normalizeTXTRecord(record)
		seenGost := false
		for _, directive := range strings.Split(text, ";") {
			directive = strings.TrimSpace(directive)
			if directive == "" {
				continue
			}
			key, value, ok := strings.Cut(directive, "=")
			if !ok {
				// Bare text is an unrelated record (SPF, verification, ...).
				// A bare directive after gost= means the URL contained a
				// semicolon, which is not allowed.
				if seenGost || strings.EqualFold(directive, "gost") {
					return "", errMalformedTXT
				}
				continue
			}
			if key != "gost" {
				continue
			}
			if strings.TrimSpace(value) == "" {
				return "", errEmptyGost
			}
			if strings.Contains(value, ";") {
				return "", errMalformedTXT
			}
			values = append(values, strings.TrimSpace(value))
			seenGost = true
		}
	}

	switch len(values) {
	case 0:
		return "", errNoGost
	case 1:
		return values[0], nil
	default:
		return "", errConflicting
	}
}

// normalizeTXTRecord removes optional outer parentheses and reconstructs the
// character-string content of a TXT record. Standard resolvers already
// concatenate character-strings, so the quoted form exists for fixtures and
// zone-file readability; quoted chunks are joined without a separator.
func normalizeTXTRecord(record string) string {
	s := strings.TrimSpace(record)
	for len(s) >= 2 && s[0] == '(' && s[len(s)-1] == ')' {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	if !strings.Contains(s, `"`) {
		return s
	}

	var b strings.Builder
	quoted := false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\\':
			if i+1 < len(s) {
				i++
				if quoted {
					b.WriteByte(s[i])
				}
			}
		case '"':
			quoted = !quoted
		default:
			// Whitespace between quoted character-strings is zone-file
			// syntax, not record data. Other unquoted bytes are kept so a
			// mixed quoted/unquoted record still parses the same as DNS
			// would concatenate it.
			if quoted || !isTXTWhitespace(c) {
				b.WriteByte(c)
			}
		}
	}
	return b.String()
}

func isTXTWhitespace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}
