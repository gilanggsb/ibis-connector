package relay

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/local/mira-ibis-bridge/internal/proto"
)

const (
	miraTok   = "mira-secret"
	deviceTok = "device-secret"
)

func newTestServer(t *testing.T, timeout time.Duration) (*Server, *httptest.Server) {
	t.Helper()
	s := NewServer(Config{
		AuthToken:  miraTok,
		DeviceAuth: func(tok string) bool { return tok == deviceTok },
		Timeout:    timeout,
	})
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts
}

// fakeConnector dials /connect and answers requests with echo results.
// If silent is true it never answers.
func fakeConnector(t *testing.T, ts *httptest.Server, silent bool) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/connect"
	c, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + deviceTok}},
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	go func() {
		for {
			_, data, err := c.Read(context.Background())
			if err != nil {
				return
			}
			env, _ := proto.ParseEnvelope(data)
			var h rpcHead
			_ = json.Unmarshal(env.Payload, &h)
			if silent || len(h.ID) == 0 {
				continue
			}
			// Send a server-initiated message first: it must be dropped.
			junk, _ := proto.Envelope{Type: proto.TypeMCP, Payload: json.RawMessage(`{"jsonrpc":"2.0","method":"notifications/progress"}`)}.Marshal()
			_ = c.Write(context.Background(), websocket.MessageText, junk)
			res := `{"jsonrpc":"2.0","id":` + string(h.ID) + `,"result":{"method":"` + h.Method + `"}}`
			out, _ := proto.Envelope{Type: proto.TypeMCP, Payload: json.RawMessage(res)}.Marshal()
			_ = c.Write(context.Background(), websocket.MessageText, out)
		}
	}()
	waitFor(t, func() bool { return true })
	return c
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met")
}

func post(t *testing.T, ts *httptest.Server, tok, session, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if session != "" {
		req.Header.Set(headerSession, session)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestRequestResponseAndSession(t *testing.T) {
	s, ts := newTestServer(t, 5*time.Second)
	fakeConnector(t, ts, false)
	waitFor(t, s.Hub.Connected)

	resp, body := post(t, ts, miraTok, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type %q", ct)
	}
	sid := resp.Header.Get(headerSession)
	if sid == "" {
		t.Fatal("no session id on initialize")
	}
	if !strings.Contains(body, `"id":1`) || !strings.Contains(body, `"initialize"`) {
		t.Fatalf("body %s", body)
	}

	resp, body = post(t, ts, miraTok, sid, `{"jsonrpc":"2.0","id":"abc","method":"tools/list"}`)
	if resp.StatusCode != 200 || !strings.Contains(body, `"id":"abc"`) {
		t.Fatalf("status %d body %s", resp.StatusCode, body)
	}
	if resp.Header.Get(headerSession) != "" {
		t.Fatal("session id must only be set on initialize")
	}

	resp, _ = post(t, ts, miraTok, "nope", `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	if resp.StatusCode != 404 {
		t.Fatalf("unknown session: status %d", resp.StatusCode)
	}
}

func TestNotificationGets202(t *testing.T) {
	s, ts := newTestServer(t, 5*time.Second)
	fakeConnector(t, ts, false)
	waitFor(t, s.Hub.Connected)
	resp, body := post(t, ts, miraTok, "", `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if resp.StatusCode != 202 || body != "" {
		t.Fatalf("status %d body %q", resp.StatusCode, body)
	}
}

func TestOfflineReturnsJSONRPCError(t *testing.T) {
	_, ts := newTestServer(t, 5*time.Second)
	resp, body := post(t, ts, miraTok, "", `{"jsonrpc":"2.0","id":7,"method":"tools/list"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var m struct {
		ID    int `json:"id"`
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatal(err)
	}
	if m.ID != 7 || m.Error.Code != codeOffline || !strings.Contains(m.Error.Message, "offline") {
		t.Fatalf("body %s", body)
	}
}

func TestTimeout(t *testing.T) {
	s, ts := newTestServer(t, 150*time.Millisecond)
	fakeConnector(t, ts, true)
	waitFor(t, s.Hub.Connected)
	start := time.Now()
	resp, body := post(t, ts, miraTok, "", `{"jsonrpc":"2.0","id":9,"method":"tools/call"}`)
	if time.Since(start) > 3*time.Second {
		t.Fatal("did not time out")
	}
	if resp.StatusCode != 200 || !strings.Contains(body, `"code":-32001`) || !strings.Contains(body, `"id":9`) {
		t.Fatalf("status %d body %s", resp.StatusCode, body)
	}
	s.Hub.mu.Lock()
	n := len(s.Hub.pending)
	s.Hub.mu.Unlock()
	if n != 0 {
		t.Fatalf("pending leak: %d", n)
	}
}

func TestWrongTokenIs401(t *testing.T) {
	_, ts := newTestServer(t, time.Second)
	for _, tok := range []string{"", "wrong"} {
		resp, _ := post(t, ts, tok, "", `{"jsonrpc":"2.0","id":1,"method":"x"}`)
		if resp.StatusCode != 401 {
			t.Fatalf("token %q: status %d", tok, resp.StatusCode)
		}
	}
	// Device token is not a MIRA token.
	resp, _ := post(t, ts, deviceTok, "", `{"jsonrpc":"2.0","id":1,"method":"x"}`)
	if resp.StatusCode != 401 {
		t.Fatalf("device token on /mcp: status %d", resp.StatusCode)
	}
}

func TestConnectWrongTokenIs401(t *testing.T) {
	_, ts := newTestServer(t, time.Second)
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/connect"
	_, resp, err := websocket.Dial(context.Background(), url, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer bad"}},
	})
	if err == nil || resp == nil || resp.StatusCode != 401 {
		t.Fatalf("err=%v resp=%v", err, resp)
	}
}

func TestGetIs405(t *testing.T) {
	_, ts := newTestServer(t, time.Second)
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+miraTok)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 405 {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestNewConnectorReplacesOld(t *testing.T) {
	s, ts := newTestServer(t, 5*time.Second)
	old := fakeConnector(t, ts, true)
	waitFor(t, s.Hub.Connected)

	// In-flight call on the old connector must fail when it is replaced.
	done := make(chan string, 1)
	go func() {
		_, body := post(t, ts, miraTok, "", `{"jsonrpc":"2.0","id":5,"method":"tools/call"}`)
		done <- body
	}()
	waitFor(t, func() bool {
		s.Hub.mu.Lock()
		defer s.Hub.mu.Unlock()
		return len(s.Hub.pending) == 1
	})

	fakeConnector(t, ts, false)
	select {
	case body := <-done:
		if !strings.Contains(body, `"error"`) {
			t.Fatalf("body %s", body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight call not failed after replace")
	}
	// Old socket is closed by the relay.
	rctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, _, err := old.Read(rctx); err == nil {
		t.Fatal("old connector still open")
	}
	// New connector serves requests.
	waitFor(t, s.Hub.Connected)
	resp, body := post(t, ts, miraTok, "", `{"jsonrpc":"2.0","id":6,"method":"tools/list"}`)
	if resp.StatusCode != 200 || !strings.Contains(body, `"result"`) {
		t.Fatalf("status %d body %s", resp.StatusCode, body)
	}
}

func TestDisconnectGoesOffline(t *testing.T) {
	s, ts := newTestServer(t, time.Second)
	c := fakeConnector(t, ts, false)
	waitFor(t, s.Hub.Connected)
	_ = c.Close(websocket.StatusNormalClosure, "bye")
	waitFor(t, func() bool { return !s.Hub.Connected() })
	_, body := post(t, ts, miraTok, "", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if !strings.Contains(body, "offline") {
		t.Fatalf("body %s", body)
	}
}
