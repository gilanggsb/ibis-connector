package relay

import (
	"context"
	"crypto/rand"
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

	"github.com/local/mira-ibis-bridge/internal/calllog"
	"github.com/local/mira-ibis-bridge/internal/proto"
)

// JSON-RPC error codes used by the relay.
const (
	codeOffline = -32000
	codeTimeout = -32001
	codeBad     = -32600
	codeInner   = -32603
)

const headerSession = "Mcp-Session-Id"

// Config configures a Server.
type Config struct {
	// DeviceLookup maps a Connector device token to a device key ("user/device").
	// Used for /connect. A nil func rejects all.
	DeviceLookup func(token string) (key string, ok bool)
	// MiraLookup maps a per-device MIRA token to a device key. Used for /mcp.
	// A nil func rejects all.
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
	// Calls, if set, records every MIRA call (see CallLog). Optional.
	Calls *CallLog
	// Timeout is the max wait for a response from the Connector. Default 120 s.
	Timeout time.Duration
}

// Server is the HTTP handler for /mcp and /connect.
type Server struct {
	cfg Config

	mu       sync.Mutex
	sessions map[string]string // session id -> owner device key
	devHubs  map[string]*Hub   // device key -> that device's Hub
}

// NewServer creates a Server with a fresh Hub.
func NewServer(cfg Config) *Server {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 120 * time.Second
	}
	return &Server{cfg: cfg, sessions: make(map[string]string), devHubs: make(map[string]*Hub)}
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
	s.purgeSessions(func(owner string) bool { return owner == key })
	s.mu.Unlock()
	if h != nil {
		h.Close()
	}
}

// purgeSessions deletes the sessions whose owner matches pred. Caller holds s.mu.
func (s *Server) purgeSessions(pred func(owner string) bool) {
	for sid, owner := range s.sessions {
		if pred(owner) {
			delete(s.sessions, sid)
		}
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
		s.purgeSessions(func(owner string) bool { return owner == key })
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
	if s.cfg.MiraLookup != nil && tok != "" {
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
	body, head, ok := readRPC(w, r)
	if !ok {
		return
	}
	if !s.sessionOK(r, head, owner) {
		// MCP spec: unknown session -> 404, the client then re-initializes.
		http.Error(w, "unknown session", http.StatusNotFound)
		return
	}
	// Notification, or a client response to a server request: forward, 202.
	hasID := len(head.ID) > 0 && string(head.ID) != "null"
	if head.Method == "" || !hasID {
		forwardNotification(w, r, hub, body)
		return
	}
	s.forwardCall(w, r, hub, owner, head, body)
}

// readRPC reads and checks the request body. On failure it writes the error
// and returns ok=false.
func readRPC(w http.ResponseWriter, r *http.Request) (body []byte, head rpcHead, ok bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, proto.MaxMessage))
	if err != nil {
		writeRPCError(w, http.StatusBadRequest, nil, codeBad, "cannot read request body")
		return nil, head, false
	}
	if strings.HasPrefix(strings.TrimSpace(string(body)), "[") {
		writeRPCError(w, http.StatusBadRequest, nil, codeBad, "JSON-RPC batches are not supported")
		return nil, head, false
	}
	if err := json.Unmarshal(body, &head); err != nil {
		writeRPCError(w, http.StatusBadRequest, nil, codeBad, "invalid JSON")
		return nil, head, false
	}
	return body, head, true
}

// sessionOK checks the session header. A missing header is tolerated; an
// unknown one, or one owned by another device, is not.
func (s *Server) sessionOK(r *http.Request, head rpcHead, owner string) bool {
	sid := r.Header.Get(headerSession)
	if sid == "" || head.Method == "initialize" {
		return true
	}
	s.mu.Lock()
	o, ok := s.sessions[sid]
	s.mu.Unlock()
	return ok && o == owner
}

func forwardNotification(w http.ResponseWriter, r *http.Request, hub *Hub, body []byte) {
	if err := hub.Notify(r.Context(), body); err != nil {
		status, code := http.StatusBadGateway, codeInner
		if errors.Is(err, ErrOffline) {
			status, code = http.StatusServiceUnavailable, codeOffline
		}
		writeRPCError(w, status, nil, code, err.Error())
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) forwardCall(w http.ResponseWriter, r *http.Request, hub *Hub, owner string, head rpcHead, body []byte) {
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.Timeout)
	defer cancel()
	start := time.Now()
	ent := Entry{Time: start.UTC(), ID: string(head.ID), Method: head.Method}
	ent.User, ent.Device, _ = strings.Cut(owner, "/")
	ent.Tool, ent.Args = calllog.Summarize(head.Method, head.Params)
	record := func(status, msg string, size int) {
		ent.Status, ent.Error, ent.Size = status, msg, size
		ent.DurMS = time.Since(start).Milliseconds()
		s.cfg.Calls.Record(ent)
	}
	resp, err := hub.Call(ctx, head.ID, body)
	if err != nil {
		switch {
		case errors.Is(err, ErrOffline):
			record(calllog.StatusError, err.Error(), 0)
			writeRPCError(w, http.StatusOK, head.ID, codeOffline, err.Error())
		case errors.Is(err, context.DeadlineExceeded):
			record(calllog.StatusTimeout, "ibisOffice did not answer in time", 0)
			writeRPCError(w, http.StatusOK, head.ID, codeTimeout, "ibisOffice did not answer in time")
		case errors.Is(err, context.Canceled):
			// The HTTP client went away. Nothing to write.
			record(calllog.StatusError, "client canceled", 0)
		default:
			record(calllog.StatusError, err.Error(), 0)
			writeRPCError(w, http.StatusOK, head.ID, codeInner, err.Error())
		}
		return
	}
	status, msg, size := calllog.ParseReply(resp)
	record(status, msg, size)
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
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(proto.RPCError(id, code, msg))
}

func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	tok := bearer(r)
	var hub *Hub
	var devKey string
	if tok != "" && s.cfg.DeviceLookup != nil {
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
	ws.SetReadLimit(proto.MaxMessage)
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
