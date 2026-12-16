package relay

import (
	"bufio"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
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
	auditMaxLines  = 200
)

// AuditEntry is one line of the append-only audit log.
type AuditEntry struct {
	Time   time.Time `json:"time"`
	Who    string    `json:"who"`    // Access email
	Action string    `json:"action"` // pair, revoke
	Target string    `json:"target"` // user/device, or user
	Detail string    `json:"detail,omitempty"`
}

// Admin serves the admin UI and its JSON API. Every request needs a valid
// Cloudflare Access JWT. Build it only when Access is configured; without it,
// leave Config.Admin nil so /admin answers 404.
type Admin struct {
	Store    *PairStore
	Verifier *AccessVerifier
	// Emails is an optional allowlist (lower case). Empty allows any Access user.
	Emails map[string]bool
	// AuditPath is the JSONL audit file.
	AuditPath string
	// Online and Disconnect link to the running Server. Both optional.
	Online     func(key string) bool
	Disconnect func(key string)

	now func() time.Time

	mu    sync.Mutex // guards audit file writes and rate state
	rates map[string][]time.Time
}

// NewAdmin returns an Admin. Wire Online and Disconnect to the Server.
func NewAdmin(store *PairStore, v *AccessVerifier, emails []string, auditPath string) *Admin {
	m := map[string]bool{}
	for _, e := range emails {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
			m[e] = true
		}
	}
	return &Admin{Store: store, Verifier: v, Emails: m, AuditPath: auditPath,
		now: time.Now, rates: map[string][]time.Time{}}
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
	email, err := a.Verifier.Verify(r.Header.Get("Cf-Access-Jwt-Assertion"))
	if err != nil || email == "" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if len(a.Emails) > 0 && !a.Emails[email] {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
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
	if !a.allow(email) {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	switch r.URL.Path {
	case "/admin/api/me":
		a.getOnly(w, r, func() { writeJSON(w, map[string]string{"email": email}) })
	case "/admin/api/devices":
		a.getOnly(w, r, a.listDevices(w))
	case "/admin/api/audit":
		a.getOnly(w, r, a.listAudit(w))
	case "/admin/api/pair":
		a.mutate(w, r, email, a.doPair)
	case "/admin/api/revoke":
		a.mutate(w, r, email, a.doRevoke)
	default:
		http.NotFound(w, r)
	}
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
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	recent := a.rates[who][:0]
	for _, t := range a.rates[who] {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	if len(recent) >= adminRatePerMn {
		a.rates[who] = recent
		return false
	}
	a.rates[who] = append(recent, now)
	return true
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

func (a *Admin) mutate(w http.ResponseWriter, r *http.Request, email string, fn func(who string, body []byte) (any, error)) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !csrfOK(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, adminMaxBody))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	out, err := fn(email, body)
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

func (a *Admin) audit(e AuditEntry) {
	e.Time = a.now().UTC()
	b, _ := json.Marshal(e)
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := os.OpenFile(a.AuditPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

func (a *Admin) listAudit(w http.ResponseWriter) func() {
	return func() {
		a.mu.Lock()
		f, err := os.Open(a.AuditPath)
		a.mu.Unlock()
		out := []AuditEntry{}
		if err == nil {
			defer f.Close()
			sc := bufio.NewScanner(f)
			sc.Buffer(make([]byte, 64<<10), 1<<20)
			for sc.Scan() {
				var e AuditEntry
				if json.Unmarshal(sc.Bytes(), &e) == nil {
					out = append(out, e)
					if len(out) > auditMaxLines {
						out = out[1:]
					}
				}
			}
		}
		// Newest first.
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
		writeJSON(w, out)
	}
}
