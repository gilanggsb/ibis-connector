// Package calllog holds the shared sanitizer and reply parser for MCP call logs.
package calllog

import (
	"encoding/json"
	"regexp"
	"strings"
)

// MaxFieldLen is the longest text kept in any stored field.
const MaxFieldLen = 200

var (
	secretKey = regexp.MustCompile(`(?i)token|password|passwd|secret|authorization|api[_-]?key|cookie|session`)
	reBearer  = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+`)
	reJWT     = regexp.MustCompile(`\b[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	reLong    = regexp.MustCompile(`[A-Za-z0-9_-]{24,}`)
)

// MaskString hides secret-looking parts of s: Bearer values, JWTs and long
// high-entropy runs. The result is cut to MaxFieldLen runes.
func MaskString(s string) string {
	return Cut(MaskNoCut(s))
}

// MaskNoCut masks a string without cutting it.
func MaskNoCut(s string) string {
	s = reBearer.ReplaceAllString(s, "***")
	s = reJWT.ReplaceAllString(s, "***")
	return reLong.ReplaceAllStringFunc(s, func(m string) string {
		if highEntropy(m) {
			return "***"
		}
		return m
	})
}

// highEntropy is true when a run mixes at least two of lower, upper, digit.
func highEntropy(s string) bool {
	var lo, up, dg bool
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
			lo = true
		case r >= 'A' && r <= 'Z':
			up = true
		case r >= '0' && r <= '9':
			dg = true
		}
	}
	n := 0
	for _, b := range []bool{lo, up, dg} {
		if b {
			n++
		}
	}
	return n >= 2
}

// Cut limits s to MaxFieldLen runes.
func Cut(s string) string {
	r := []rune(s)
	if len(r) <= MaxFieldLen {
		return s
	}
	return string(r[:MaxFieldLen])
}

// SanitizeJSON masks secret keys and secret-looking values in raw JSON, then
// returns compact JSON cut to MaxFieldLen. Non-JSON input is masked as text.
func SanitizeJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return MaskString(string(raw))
	}
	b, err := json.Marshal(sanitizeValue(v))
	if err != nil {
		return ""
	}
	return Cut(strings.TrimSpace(string(b)))
}

func sanitizeValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			if secretKey.MatchString(k) {
				t[k] = "***"
			} else {
				t[k] = sanitizeValue(x)
			}
		}
		return t
	case []any:
		for i, x := range t {
			t[i] = sanitizeValue(x)
		}
		return t
	case string:
		return MaskNoCut(t)
	}
	return v
}
