package relay

import (
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

//go:embed web/index.html web/app.js web/style.css
var webFS embed.FS

const (
	adminCSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
		"frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
	adminMaxBody   = 4 << 10
	adminRatePerMn = 60
)

// Admin serves the admin UI and its JSON API. The API needs a login session
// (cookie). Only the static files, login and logout are open without one.
type Admin struct {
	Store *PairStore
	// AuditPath is the JSONL audit file.
	AuditPath string
	// Online and Disconnect link to the running Server. Both optional.
	Online     func(key string) bool
	Disconnect func(key string)
	// Calls is the call log served at /admin/api/calls. Optional (empty list).
	Calls *CallLog

	now func() time.Time

	mu       sync.Mutex // guards audit file writes
	rates    *window    // API calls per user
	logins   *window    // failed logins and failed password checks per user
	sessions *sessionStore
}

// NewAdmin returns an Admin. Wire Online and Disconnect to the Server.
func NewAdmin(store *PairStore, auditPath string) *Admin {
	a := &Admin{Store: store, AuditPath: auditPath, now: time.Now,
		rates: newWindow(adminRatePerMn, time.Minute), logins: newWindow(loginTries, loginWindow)}
	a.sessions = newSessionStore(func() time.Time { return a.now() })
	return a
}

func setAdminHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", adminCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
}

func (a *Admin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setAdminHeaders(w)
	if strings.HasPrefix(r.URL.Path, "/admin/api/") {
		w.Header().Set("Cache-Control", "no-store")
	}

	switch r.URL.Path {
	case "/admin/", "/admin/index.html":
		a.static(w, r, "web/index.html", "text/html; charset=utf-8")
		return
	case "/admin/app.js":
		a.static(w, r, "web/app.js", "text/javascript; charset=utf-8")
		return
	case "/admin/style.css":
		a.static(w, r, "web/style.css", "text/css; charset=utf-8")
		return
	}

	if !strings.HasPrefix(r.URL.Path, "/admin/api/") {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == "/admin/api/login" {
		a.login(w, r)
		return
	}
	sid, sess, ok := a.session(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	user := sess.user
	if sess.mustChange && r.URL.Path != "/admin/api/change-password" && r.URL.Path != "/admin/api/logout" {
		http.Error(w, "password change required", http.StatusForbidden)
		return
	}
	if !a.allow(user) {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	switch r.URL.Path {
	case "/admin/api/me":
		a.getOnly(w, r, func() {
			writeJSON(w, map[string]any{"user": user, "must_change": sess.mustChange})
		})
	case "/admin/api/devices":
		a.getOnly(w, r, a.listDevices(w))
	case "/admin/api/audit":
		a.getOnly(w, r, a.listAudit(w))
	case "/admin/api/calls":
		a.getOnly(w, r, a.listCalls(w, r))
	case "/admin/api/pair":
		a.mutate(w, r, user, a.doPair)
	case "/admin/api/revoke":
		a.mutate(w, r, user, a.doRevoke)
	case "/admin/api/logout":
		a.logout(w, r, sid)
	case "/admin/api/change-password":
		a.changePassword(w, r, user)
	default:
		http.NotFound(w, r)
	}
}

// session returns the live session for the request cookie.
func (a *Admin) session(r *http.Request) (string, adminSession, bool) {
	c, err := r.Cookie(adminCookie)
	if err != nil {
		return "", adminSession{}, false
	}
	s, ok := a.sessions.get(c.Value)
	return c.Value, s, ok
}

func setSessionCookie(w http.ResponseWriter, id string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: adminCookie, Value: id, Path: adminCookiePath, MaxAge: maxAge,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode,
	})
}

// postBody checks method and CSRF, then reads the limited body.
func postBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return nil, false
	}
	if !csrfOK(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return nil, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, adminMaxBody))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return nil, false
	}
	return body, true
}

func (a *Admin) login(w http.ResponseWriter, r *http.Request) {
	body, ok := postBody(w, r)
	if !ok {
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if decodeStrict(body, &req) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	now := a.now()
	// Key failures on a fixed set so random usernames cannot grow the map.
	key := "?"
	if req.Username == AdminUser {
		key = AdminUser
	}
	if a.logins.blocked(key, now) {
		http.Error(w, "too many attempts, try later", http.StatusTooManyRequests)
		return
	}
	good, must, err := a.Store.VerifyAdmin(req.Username, req.Password)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if !good {
		a.logins.add(key, now)
		http.Error(w, "invalid username or password", http.StatusUnauthorized)
		return
	}
	id, err := a.sessions.create(AdminUser, must)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	a.audit(AuditEntry{Who: AdminUser, Action: "login"})
	setSessionCookie(w, id, adminCookieMaxAg)
	writeJSON(w, map[string]any{"user": AdminUser, "must_change": must})
}

func (a *Admin) logout(w http.ResponseWriter, r *http.Request, sid string) {
	if _, ok := postBody(w, r); !ok {
		return
	}
	a.sessions.delete(sid)
	setSessionCookie(w, "", -1)
	writeJSON(w, map[string]bool{"ok": true})
}

func (a *Admin) changePassword(w http.ResponseWriter, r *http.Request, user string) {
	body, ok := postBody(w, r)
	if !ok {
		return
	}
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if decodeStrict(body, &req) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	now := a.now()
	if a.logins.blocked(user, now) {
		http.Error(w, "too many attempts, try later", http.StatusTooManyRequests)
		return
	}
	switch err := a.Store.SetAdminPassword(req.Current, req.New); {
	case errors.Is(err, ErrBadPassword):
		a.logins.add(user, now)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	case errors.Is(err, ErrWeakPassword), errors.Is(err, ErrSamePassword):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case err != nil:
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	a.sessions.clear()
	id, err := a.sessions.create(user, false)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	a.audit(AuditEntry{Who: user, Action: "password_change"})
	setSessionCookie(w, id, adminCookieMaxAg)
	writeJSON(w, map[string]any{"user": user, "must_change": false})
}

func (a *Admin) static(w http.ResponseWriter, r *http.Request, name, ctype string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	b, err := fs.ReadFile(webFS, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ctype)
	_, _ = w.Write(b)
}

func (a *Admin) getOnly(w http.ResponseWriter, r *http.Request, fn func()) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	fn()
}

// allow is a per-user sliding-window rate limit for the API.
func (a *Admin) allow(who string) bool {
	return a.rates.allow(who, a.now())
}

// csrfOK requires POST, an Origin equal to our own host, the custom header and
// a JSON content type.
func csrfOK(r *http.Request) bool {
	if r.Header.Get("X-Requested-With") != "ibis-admin" {
		return false
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
		return false
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	return strings.HasPrefix(ct, "application/json")
}

func (a *Admin) mutate(w http.ResponseWriter, r *http.Request, who string, fn func(who string, body []byte) (any, error)) {
	body, ok := postBody(w, r)
	if !ok {
		return
	}
	out, err := fn(who, body)
	switch {
	case errors.Is(err, ErrBadName):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, errNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, errBadBody):
		http.Error(w, "bad request", http.StatusBadRequest)
	case err != nil:
		http.Error(w, "internal error", http.StatusInternalServerError)
	default:
		writeJSON(w, out)
	}
}

var (
	errNotFound = errors.New("no matching device")
	errBadBody  = errors.New("bad body")
)

func decodeStrict(body []byte, v any) error {
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errBadBody
	}
	return nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

type adminDevice struct {
	User     string     `json:"user"`
	Device   string     `json:"device"`
	Online   bool       `json:"online"`
	LastSeen *time.Time `json:"last_seen,omitempty"`
	Created  time.Time  `json:"created"`
}

func (a *Admin) listDevices(w http.ResponseWriter) func() {
	return func() {
		devs, err := a.Store.Devices()
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		out := make([]adminDevice, 0, len(devs))
		for _, d := range devs {
			ad := adminDevice{User: d.User, Device: d.Device, Online: d.Online, Created: d.Created}
			if a.Online != nil {
				ad.Online = a.Online(d.User + "/" + d.Device)
			}
			if !d.LastSeen.IsZero() {
				t := d.LastSeen
				ad.LastSeen = &t
			}
			out = append(out, ad)
		}
		writeJSON(w, out)
	}
}

func (a *Admin) doPair(who string, body []byte) (any, error) {
	var req struct {
		User   string `json:"user"`
		Device string `json:"device"`
	}
	if err := decodeStrict(body, &req); err != nil {
		return nil, err
	}
	code, err := a.Store.NewCodeFor(req.User, req.Device) // validates names
	if err != nil {
		return nil, err
	}
	// The code itself is never logged.
	a.audit(AuditEntry{Who: who, Action: "pair", Target: req.User + "/" + req.Device})
	return map[string]any{"code": code, "expires_in": int(CodeTTL.Seconds())}, nil
}

func (a *Admin) doRevoke(who string, body []byte) (any, error) {
	var req struct {
		User   string `json:"user"`
		Device string `json:"device"`
	}
	if err := decodeStrict(body, &req); err != nil {
		return nil, err
	}
	if !ValidName(req.User) || (req.Device != "" && !ValidName(req.Device)) {
		return nil, ErrBadName
	}
	before, err := a.Store.Devices()
	if err != nil {
		return nil, err
	}
	n, err := a.Store.RevokeDevices(req.User, req.Device)
	if err != nil {
		return nil, err
	}
	for _, d := range before {
		if d.User == req.User && (req.Device == "" || d.Device == req.Device) && a.Disconnect != nil {
			a.Disconnect(d.User + "/" + d.Device) // drop the Connector now
		}
	}
	target := req.User
	if req.Device != "" {
		target += "/" + req.Device
	}
	if n == 0 {
		return nil, errNotFound
	}
	a.audit(AuditEntry{Who: who, Action: "revoke", Target: target})
	return map[string]int{"revoked": n}, nil
}
