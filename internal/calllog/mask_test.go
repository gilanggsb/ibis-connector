package calllog

import (
	"encoding/json"
	"strings"
	"testing"
)

const (
	testJWT   = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"
	testToken = "Zk3j9Qw2LmN8vXcB5tYr7HpA1sDf"
)

func TestSanitizeTable(t *testing.T) {
	cases := []struct {
		name, in string
		gone     []string
		keep     []string
	}{
		{"key", `{"token":"abc","password":"p","Authorization":"x","api_key":"k","apiKey":"k2","cookie":"c","session_id":"s","client-secret":"z"}`,
			[]string{`"abc"`, `"p"`, `"k2"`, `"c"`, `"s"`, `"z"`}, []string{"***"}},
		{"nested", `{"a":{"b":[{"Password":"hunter2"}]}}`, []string{"hunter2"}, []string{"***"}},
		{"bearer", `{"h":"Bearer abc.def-123"}`, []string{"abc.def"}, []string{"***"}},
		{"jwt", `{"v":"` + testJWT + `"}`, []string{"eyJhbGci", "dozjg"}, []string{"***"}},
		{"long", `{"v":"` + testToken + `"}`, []string{testToken}, []string{"***"}},
		{"normal", `{"path":"/Users/me/Documents/report.txt","q":"hello world","n":5}`, nil,
			[]string{"/Users/me/Documents/report.txt", "hello world", `"n":5`}},
		{"long word kept", `{"v":"internationalizationconfiguration"}`, nil, []string{"internationalizationconfiguration"}},
	}
	for _, c := range cases {
		got := SanitizeJSON(json.RawMessage(c.in))
		for _, g := range c.gone {
			if strings.Contains(got, g) {
				t.Errorf("%s: %q still in %q", c.name, g, got)
			}
		}
		for _, k := range c.keep {
			if !strings.Contains(got, k) {
				t.Errorf("%s: %q missing in %q", c.name, k, got)
			}
		}
	}
	long := SanitizeJSON(json.RawMessage(`{"v":"` + strings.Repeat("a b ", 100) + `"}`))
	if len([]rune(long)) > MaxFieldLen {
		t.Errorf("not cut: %d", len(long))
	}
	if got := MaskString("failed with Bearer " + testToken); strings.Contains(got, testToken) {
		t.Errorf("bearer in text: %q", got)
	}
}
