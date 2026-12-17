package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/local/mira-ibis-bridge/internal/proto"
)

// Status texts sent to the Relay in status envelopes.
const (
	StatusOK          = "ok"
	StatusChildExited = "child_exited"
	StatusStartFailed = "start_failed"
)

// Bridge connects a Child (stdio) to the Relay (WebSocket). It reconnects
// with backoff when the socket drops.
type Bridge struct {
	// WSURL is the full ws(s)://.../connect URL.
	WSURL string
	// Token is the device token.
	Token string
	// Child is the MCP server process.
	Child *Child
	// OnStatus, if set, is called when the link or child state changes.
	// state is one of "connecting", "connected", "offline" or a Status* value.
	OnStatus func(state, detail string)
	// MinBackoff and MaxBackoff bound the reconnect delay (default 1 s, 30 s).
	MinBackoff, MaxBackoff time.Duration
	// PingInterval and PingTimeout set the WebSocket keepalive (default 30 s,
	// 10 s). Cloudflare drops idle sockets after about 100 s.
	PingInterval, PingTimeout time.Duration
	// Calls, if set, records each MIRA request and its reply.
	Calls *CallLog

	mu    sync.Mutex
	conn  *websocket.Conn
	ctx   context.Context
	pings pingWaiters
}

// NewBridge builds a Bridge from a config and a child command factory.
func NewBridge(cfg Config, child *Child) (*Bridge, error) {
	ws, err := endpoint(cfg.RelayURL, "/connect", true)
	if err != nil {
		return nil, err
	}
	b := &Bridge{WSURL: ws, Token: cfg.DeviceToken, Child: child, Calls: DefaultCalls()}
	return b, nil
}

func (b *Bridge) status(state, detail string) {
	log.Printf("connector: %s %s", state, detail)
	if b.OnStatus != nil {
		b.OnStatus(state, detail)
	}
}

// Run keeps the bridge connected until ctx ends. It stops the child on return.
func (b *Bridge) Run(ctx context.Context) error {
	minB, maxB := b.MinBackoff, b.MaxBackoff
	if minB <= 0 {
		minB = time.Second
	}
	if maxB <= 0 {
		maxB = 30 * time.Second
	}
	b.Child.OnLine = b.fromChild
	b.Child.OnExit = b.childExited
	defer b.Child.Stop()

	delay := minB
	for {
		b.status("connecting", b.WSURL)
		connected, err := b.session(ctx)
		b.Child.Stop()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		b.status("offline", fmt.Sprint(err))
		if connected {
			delay = minB
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		if delay *= 2; delay > maxB {
			delay = maxB
		}
	}
}

// session runs one WebSocket connection. connected tells if the dial worked.
func (b *Bridge) session(ctx context.Context) (connected bool, err error) {
	dialCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	ws, _, err := websocket.Dial(dialCtx, b.WSURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + b.Token}},
	})
	cancel()
	if err != nil {
		return false, err
	}
	ws.SetReadLimit(proto.MaxMessage)
	b.mu.Lock()
	b.conn, b.ctx = ws, ctx
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.conn = nil
		b.mu.Unlock()
		_ = ws.CloseNow()
	}()
	b.status("connected", "")
	sessCtx, stopPing := context.WithCancel(ctx)
	defer stopPing()
	go b.keepalive(sessCtx, ws)
	if b.Child.Running() {
		b.sendStatus(StatusOK, "")
	}

	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return true, err
		}
		env, err := proto.ParseEnvelope(data)
		if err != nil {
			log.Printf("connector: bad envelope from relay: %v", err)
			continue
		}
		if env.Type != proto.TypeMCP {
			continue
		}
		b.toChild(env.Payload)
	}
}

// keepalive pings the Relay on an interval. On failure it closes the socket,
// so the read loop ends and the normal reconnect runs. Pongs are handled by
// the read loop in session.
func (b *Bridge) keepalive(ctx context.Context, ws *websocket.Conn) {
	interval, timeout := b.PingInterval, b.PingTimeout
	if interval <= 0 {
		interval = 30 * time.Second
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		pctx, cancel := context.WithTimeout(ctx, timeout)
		err := ws.Ping(pctx)
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("connector: ping failed: %v", err)
				_ = ws.CloseNow()
			}
			return
		}
	}
}

// toChild forwards one JSON-RPC message from the Relay to the child.
// A new `initialize` restarts the child, so a new MIRA session starts clean.
func (b *Bridge) toChild(payload json.RawMessage) {
	var head struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	_ = json.Unmarshal(payload, &head)
	b.Calls.Begin(head.ID, head.Method, head.Params)

	var err error
	switch {
	case head.Method == "initialize":
		err = b.Child.Restart()
	case !b.Child.Running():
		err = b.Child.Start()
	}
	if err != nil {
		b.sendStatus(StatusStartFailed, err.Error())
		b.replyError(head.ID, err.Error())
		return
	}
	b.sendStatus(StatusOK, "")
	if err := b.Child.Write(payload); err != nil {
		b.sendStatus(StatusChildExited, err.Error())
		b.replyError(head.ID, err.Error())
	}
}

// replyError answers a request with a JSON-RPC error. Notifications get none.
func (b *Bridge) replyError(id json.RawMessage, msg string) {
	if len(id) == 0 || string(id) == "null" {
		return
	}
	b.Calls.Fail(id, msg)
	out := proto.RPCError(id, -32603, "ibisOffice: "+msg)
	b.send(proto.Envelope{Type: proto.TypeMCP, Payload: out})
}

// fromChild forwards one line from the child to the Relay.
func (b *Bridge) fromChild(line []byte) {
	if b.pings.consume(line) {
		return // reply to an internal ping: not for the Relay, not a MIRA call
	}
	b.Calls.End(line)
	b.send(proto.Envelope{Type: proto.TypeMCP, Payload: json.RawMessage(line)})
}

func (b *Bridge) childExited(err error) {
	detail := ""
	if err != nil {
		detail = err.Error()
	}
	b.status(StatusChildExited, detail)
	b.sendStatus(StatusChildExited, detail)
}

func (b *Bridge) sendStatus(status, detail string) {
	b.send(proto.Envelope{Type: proto.TypeStatus, Status: status, Error: detail})
}

func (b *Bridge) send(env proto.Envelope) {
	b.mu.Lock()
	ws, ctx := b.conn, b.ctx
	b.mu.Unlock()
	if ws == nil {
		return // offline: drop
	}
	data, err := env.Marshal()
	if err != nil {
		return
	}
	wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := ws.Write(wctx, websocket.MessageText, data); err != nil {
		log.Printf("connector: write to relay: %v", err)
	}
}
