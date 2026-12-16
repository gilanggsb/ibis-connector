// Package relay implements the VPS side: an MCP Streamable-HTTP endpoint for
// MIRA and a WebSocket endpoint for the Connector.
package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"

	"github.com/coder/websocket"

	"github.com/local/mira-ibis-bridge/internal/proto"
)

var (
	// ErrOffline means no Connector is attached.
	ErrOffline = errors.New("Laptop is offline / ibisOffice connector not connected")
	// ErrReplaced means the Connector was replaced or dropped while a request was in flight.
	ErrReplaced = errors.New("ibisOffice connector disconnected")
	// ErrDuplicateID means a request with the same JSON-RPC id is already in flight.
	ErrDuplicateID = errors.New("duplicate in-flight JSON-RPC id")
)

// connection is one attached Connector.
type connection struct {
	ws   *websocket.Conn
	done chan struct{} // closed when the connection is detached
}

type pendingCall struct {
	conn *connection
	ch   chan json.RawMessage
}

// Hub holds the single active Connector and matches responses to requests.
type Hub struct {
	mu      sync.Mutex
	active  *connection
	pending map[string]pendingCall // key: raw JSON-RPC id
	status  string                 // last status text from the Connector
}

// NewHub creates an empty Hub.
func NewHub() *Hub {
	return &Hub{pending: make(map[string]pendingCall)}
}

// Connected reports whether a Connector is attached.
func (h *Hub) Connected() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.active != nil
}

// Status returns the last status text sent by the Connector.
func (h *Hub) Status() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.status
}

// attach makes c the active Connector. An older Connector is closed, and its
// in-flight calls fail with ErrReplaced.
func (h *Hub) attach(c *connection) {
	h.mu.Lock()
	old := h.active
	h.active = c
	h.status = ""
	h.mu.Unlock()
	if old != nil {
		h.failPending(old)
		_ = old.ws.Close(websocket.StatusPolicyViolation, "replaced by a new connector")
	}
}

// Close drops the active Connector (used when its device is revoked).
func (h *Hub) Close() {
	h.mu.Lock()
	c := h.active
	h.mu.Unlock()
	if c != nil {
		// CloseNow drops the socket without waiting for the peer, so a
		// revoked Connector is gone at once.
		_ = c.ws.CloseNow()
	}
}

// detach removes c if it is still the active Connector.
func (h *Hub) detach(c *connection) {
	h.mu.Lock()
	if h.active == c {
		h.active = nil
		h.status = ""
	}
	h.mu.Unlock()
	h.failPending(c)
	select {
	case <-c.done:
	default:
		close(c.done)
	}
}

// failPending drops the waiters of c. A closed channel means "connection lost".
func (h *Hub) failPending(c *connection) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, p := range h.pending {
		if p.conn == c {
			delete(h.pending, k)
			close(p.ch)
		}
	}
}

// readLoop reads envelopes from the Connector until the socket closes.
func (h *Hub) readLoop(ctx context.Context, c *connection) {
	for {
		_, data, err := c.ws.Read(ctx)
		if err != nil {
			return
		}
		env, err := proto.ParseEnvelope(data)
		if err != nil {
			log.Printf("relay: bad envelope from connector: %v", err)
			continue
		}
		switch env.Type {
		case proto.TypeMCP:
			h.deliver(c, env.Payload)
		case proto.TypeStatus:
			h.mu.Lock()
			if h.active == c {
				h.status = env.Status
			}
			h.mu.Unlock()
		case proto.TypeError:
			log.Printf("relay: connector error: %s", env.Error)
		default:
			log.Printf("relay: unknown envelope type %q", env.Type)
		}
	}
}

// rpcHead is the part of a JSON-RPC message the relay needs.
type rpcHead struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
}

// deliver hands a message from the Connector to the waiting HTTP request.
// Server-initiated messages (a method, or an unknown id) are logged and dropped.
func (h *Hub) deliver(c *connection, payload json.RawMessage) {
	var head rpcHead
	if err := json.Unmarshal(payload, &head); err != nil {
		log.Printf("relay: dropping non-JSON payload from connector: %v", err)
		return
	}
	if head.Method != "" || len(head.ID) == 0 || bytes.Equal(head.ID, []byte("null")) {
		log.Printf("relay: dropping server-initiated message (method=%q)", head.Method)
		return
	}
	key := string(head.ID)
	h.mu.Lock()
	p, ok := h.pending[key]
	if ok && p.conn == c {
		delete(h.pending, key)
	} else {
		ok = false
	}
	h.mu.Unlock()
	if !ok {
		log.Printf("relay: dropping response with unknown id %s", key)
		return
	}
	p.ch <- payload // buffered, size 1
}

// send writes one JSON-RPC message to the active Connector.
func (h *Hub) send(ctx context.Context, c *connection, payload []byte) error {
	b, err := proto.Envelope{Type: proto.TypeMCP, Payload: payload}.Marshal()
	if err != nil {
		return err
	}
	return c.ws.Write(ctx, websocket.MessageText, b)
}

// Notify forwards a message that expects no response.
func (h *Hub) Notify(ctx context.Context, payload []byte) error {
	h.mu.Lock()
	c := h.active
	h.mu.Unlock()
	if c == nil {
		return ErrOffline
	}
	return h.send(ctx, c, payload)
}

// Call forwards a request and waits for the response with the same id.
// id is the raw JSON-RPC id. The context carries the timeout.
func (h *Hub) Call(ctx context.Context, id json.RawMessage, payload []byte) (json.RawMessage, error) {
	key := string(id)
	h.mu.Lock()
	c := h.active
	if c == nil {
		h.mu.Unlock()
		return nil, ErrOffline
	}
	if _, dup := h.pending[key]; dup {
		h.mu.Unlock()
		return nil, ErrDuplicateID
	}
	ch := make(chan json.RawMessage, 1)
	h.pending[key] = pendingCall{conn: c, ch: ch}
	h.mu.Unlock()

	cleanup := func() {
		h.mu.Lock()
		if p, ok := h.pending[key]; ok && p.ch == ch {
			delete(h.pending, key)
		}
		h.mu.Unlock()
	}

	if err := h.send(ctx, c, payload); err != nil {
		cleanup()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrReplaced
	}
	select {
	case resp, ok := <-ch:
		if !ok {
			return nil, ErrReplaced
		}
		return resp, nil
	case <-ctx.Done():
		cleanup()
		return nil, ctx.Err()
	}
}
