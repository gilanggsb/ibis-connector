package relay

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// MIRA HTTP client findings (checked against the MIRA source).
//
// MIRA (src/mcp/client.rs) builds its remote MCP client with rmcp's
// StreamableHttpClientTransport. The only config MIRA sets is the URL and,
// when the server entry has `auth_token`, `config.auth_header(token)`. rmcp
// then sends `Authorization: Bearer <token>` on every request. The rmcp crate
// is not vendored in the MIRA repo, so the points below about rmcp come from
// the MCP 2025-03-26 Streamable HTTP spec and the rmcp client behavior; they
// must be confirmed by the real E2E test (T6).
//
//   - Every client message is a POST to the endpoint. rmcp sends
//     `Accept: application/json, text/event-stream` and
//     `Content-Type: application/json`. A server may answer a request with
//     either `application/json` or an SSE stream. The relay answers with a
//     single `application/json` body. That is allowed and is the simplest.
//   - Notifications (and client responses) must get `202 Accepted` with no
//     body. rmcp treats 202 as success for these.
//   - The server assigns `Mcp-Session-Id` in the response to `initialize`.
//     rmcp stores it and sends it on every later request. rmcp also sends
//     `DELETE` with the session id when it closes: answer 204.
//   - After the `initialized` notification, rmcp opens `GET` with
//     `Accept: text/event-stream` to receive server-initiated messages. If the
//     server answers `405 Method Not Allowed`, rmcp treats it as "no standalone
//     stream" and goes on. That is what the MVP does (GET -> 405).
//   - Because the relay never opens SSE, server-initiated messages from
//     ibisOffice are logged and dropped (see Hub.deliver).
//   - rmcp may add `MCP-Protocol-Version` on later requests. The relay ignores
//     it and does not validate it.
//   - A JSON-RPC error body with HTTP 200 is used for "offline" and "timeout",
//     so MIRA shows the message to the model instead of a transport failure.

// JSON-RPC error codes used by the relay.
const (
	codeOffline = -32000
	codeTimeout = -32001
	codeBad     = -32600
	codeInner   = -32603
)

const (
	headerSession = "Mcp-Session-Id"
	maxBodyBytes  = 16 << 20
)

// Config configures a Server.
type Config struct {
	// AuthToken is the bearer token MIRA sends (`auth_token` in its MCP config).
	// An empty value rejects all requests.
	AuthToken string
	// DeviceAuth checks a Connector device token. A nil func rejects all.
	DeviceAuth func(token string) bool
	// DeviceLookup maps a device token to a device key ("user/device"). It is
	// used for /connect when DeviceAuth does not accept the token. Optional.
	DeviceLookup func(token string) (key string, ok bool)
	// MiraLookup maps a per-device MIRA token to a device key. It is used for
	// /mcp when AuthToken does not match. Optional.
	MiraLookup func(token string) (key string, ok bool)
	// KnownDevices lists the device keys that still exist in the store. Sweep
	// uses it to drop hubs of revoked devices. Optional.
	KnownDevices func() (map[string]bool, error)
	// OnPresence is called when a device Connector attaches (online=true) or
	// detaches (online=false). Optional.
	OnPresence func(key string, online bool)
	// PairHandler, if set, is served at /pair (see PairStore.PairHandler).
	PairHandler http.Handler
	// Admin, if set, is served under /admin/ (see Admin). Nil means /admin is off (404).
	Admin http.Handler
	// Timeout is the max wait for a response from the Connector. Default 120 s.
	Timeout time.Duration
}

// Server is the HTTP handler for /mcp and /connect.
type Server struct {
	cfg Config
	Hub *Hub

	mu       sync.Mutex
	sessions map[string]string // session id -> owner device key ("" = legacy)
	devHubs  map[string]*Hub   // device key -> that device's Hub
}

// NewServer creates a Server with a fresh Hub.
func NewServer(cfg Config) *Server {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 120 * time.Second
	}
	return &Server{cfg: cfg, Hub: NewHub(), sessions: make(map[string]string), devHubs: make(map[string]*Hub)}
}

// Handler returns the HTTP routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", s.handleMCP)
	mux.HandleFunc("/connect", s.handleConnect)
	if s.cfg.PairHandler != nil {
		mux.Handle("/pair", s.cfg.PairHandler)
	}
	if s.cfg.Admin != nil {
		mux.Handle("/admin/", s.cfg.Admin)
		mux.HandleFunc("/admin", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/admin/", http.StatusPermanentRedirect)
		})
	}
	return mux
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func tokenEq(got, want string) bool {
	if want == "" || got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// hubFor returns the Hub of a device key, creating it on first use.
func (s *Server) hubFor(key string) *Hub {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.devHubs[key]
	if h == nil {
		h = NewHub()
		s.devHubs[key] = h
	}
	return h
}

// DeviceOnline reports whether a Connector is attached for the device key.
func (s *Server) DeviceOnline(key string) bool {
	s.mu.Lock()
	h := s.devHubs[key]
	s.mu.Unlock()
	return h != nil && h.Connected()
}

// DisconnectDevice closes the Connector of a device at once and forgets its
// sessions. Call it after revoke or re-pairing, so the old Connector cannot
// keep serving requests until the next Sweep.
func (s *Server) DisconnectDevice(key string) {
	s.mu.Lock()
	h := s.devHubs[key]
	for sid, owner := range s.sessions {
		if owner == key {
			delete(s.sessions, sid)
		}
	}
	s.mu.Unlock()
	if h != nil {
		h.Close()
	}
}

// Sweep drops the in-memory hubs and sessions of devices that are no longer in
// the store (revoked). A Connector still attached for such a device is closed.
// Call it on a timer.
func (s *Server) Sweep() {
	if s.cfg.KnownDevices == nil {
		return
	}
	known, err := s.cfg.KnownDevices()
	if err != nil {
		return // keep the hubs; try again later
	}
	var gone []*Hub
	s.mu.Lock()
	for key, h := range s.devHubs {
		if known[key] {
			continue
		}
		delete(s.devHubs, key)
		gone = append(gone, h)
		for sid, owner := range s.sessions {
			if owner == key {
				delete(s.sessions, sid)
			}
		}
	}
	s.mu.Unlock()
	for _, h := range gone {
		h.Close()
	}
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	tok := bearer(r)
	var hub *Hub
	var owner string
	if tokenEq(tok, s.cfg.AuthToken) {
		hub = s.Hub
	} else if s.cfg.MiraLookup != nil && tok != "" {
		if key, ok := s.cfg.MiraLookup(tok); ok {
			hub, owner = s.hubFor(key), key
		}
	}
	if hub == nil {
		w.Header().Set("WWW-Authenticate", `Bearer`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch r.Method {
	case http.MethodPost:
		s.handlePost(w, r, hub, owner)
	case http.MethodDelete:
		if id := r.Header.Get(headerSession); id != "" {
			s.mu.Lock()
			if s.sessions[id] == owner {
				delete(s.sessions, id)
			}
			s.mu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
	default: // GET: no standalone SSE stream in the MVP
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handlePost(w http.ResponseWriter, r *http.Request, hub *Hub, owner string) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeRPCError(w, http.StatusBadRequest, nil, codeBad, "cannot read request body")
		return
	}
	trimmed := strings.TrimSpace(string(body))
	if strings.HasPrefix(trimmed, "[") {
		writeRPCError(w, http.StatusBadRequest, nil, codeBad, "JSON-RPC batches are not supported")
		return
	}
	var head rpcHead
	if err := json.Unmarshal(body, &head); err != nil {
		writeRPCError(w, http.StatusBadRequest, nil, codeBad, "invalid JSON")
		return
	}
	hasID := len(head.ID) > 0 && string(head.ID) != "null"

	// Session check. A missing header is tolerated; an unknown one is not.
	if sid := r.Header.Get(headerSession); sid != "" && head.Method != "initialize" {
		s.mu.Lock()
		o, ok := s.sessions[sid]
		s.mu.Unlock()
		if !ok || o != owner {
			// MCP spec: unknown session -> 404, the client then re-initializes.
			http.Error(w, "unknown session", http.StatusNotFound)
			return
		}
	}

	// Notification, or a client response to a server request: forward, 202.
	if head.Method == "" || !hasID {
		if err := hub.Notify(r.Context(), body); err != nil {
			status := http.StatusBadGateway
			code := codeInner
			if errors.Is(err, ErrOffline) {
				status, code = http.StatusServiceUnavailable, codeOffline
			}
			writeRPCError(w, status, nil, code, err.Error())
			return
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.Timeout)
	defer cancel()
	resp, err := hub.Call(ctx, head.ID, body)
	if err != nil {
		switch {
		case errors.Is(err, ErrOffline):
			writeRPCError(w, http.StatusOK, head.ID, codeOffline, err.Error())
		case errors.Is(err, context.DeadlineExceeded):
			writeRPCError(w, http.StatusOK, head.ID, codeTimeout, "ibisOffice did not answer in time")
		case errors.Is(err, context.Canceled):
			// The HTTP client went away. Nothing to write.
		default:
			writeRPCError(w, http.StatusOK, head.ID, codeInner, err.Error())
		}
		return
	}

	if head.Method == "initialize" && !hasRPCError(resp) {
		sid := newSessionID()
		s.mu.Lock()
		s.sessions[sid] = owner
		s.mu.Unlock()
		w.Header().Set(headerSession, sid)
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(resp)
}

func hasRPCError(resp []byte) bool {
	var m struct {
		Error json.RawMessage `json:"error"`
	}
	return json.Unmarshal(resp, &m) == nil && len(m.Error) > 0 && string(m.Error) != "null"
}

func newSessionID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeRPCError(w http.ResponseWriter, status int, id json.RawMessage, code int, msg string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	out, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": code, "message": msg},
	})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(out)
}

func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	tok := bearer(r)
	var hub *Hub
	var devKey string
	if tok != "" && s.cfg.DeviceAuth != nil && s.cfg.DeviceAuth(tok) {
		hub = s.Hub
	} else if tok != "" && s.cfg.DeviceLookup != nil {
		if key, ok := s.cfg.DeviceLookup(tok); ok {
			hub, devKey = s.hubFor(key), key
		}
	}
	if hub == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept already wrote the error
	}
	ws.SetReadLimit(maxBodyBytes)
	c := &connection{ws: ws, done: make(chan struct{})}
	hub.attach(c)
	if devKey != "" && s.cfg.OnPresence != nil {
		s.cfg.OnPresence(devKey, true)
	}
	log.Printf("relay: connector attached from %s", r.RemoteAddr)
	hub.readLoop(r.Context(), c)
	hub.detach(c)
	if devKey != "" && s.cfg.OnPresence != nil {
		// A newer Connector may have replaced this one: report the hub state.
		s.cfg.OnPresence(devKey, hub.Connected())
	}
	_ = ws.CloseNow()
	log.Printf("relay: connector detached")
}
