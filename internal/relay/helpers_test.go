package relay

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/local/mira-ibis-bridge/internal/proto"
)

type testDevice struct{ user, device, devTok, miraTok string }

// relayOpts configures newTestRelay. Zero value: 5s timeout and one device
// alice/laptop with deviceTok and miraTok.
type relayOpts struct {
	timeout  time.Duration
	devices  []testDevice
	presence bool // wire KnownDevices and OnPresence to the store
}

type testRelay struct {
	srv   *Server
	store *PairStore
	ts    *httptest.Server
}

// both returns the server and its httptest server.
func (r *testRelay) both() (*Server, *httptest.Server) { return r.srv, r.ts }

// newTestRelay starts a relay with a store holding the opts devices.
func newTestRelay(t *testing.T, o relayOpts) *testRelay {
	t.Helper()
	if o.timeout == 0 {
		o.timeout = 5 * time.Second
	}
	if o.devices == nil {
		o.devices = []testDevice{{"alice", "laptop", deviceTok, miraTok}}
	}
	p := NewPairStore(t.TempDir() + "/store.json")
	for _, d := range o.devices {
		addTestDevice(t, p, d.user, d.device, d.devTok, d.miraTok)
	}
	cfg := Config{
		DeviceLookup: p.LookupDeviceToken,
		MiraLookup:   p.LookupMiraToken,
		Timeout:      o.timeout,
	}
	if o.presence {
		cfg.KnownDevices = p.KnownDevices
		cfg.OnPresence = func(key string, on bool) { _ = p.SetPresence(key, on) }
	}
	s := NewServer(cfg)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return &testRelay{srv: s, store: p, ts: ts}
}

// addTestDevice stores a device with known tokens (only hashes are written).
func addTestDevice(t *testing.T, p *PairStore, user, device, devTok, miraTokVal string) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	f, err := p.load()
	if err != nil {
		t.Fatal(err)
	}
	f.Devices = append(f.Devices, Device{
		ID: user + "-" + device, User: user, Device: device,
		DeviceTokenHash: hashHex(devTok), MiraTokenHash: hashHex(miraTokVal),
		Created: time.Now(),
	})
	if err := p.save(f); err != nil {
		t.Fatal(err)
	}
}

// dialConnector dials /connect with device token tok. For each request it
// sends a server-initiated message (the relay must drop it), then the result
// JSON returned by reply. A nil reply never answers.
func dialConnector(t *testing.T, ts *httptest.Server, tok string, reply func(h rpcHead) string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/connect"
	c, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + tok}},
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
			if reply == nil || len(h.ID) == 0 {
				continue
			}
			junk, _ := proto.Envelope{Type: proto.TypeMCP, Payload: json.RawMessage(`{"jsonrpc":"2.0","method":"notifications/progress"}`)}.Marshal()
			_ = c.Write(context.Background(), websocket.MessageText, junk)
			res := `{"jsonrpc":"2.0","id":` + string(h.ID) + `,"result":` + reply(h) + `}`
			out, _ := proto.Envelope{Type: proto.TypeMCP, Payload: json.RawMessage(res)}.Marshal()
			_ = c.Write(context.Background(), websocket.MessageText, out)
		}
	}()
	return c
}

// echoReply answers with {"method": <request method>}.
func echoReply(h rpcHead) string { return `{"method":"` + h.Method + `"}` }

// whoReply answers every request with {"who": name}.
func whoReply(name string) func(rpcHead) string {
	return func(rpcHead) string { return `{"who":"` + name + `"}` }
}

// waitFor polls cond for up to 2 seconds.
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
