package connector

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestLogViewerAuthAndCalls(t *testing.T) {
	calls, err := NewCallLog("")
	if err != nil {
		t.Fatal(err)
	}
	calls.Begin(json.RawMessage(`1`), "tools/call", json.RawMessage(`{"name":"demo","arguments":{"ok":true}}`))
	calls.End([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	v := NewLogViewer(calls, func(context.Context) PingResult { return PingResult{RelayOK: true, IbisOK: true} })
	base, err := v.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	client := &http.Client{}
	for _, target := range []string{strings.TrimSuffix(base, "/"), base + "wrong/"} {
		res, err := client.Get(target)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status %d", target, res.StatusCode)
		}
		res.Body.Close()
	}
	res, err := client.Get(base + "api/calls")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("calls status %d", res.StatusCode)
	}
	body, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(body), "demo") {
		t.Fatalf("calls body %s", body)
	}
	if got := res.Header.Get("Content-Security-Policy"); !strings.Contains(got, "default-src 'self'") {
		t.Fatal(got)
	}
	parsed, _ := url.Parse(base)
	if parsed.Hostname() != "127.0.0.1" {
		t.Fatal(parsed.Host)
	}
}
