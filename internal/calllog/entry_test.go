package calllog

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseReply(t *testing.T) {
	cases := []struct {
		name, in   string
		status     string
		msgHas     string
		msgNotHas  string
		wantMsgEmp bool
	}{
		{"jsonrpc error", `{"jsonrpc":"2.0","id":1,"error":{"code":-1,"message":"boom"}}`, StatusError, "boom", "", false},
		{"isError text", `{"id":1,"result":{"isError":true,"content":[{"type":"image"},{"type":"text","text":"file missing"},{"type":"text","text":"second"}]}}`, StatusError, "file missing", "second", false},
		{"isError no content", `{"id":1,"result":{"isError":true}}`, StatusError, "tool error", "", false},
		{"isError secret", `{"id":1,"result":{"isError":true,"content":[{"type":"text","text":"bad Bearer ` + testToken + `"}]}}`, StatusError, "bad", testToken, false},
		{"normal", `{"id":1,"result":{"content":[{"type":"text","text":"hi"}]}}`, StatusOK, "", "", true},
		{"isError false", `{"id":1,"result":{"isError":false,"content":[{"type":"text","text":"hi"}]}}`, StatusOK, "", "", true},
	}
	for _, c := range cases {
		st, msg, size := ParseReply([]byte(c.in))
		if st != c.status {
			t.Errorf("%s: status %q", c.name, st)
		}
		if size != len(c.in) {
			t.Errorf("%s: size %d", c.name, size)
		}
		if c.wantMsgEmp && msg != "" {
			t.Errorf("%s: msg %q", c.name, msg)
		}
		if c.msgHas != "" && !strings.Contains(msg, c.msgHas) {
			t.Errorf("%s: msg %q", c.name, msg)
		}
		if c.msgNotHas != "" && strings.Contains(msg, c.msgNotHas) {
			t.Errorf("%s: msg %q has %q", c.name, msg, c.msgNotHas)
		}
	}
	_, msg, _ := ParseReply([]byte(`{"id":1,"result":{"isError":true,"content":[{"type":"text","text":"` + strings.Repeat("x y ", 100) + `"}]}}`))
	if len([]rune(msg)) > MaxFieldLen {
		t.Errorf("msg not cut: %d", len(msg))
	}
}

func TestSummarize(t *testing.T) {
	tool, args := Summarize("tools/call", json.RawMessage(`{"name":"read_file","arguments":{"path":"/a/b","token":"x"}}`))
	if tool != "read_file" || !strings.Contains(args, "/a/b") || strings.Contains(args, `"x"`) {
		t.Errorf("got %q %q", tool, args)
	}
	if tool, args := Summarize("tools/list", json.RawMessage(`{"name":"n"}`)); tool != "" || args != "" {
		t.Errorf("non-call: %q %q", tool, args)
	}
}
