package relay

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// JWT helpers below are only used by access_test.go; T4 removes them with it.
const (
	testTeam = "team.example.cloudflareaccess.com"
	testAud  = "aud-tag-123"
)

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func genKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// signJWT builds an RS256 token. claims override the defaults.
func signJWT(t *testing.T, key *rsa.PrivateKey, kid, alg string, claims map[string]any) string {
	t.Helper()
	c := map[string]any{
		"aud": []string{testAud}, "iss": "https://" + testTeam,
		"exp": time.Now().Add(time.Hour).Unix(), "email": "Admin@Example.com",
	}
	for k, v := range claims {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	hb, _ := json.Marshal(map[string]string{"alg": alg, "kid": kid, "typ": "JWT"})
	pb, _ := json.Marshal(c)
	in := b64(hb) + "." + b64(pb)
	sum := sha256.Sum256([]byte(in))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return in + "." + b64(sig)
}

const testNewPass = "a-new-strong-password"

type adminEnv struct {
	store *PairStore
	srv   *Server
	admin *Admin
	ts    *httptest.Server
	audit string
	pass  string // one-time bootstrap password

	mu  sync.Mutex
	clk time.Time
}

func (e *adminEnv) now() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.clk
}

func (e *adminEnv) advance(d time.Duration) {
	e.mu.Lock()
	e.clk = e.clk.Add(d)
	e.mu.Unlock()
}

func newAdminEnv(t *testing.T) *adminEnv {
	t.Helper()
	e := &adminEnv{clk: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	e.store = NewPairStore(t.TempDir() + "/store.json")
	e.audit = t.TempDir() + "/audit.jsonl"
	pw, created, err := e.store.EnsureAdmin()
	if err != nil || !created {
		t.Fatalf("EnsureAdmin: %v %v", created, err)
	}
	e.pass = pw
	e.admin = NewAdmin(e.store, e.audit)
	e.admin.now = e.now
	e.srv = NewServer(Config{
		DeviceLookup: e.store.LookupDeviceToken,
		MiraLookup:   e.store.LookupMiraToken,
		KnownDevices: e.store.KnownDevices,
		PairHandler:  e.store.PairHandler(),
		Admin:        e.admin,
		Timeout:      5 * time.Second,
	})
	e.admin.Online, e.admin.Disconnect = e.srv.DeviceOnline, e.srv.DisconnectDevice
	e.store.OnPaired = e.srv.DisconnectDevice
	e.ts = httptest.NewServer(e.srv.Handler())
	t.Cleanup(e.ts.Close)
	return e
}

// do sends a request with the session id as cookie (empty means none).
func (e *adminEnv) do(t *testing.T, method, path, sid, body string, hdr map[string]string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, e.ts.URL+path, strings.NewReader(body))
	if sid != "" {
		req.AddCookie(&http.Cookie{Name: adminCookie, Value: sid})
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func (e *adminEnv) csrf() map[string]string {
	return map[string]string{
		"Origin": e.ts.URL, "X-Requested-With": "ibis-admin", "Content-Type": "application/json",
	}
}

func cookieOf(resp *http.Response) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == adminCookie {
			return c
		}
	}
	return nil
}

// rawLogin posts a login and returns the response, body and session id.
func (e *adminEnv) rawLogin(t *testing.T, user, pass string) (*http.Response, string, string) {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"username": user, "password": pass})
	resp, body := e.do(t, "POST", "/admin/api/login", "", string(b), e.csrf())
	sid := ""
	if c := cookieOf(resp); c != nil {
		sid = c.Value
	}
	return resp, body, sid
}

// login logs in with the bootstrap password: the session still has must_change.
func (e *adminEnv) login(t *testing.T) string {
	t.Helper()
	resp, body, sid := e.rawLogin(t, AdminUser, e.pass)
	if resp.StatusCode != 200 || sid == "" {
		t.Fatalf("login: %d %s", resp.StatusCode, body)
	}
	return sid
}

func (e *adminEnv) changePass(t *testing.T, sid, cur, next string) (*http.Response, string) {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"current": cur, "new": next})
	return e.do(t, "POST", "/admin/api/change-password", sid, string(b), e.csrf())
}

// ready logs in and completes the forced password change. It returns a full session.
func (e *adminEnv) ready(t *testing.T) string {
	t.Helper()
	sid := e.login(t)
	resp, body := e.changePass(t, sid, e.pass, testNewPass)
	c := cookieOf(resp)
	if resp.StatusCode != 200 || c == nil {
		t.Fatalf("change-password: %d %s", resp.StatusCode, body)
	}
	return c.Value
}

func TestAdminOffWithoutConfig(t *testing.T) {
	_, ts := newTestRelay(t, relayOpts{timeout: time.Second}).both()
	for _, p := range []string{"/admin/", "/admin", "/admin/api/devices"} {
		resp, err := http.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Fatalf("%s: status %d, want 404", p, resp.StatusCode)
		}
	}
}

func TestAdminAPINeedsSession(t *testing.T) {
	e := newAdminEnv(t)
	for _, p := range []string{"/admin/api/me", "/admin/api/devices", "/admin/api/audit"} {
		if resp, _ := e.do(t, "GET", p, "", "", nil); resp.StatusCode != 401 {
			t.Errorf("GET %s: %d, want 401", p, resp.StatusCode)
		}
		if resp, _ := e.do(t, "GET", p, "bogus-session", "", nil); resp.StatusCode != 401 {
			t.Errorf("GET %s bogus cookie: %d, want 401", p, resp.StatusCode)
		}
	}
	for _, p := range []string{"/admin/api/pair", "/admin/api/revoke", "/admin/api/logout", "/admin/api/change-password"} {
		if resp, _ := e.do(t, "POST", p, "", `{}`, e.csrf()); resp.StatusCode != 401 {
			t.Errorf("POST %s: %d, want 401", p, resp.StatusCode)
		}
	}
	// The login page itself is public.
	for _, p := range []string{"/admin/", "/admin/app.js", "/admin/style.css"} {
		if resp, _ := e.do(t, "GET", p, "", "", nil); resp.StatusCode != 200 {
			t.Errorf("GET %s: %d, want 200", p, resp.StatusCode)
		}
	}
}

func TestAdminLoginCookieFlags(t *testing.T) {
	e := newAdminEnv(t)
	resp, body, sid := e.rawLogin(t, AdminUser, e.pass)
	if resp.StatusCode != 200 || !strings.Contains(body, `"must_change":true`) {
		t.Fatalf("login: %d %s", resp.StatusCode, body)
	}
	c := cookieOf(resp)
	if c == nil || len(sid) < 43 {
		t.Fatalf("cookie %+v", c)
	}
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/admin" {
		t.Errorf("cookie flags: %+v", c)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Error("login without no-store")
	}
}

func TestAdminLoginFailures(t *testing.T) {
	e := newAdminEnv(t)
	r1, b1, s1 := e.rawLogin(t, AdminUser, "wrong-password")
	r2, b2, s2 := e.rawLogin(t, "nobody", e.pass)
	if r1.StatusCode != 401 || r2.StatusCode != 401 || b1 != b2 || s1 != "" || s2 != "" {
		t.Fatalf("different failures: %d %q / %d %q", r1.StatusCode, b1, r2.StatusCode, b2)
	}
	// Login needs the CSRF headers too.
	b, _ := json.Marshal(map[string]string{"username": AdminUser, "password": e.pass})
	if resp, _ := e.do(t, "POST", "/admin/api/login", "", string(b), nil); resp.StatusCode != 403 {
		t.Fatalf("login without csrf: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "GET", "/admin/api/login", "", "", nil); resp.StatusCode != 405 {
		t.Fatalf("GET login: %d", resp.StatusCode)
	}
}

func TestAdminLoginRateLimit(t *testing.T) {
	e := newAdminEnv(t)
	for i := 0; i < loginTries; i++ {
		if resp, _, _ := e.rawLogin(t, AdminUser, "wrong"); resp.StatusCode != 401 {
			t.Fatalf("try %d: %d, want 401", i+1, resp.StatusCode)
		}
	}
	// The 6th try is blocked, even with the right password.
	if resp, _, sid := e.rawLogin(t, AdminUser, e.pass); resp.StatusCode != 429 || sid != "" {
		t.Fatalf("6th try: %d, want 429", resp.StatusCode)
	}
	e.advance(loginWindow + time.Second)
	if resp, _, _ := e.rawLogin(t, AdminUser, e.pass); resp.StatusCode != 200 {
		t.Fatalf("after window: %d, want 200", resp.StatusCode)
	}
}

func TestAdminMustChangeBlocksAPI(t *testing.T) {
	e := newAdminEnv(t)
	sid := e.login(t)
	for _, p := range []string{"/admin/api/me", "/admin/api/devices", "/admin/api/audit"} {
		if resp, _ := e.do(t, "GET", p, sid, "", nil); resp.StatusCode != 403 {
			t.Errorf("GET %s: %d, want 403", p, resp.StatusCode)
		}
	}
	for _, p := range []string{"/admin/api/pair", "/admin/api/revoke"} {
		if resp, _ := e.do(t, "POST", p, sid, `{"user":"alice","device":"x"}`, e.csrf()); resp.StatusCode != 403 {
			t.Errorf("POST %s: %d, want 403", p, resp.StatusCode)
		}
	}
	if devs, _ := e.store.Devices(); len(devs) != 0 {
		t.Fatal("device created while must_change")
	}
	// Logout is allowed and ends the session.
	if resp, _ := e.do(t, "POST", "/admin/api/logout", sid, `{}`, e.csrf()); resp.StatusCode != 200 {
		t.Fatalf("logout: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "GET", "/admin/api/devices", sid, "", nil); resp.StatusCode != 401 {
		t.Fatalf("after logout: %d, want 401", resp.StatusCode)
	}
}

func TestAdminChangePassword(t *testing.T) {
	e := newAdminEnv(t)
	sid := e.login(t)
	bad := []struct {
		cur, next string
		want      int
	}{
		{"wrong", testNewPass, 401},
		{e.pass, "short", 400},
		{e.pass, e.pass[:11], 400},
		{e.pass, e.pass, 400}, // same as current
	}
	for _, c := range bad {
		if resp, body := e.changePass(t, sid, c.cur, c.next); resp.StatusCode != c.want {
			t.Errorf("change %q->%q: %d %s, want %d", c.cur, c.next, resp.StatusCode, body, c.want)
		}
	}
	// Still must_change after failures.
	if resp, _ := e.do(t, "GET", "/admin/api/devices", sid, "", nil); resp.StatusCode != 403 {
		t.Fatalf("after failed changes: %d, want 403", resp.StatusCode)
	}
	other := e.login(t) // a second session, must be dropped too
	resp, body := e.changePass(t, sid, e.pass, testNewPass)
	c := cookieOf(resp)
	if resp.StatusCode != 200 || c == nil || !strings.Contains(body, `"must_change":false`) {
		t.Fatalf("change: %d %s", resp.StatusCode, body)
	}
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode {
		t.Errorf("new cookie flags: %+v", c)
	}
	for _, old := range []string{sid, other} {
		if resp, _ := e.do(t, "GET", "/admin/api/devices", old, "", nil); resp.StatusCode != 401 {
			t.Errorf("old session: %d, want 401", resp.StatusCode)
		}
	}
	if resp, _ := e.do(t, "GET", "/admin/api/devices", c.Value, "", nil); resp.StatusCode != 200 {
		t.Fatalf("new session: %d, want 200", resp.StatusCode)
	}
	// Old password is dead; new one logs in without must_change.
	if resp, _, _ := e.rawLogin(t, AdminUser, e.pass); resp.StatusCode != 401 {
		t.Fatalf("old password: %d, want 401", resp.StatusCode)
	}
	resp, body, _ = e.rawLogin(t, AdminUser, testNewPass)
	if resp.StatusCode != 200 || !strings.Contains(body, `"must_change":false`) {
		t.Fatalf("login new: %d %s", resp.StatusCode, body)
	}
}

func TestAdminChangePasswordRateLimit(t *testing.T) {
	e := newAdminEnv(t)
	sid := e.login(t)
	for i := 0; i < loginTries; i++ {
		e.changePass(t, sid, "wrong", testNewPass)
	}
	if resp, _ := e.changePass(t, sid, e.pass, testNewPass); resp.StatusCode != 429 {
		t.Fatalf("6th check: %d, want 429", resp.StatusCode)
	}
}

func TestAdminSessionExpiry(t *testing.T) {
	e := newAdminEnv(t)
	get := func(sid string) int {
		resp, _ := e.do(t, "GET", "/admin/api/devices", sid, "", nil)
		return resp.StatusCode
	}

	// Idle timeout.
	sid := e.ready(t)
	e.advance(sessionIdle - time.Minute)
	if get(sid) != 200 {
		t.Fatal("session expired too early")
	}
	e.advance(sessionIdle - time.Minute) // activity above reset the idle timer
	if get(sid) != 200 {
		t.Fatal("activity did not extend the session")
	}
	e.advance(sessionIdle + time.Second)
	if get(sid) != 401 {
		t.Fatal("idle session still valid")
	}

	// Absolute timeout, even with steady activity.
	e.pass = testNewPass
	_, _, sid = e.rawLogin(t, AdminUser, testNewPass)
	for i := 0; i < 12; i++ {
		e.advance(time.Hour)
		if i < 11 && get(sid) != 200 {
			t.Fatalf("hour %d: session gone", i+1)
		}
	}
	if get(sid) != 401 {
		t.Fatal("session lived past the absolute limit")
	}
}

func TestAdminCSRF(t *testing.T) {
	e := newAdminEnv(t)
	sid := e.ready(t)
	body := `{"user":"alice","device":"laptop"}`
	bad := map[string]map[string]string{
		"no headers":   {},
		"no xrw":       {"Origin": e.ts.URL, "Content-Type": "application/json"},
		"no origin":    {"X-Requested-With": "ibis-admin", "Content-Type": "application/json"},
		"wrong origin": {"Origin": "https://evil.example.com", "X-Requested-With": "ibis-admin", "Content-Type": "application/json"},
		"wrong xrw":    {"Origin": e.ts.URL, "X-Requested-With": "x", "Content-Type": "application/json"},
		"form type":    {"Origin": e.ts.URL, "X-Requested-With": "ibis-admin", "Content-Type": "text/plain"},
	}
	for name, h := range bad {
		resp, _ := e.do(t, "POST", "/admin/api/pair", sid, body, h)
		if resp.StatusCode != 403 {
			t.Errorf("%s: status %d, want 403", name, resp.StatusCode)
		}
	}
	// Mutating endpoints are POST only.
	if resp, _ := e.do(t, "GET", "/admin/api/pair", sid, "", nil); resp.StatusCode != 405 {
		t.Errorf("GET pair: %d, want 405", resp.StatusCode)
	}
	if resp, _ := e.do(t, "PUT", "/admin/api/revoke", sid, body, e.csrf()); resp.StatusCode != 405 {
		t.Errorf("PUT revoke: %d, want 405", resp.StatusCode)
	}
	// Nothing was paired.
	if devs, _ := e.store.Devices(); len(devs) != 0 {
		t.Error("device created by rejected requests")
	}
}

func TestAdminHeaders(t *testing.T) {
	e := newAdminEnv(t)
	sid := e.ready(t)
	for _, p := range []string{"/admin/", "/admin/api/devices"} {
		resp, _ := e.do(t, "GET", p, sid, "", nil)
		h := resp.Header
		if h.Get("Content-Security-Policy") != adminCSP || !strings.Contains(adminCSP, "script-src 'self'") ||
			!strings.Contains(adminCSP, "frame-ancestors 'none'") {
			t.Errorf("%s: CSP %q", p, h.Get("Content-Security-Policy"))
		}
		if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("%s: missing nosniff/referrer headers", p)
		}
	}
	resp, _ := e.do(t, "GET", "/admin/api/devices", sid, "", nil)
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Error("API without no-store")
	}
	// Rejected responses carry the headers too.
	resp, _ = e.do(t, "GET", "/admin/api/devices", "", "", nil)
	if resp.Header.Get("Content-Security-Policy") == "" {
		t.Error("401 without CSP")
	}
}

func TestAdminValidationAndBodyLimit(t *testing.T) {
	e := newAdminEnv(t)
	sid := e.ready(t)
	for _, b := range []string{
		`{"user":"Alice","device":"laptop"}`, `{"user":"a/b","device":"x"}`, `{"user":"alice","device":""}`,
		`{"user":"alice","device":"x","extra":1}`, `not json`,
	} {
		resp, _ := e.do(t, "POST", "/admin/api/pair", sid, b, e.csrf())
		if resp.StatusCode != 400 {
			t.Errorf("%q: status %d, want 400", b, resp.StatusCode)
		}
	}
	big := `{"user":"alice","device":"` + strings.Repeat("a", 10<<10) + `"}`
	if resp, _ := e.do(t, "POST", "/admin/api/pair", sid, big, e.csrf()); resp.StatusCode != 400 {
		t.Errorf("big body: status %d, want 400", resp.StatusCode)
	}
}

func TestAdminRateLimit(t *testing.T) {
	e := newAdminEnv(t)
	sid := e.ready(t)
	got429 := false
	for i := 0; i < adminRatePerMn+5; i++ {
		resp, _ := e.do(t, "GET", "/admin/api/me", sid, "", nil)
		if resp.StatusCode == 429 {
			got429 = true
		}
	}
	if !got429 {
		t.Fatal("no rate limit")
	}
}

func TestAdminPairListRevokeAudit(t *testing.T) {
	e := newAdminEnv(t)
	sid := e.ready(t)
	resp, body := e.do(t, "POST", "/admin/api/pair", sid, `{"user":"alice","device":"laptop"}`, e.csrf())
	if resp.StatusCode != 200 {
		t.Fatalf("pair: %d %s", resp.StatusCode, body)
	}
	var pr struct{ Code string }
	_ = json.Unmarshal([]byte(body), &pr)
	if len(pr.Code) != 6 {
		t.Fatalf("code %q", pr.Code)
	}
	paired, err := e.store.RedeemPair(pr.Code)
	if err != nil || paired.User != "alice" {
		t.Fatalf("redeem: %+v %v", paired, err)
	}

	_, body = e.do(t, "GET", "/admin/api/devices", sid, "", nil)
	if !strings.Contains(body, `"user":"alice"`) || !strings.Contains(body, `"device":"laptop"`) {
		t.Fatalf("devices: %s", body)
	}
	if strings.Contains(body, "hash") || strings.Contains(body, paired.Token) || strings.Contains(body, paired.MiraToken) {
		t.Fatalf("devices leak secrets: %s", body)
	}

	resp, body = e.do(t, "POST", "/admin/api/revoke", sid, `{"user":"alice","device":"laptop"}`, e.csrf())
	if resp.StatusCode != 200 {
		t.Fatalf("revoke: %d %s", resp.StatusCode, body)
	}
	if devs, _ := e.store.Devices(); len(devs) != 0 {
		t.Fatalf("device still stored: %+v", devs)
	}
	if resp, _ := e.do(t, "POST", "/admin/api/revoke", sid, `{"user":"alice","device":"laptop"}`, e.csrf()); resp.StatusCode != 404 {
		t.Fatalf("second revoke: %d, want 404", resp.StatusCode)
	}

	_, body = e.do(t, "GET", "/admin/api/audit", sid, "", nil)
	var entries []AuditEntry
	if err := json.Unmarshal([]byte(body), &entries); err != nil || len(entries) != 4 {
		t.Fatalf("audit: %v %s", err, body)
	}
	// Newest first: revoke, pair, password_change, login.
	if entries[0].Action != "revoke" || entries[1].Action != "pair" || entries[0].Who != AdminUser {
		t.Fatalf("audit entries: %+v", entries)
	}
	raw, _ := os.ReadFile(e.audit)
	for _, secret := range []string{pr.Code, e.pass, testNewPass} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("secret %q in audit log", secret)
		}
	}
}

// pairViaStore creates and redeems a code, returning the tokens.
func pairViaStore(t *testing.T, s *PairStore, user, device string) Paired {
	t.Helper()
	code, err := s.NewCodeFor(user, device)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.RedeemPair(code)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAdminRevokeDisconnectsConnectorImmediately(t *testing.T) {
	e := newAdminEnv(t)
	sid := e.ready(t)
	p := pairViaStore(t, e.store, "alice", "laptop")
	c := dialConnector(t, e.ts, p.Token, whoReply("alice"))
	waitFor(t, func() bool { return e.srv.DeviceOnline("alice/laptop") })

	resp, body := e.do(t, "POST", "/admin/api/revoke", sid, `{"user":"alice","device":"laptop"}`, e.csrf())
	if resp.StatusCode != 200 {
		t.Fatalf("revoke: %d %s", resp.StatusCode, body)
	}
	// No Sweep call: the socket must close right away.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, _, err := c.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("connector still open after revoke (err=%v)", err)
	}
	waitFor(t, func() bool { return !e.srv.DeviceOnline("alice/laptop") })
}

func TestRepairDisconnectsOldConnectorImmediately(t *testing.T) {
	e := newAdminEnv(t)
	old := pairViaStore(t, e.store, "alice", "laptop")
	c := dialConnector(t, e.ts, old.Token, whoReply("old"))
	waitFor(t, func() bool { return e.srv.DeviceOnline("alice/laptop") })

	// Re-pair through the public /pair endpoint (the server process).
	code, err := e.store.NewCodeFor("alice", "laptop")
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("POST", e.ts.URL+"/pair", strings.NewReader(`{"code":"`+code+`"}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("pair: %v %v", err, resp)
	}
	resp.Body.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, _, err := c.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("old connector still open after re-pair (err=%v)", err)
	}
	// The old tokens no longer work.
	if _, ok := e.store.LookupDeviceToken(old.Token); ok {
		t.Fatal("old device token still valid")
	}
}

func TestNoInnerHTMLInWeb(t *testing.T) {
	for _, f := range []string{"web/index.html", "web/app.js", "web/style.css"} {
		b, err := webFS.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := strings.ToLower(string(b))
		for _, bad := range []string{"innerhtml", "outerhtml", "insertadjacenthtml", "document.write", "eval(", "http://", "https://"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s contains %q", f, bad)
			}
		}
	}
	b, _ := webFS.ReadFile("web/index.html")
	if strings.Contains(string(b), " style=") || strings.Contains(string(b), " onclick=") {
		t.Error("inline style or handler in index.html")
	}
}
