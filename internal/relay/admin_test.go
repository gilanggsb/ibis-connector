package relay

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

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

type adminEnv struct {
	key   *rsa.PrivateKey
	store *PairStore
	srv   *Server
	admin *Admin
	ts    *httptest.Server
	audit string
}

func newAdminEnv(t *testing.T, emails ...string) *adminEnv {
	t.Helper()
	e := &adminEnv{key: genKey(t)}
	e.store = NewPairStore(t.TempDir() + "/store.json")
	e.audit = t.TempDir() + "/audit.jsonl"
	v := NewAccessVerifier(testTeam, testAud)
	v.SetKeys(map[string]*rsa.PublicKey{"k1": &e.key.PublicKey})
	e.admin = NewAdmin(e.store, v, emails, e.audit)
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

func (e *adminEnv) jwt(t *testing.T) string { return signJWT(t, e.key, "k1", "RS256", nil) }

// do sends a request. mutating requests get valid CSRF headers unless nocsrf.
func (e *adminEnv) do(t *testing.T, method, path, jwt, body string, hdr map[string]string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, e.ts.URL+path, strings.NewReader(body))
	if jwt != "" {
		req.Header.Set("Cf-Access-Jwt-Assertion", jwt)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return resp, sb.String()
}

func (e *adminEnv) csrf() map[string]string {
	return map[string]string{
		"Origin": e.ts.URL, "X-Requested-With": "ibis-admin", "Content-Type": "application/json",
	}
}

func TestAdminOffWithoutConfig(t *testing.T) {
	_, ts := newTestServer(t, time.Second)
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

func TestAdminRejectsBadJWT(t *testing.T) {
	e := newAdminEnv(t)
	other := genKey(t)
	now := time.Now()
	cases := map[string]string{
		"none":        "",
		"garbage":     "abc.def.ghi",
		"expired":     signJWT(t, e.key, "k1", "RS256", map[string]any{"exp": now.Add(-time.Hour).Unix()}),
		"no exp":      signJWT(t, e.key, "k1", "RS256", map[string]any{"exp": nil}),
		"wrong aud":   signJWT(t, e.key, "k1", "RS256", map[string]any{"aud": []string{"other"}}),
		"wrong iss":   signJWT(t, e.key, "k1", "RS256", map[string]any{"iss": "https://evil.example.com"}),
		"nbf future":  signJWT(t, e.key, "k1", "RS256", map[string]any{"nbf": now.Add(time.Hour).Unix()}),
		"bad sig":     signJWT(t, other, "k1", "RS256", nil),
		"unknown kid": signJWT(t, e.key, "zz", "RS256", nil),
		"alg none":    signJWT(t, e.key, "k1", "none", nil),
		"alg HS256":   signJWT(t, e.key, "k1", "HS256", nil),
		"no email":    signJWT(t, e.key, "k1", "RS256", map[string]any{"email": nil}),
	}
	for name, tok := range cases {
		for _, p := range []string{"/admin/", "/admin/api/devices", "/admin/app.js"} {
			resp, _ := e.do(t, "GET", p, tok, "", nil)
			if resp.StatusCode != 403 {
				t.Errorf("%s %s: status %d, want 403", name, p, resp.StatusCode)
			}
		}
	}
	// A valid token works, and aud may be a plain string.
	if resp, _ := e.do(t, "GET", "/admin/api/devices", e.jwt(t), "", nil); resp.StatusCode != 200 {
		t.Fatalf("valid JWT got %d", resp.StatusCode)
	}
	str := signJWT(t, e.key, "k1", "RS256", map[string]any{"aud": testAud})
	if resp, _ := e.do(t, "GET", "/admin/api/devices", str, "", nil); resp.StatusCode != 200 {
		t.Fatalf("string aud got %d", resp.StatusCode)
	}
}

func TestAdminEmailAllowlist(t *testing.T) {
	e := newAdminEnv(t, "boss@example.com")
	if resp, _ := e.do(t, "GET", "/admin/api/devices", e.jwt(t), "", nil); resp.StatusCode != 403 {
		t.Fatalf("non-allowlisted email got %d", resp.StatusCode)
	}
	ok := signJWT(t, e.key, "k1", "RS256", map[string]any{"email": "Boss@Example.com"})
	if resp, _ := e.do(t, "GET", "/admin/api/devices", ok, "", nil); resp.StatusCode != 200 {
		t.Fatalf("allowlisted email got %d", resp.StatusCode)
	}
}

func TestAdminCSRF(t *testing.T) {
	e := newAdminEnv(t)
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
		resp, _ := e.do(t, "POST", "/admin/api/pair", e.jwt(t), body, h)
		if resp.StatusCode != 403 {
			t.Errorf("%s: status %d, want 403", name, resp.StatusCode)
		}
	}
	// Mutating endpoints are POST only.
	if resp, _ := e.do(t, "GET", "/admin/api/pair", e.jwt(t), "", nil); resp.StatusCode != 405 {
		t.Errorf("GET pair: %d, want 405", resp.StatusCode)
	}
	if resp, _ := e.do(t, "PUT", "/admin/api/revoke", e.jwt(t), body, e.csrf()); resp.StatusCode != 405 {
		t.Errorf("PUT revoke: %d, want 405", resp.StatusCode)
	}
	// Nothing was created.
	if _, err := os.Stat(e.audit); err == nil {
		t.Error("audit written for rejected requests")
	}
}

func TestAdminHeaders(t *testing.T) {
	e := newAdminEnv(t)
	for _, p := range []string{"/admin/", "/admin/api/devices"} {
		resp, _ := e.do(t, "GET", p, e.jwt(t), "", nil)
		h := resp.Header
		if h.Get("Content-Security-Policy") != adminCSP || !strings.Contains(adminCSP, "script-src 'self'") ||
			!strings.Contains(adminCSP, "frame-ancestors 'none'") {
			t.Errorf("%s: CSP %q", p, h.Get("Content-Security-Policy"))
		}
		if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("%s: missing nosniff/referrer headers", p)
		}
	}
	resp, _ := e.do(t, "GET", "/admin/api/devices", e.jwt(t), "", nil)
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Error("API without no-store")
	}
	// Forbidden responses carry the headers too.
	resp, _ = e.do(t, "GET", "/admin/", "", "", nil)
	if resp.Header.Get("Content-Security-Policy") == "" {
		t.Error("403 without CSP")
	}
}

func TestAdminValidationAndBodyLimit(t *testing.T) {
	e := newAdminEnv(t)
	for _, b := range []string{
		`{"user":"Alice","device":"laptop"}`, `{"user":"a/b","device":"x"}`, `{"user":"alice","device":""}`,
		`{"user":"alice","device":"x","extra":1}`, `not json`,
	} {
		resp, _ := e.do(t, "POST", "/admin/api/pair", e.jwt(t), b, e.csrf())
		if resp.StatusCode != 400 {
			t.Errorf("%q: status %d, want 400", b, resp.StatusCode)
		}
	}
	big := `{"user":"alice","device":"` + strings.Repeat("a", 10<<10) + `"}`
	if resp, _ := e.do(t, "POST", "/admin/api/pair", e.jwt(t), big, e.csrf()); resp.StatusCode != 400 {
		t.Errorf("big body: status %d, want 400", resp.StatusCode)
	}
}

func TestAdminRateLimit(t *testing.T) {
	e := newAdminEnv(t)
	tok := e.jwt(t)
	got429 := false
	for i := 0; i < adminRatePerMn+5; i++ {
		resp, _ := e.do(t, "GET", "/admin/api/me", tok, "", nil)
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
	tok := e.jwt(t)
	resp, body := e.do(t, "POST", "/admin/api/pair", tok, `{"user":"alice","device":"laptop"}`, e.csrf())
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

	_, body = e.do(t, "GET", "/admin/api/devices", tok, "", nil)
	if !strings.Contains(body, `"user":"alice"`) || !strings.Contains(body, `"device":"laptop"`) {
		t.Fatalf("devices: %s", body)
	}
	if strings.Contains(body, "hash") || strings.Contains(body, paired.Token) || strings.Contains(body, paired.MiraToken) {
		t.Fatalf("devices leak secrets: %s", body)
	}

	resp, body = e.do(t, "POST", "/admin/api/revoke", tok, `{"user":"alice","device":"laptop"}`, e.csrf())
	if resp.StatusCode != 200 {
		t.Fatalf("revoke: %d %s", resp.StatusCode, body)
	}
	if devs, _ := e.store.Devices(); len(devs) != 0 {
		t.Fatalf("device still stored: %+v", devs)
	}
	if resp, _ := e.do(t, "POST", "/admin/api/revoke", tok, `{"user":"alice","device":"laptop"}`, e.csrf()); resp.StatusCode != 404 {
		t.Fatalf("second revoke: %d, want 404", resp.StatusCode)
	}

	_, body = e.do(t, "GET", "/admin/api/audit", tok, "", nil)
	var entries []AuditEntry
	if err := json.Unmarshal([]byte(body), &entries); err != nil || len(entries) != 2 {
		t.Fatalf("audit: %v %s", err, body)
	}
	if entries[0].Action != "revoke" || entries[1].Action != "pair" || entries[0].Who != "admin@example.com" {
		t.Fatalf("audit entries: %+v", entries)
	}
	raw, _ := os.ReadFile(e.audit)
	if strings.Contains(string(raw), pr.Code) {
		t.Fatal("pairing code in audit log")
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
	p := pairViaStore(t, e.store, "alice", "laptop")
	c := namedConnector(t, e.ts, p.Token, "alice")
	waitFor(t, func() bool { return e.srv.DeviceOnline("alice/laptop") })

	resp, body := e.do(t, "POST", "/admin/api/revoke", e.jwt(t), `{"user":"alice","device":"laptop"}`, e.csrf())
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
	c := namedConnector(t, e.ts, old.Token, "old")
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

func TestAccessVerifierFetchesAndRotatesKeys(t *testing.T) {
	k1, k2 := genKey(t), genKey(t)
	cur := map[string]*rsa.PublicKey{"k1": &k1.PublicKey}
	fetches := 0
	certs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches++
		var keys []map[string]string
		for kid, pk := range cur {
			keys = append(keys, map[string]string{
				"kid": kid, "kty": "RSA", "alg": "RS256",
				"n": b64(pk.N.Bytes()), "e": b64(big.NewInt(int64(pk.E)).Bytes()),
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys})
	}))
	defer certs.Close()

	clock := time.Now()
	v := NewAccessVerifier(testTeam, testAud)
	v.CertsURL = certs.URL
	v.now = func() time.Time { return clock }

	if _, err := v.Verify(signJWT(t, k1, "k1", "RS256", nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(signJWT(t, k1, "k1", "RS256", nil)); err != nil || fetches != 1 {
		t.Fatalf("keys not cached: err=%v fetches=%d", err, fetches)
	}
	// Rotation: k2 appears; unknown kid triggers a refresh only after minGap.
	cur["k2"] = &k2.PublicKey
	if _, err := v.Verify(signJWT(t, k2, "k2", "RS256", nil)); err == nil {
		t.Fatal("refresh was not rate limited")
	}
	clock = clock.Add(time.Minute)
	if _, err := v.Verify(signJWT(t, k2, "k2", "RS256", nil)); err != nil {
		t.Fatalf("rotated key: %v", err)
	}
	// Cache expiry refetches.
	before := fetches
	clock = clock.Add(2 * time.Hour)
	if _, err := v.Verify(signJWT(t, k1, "k1", "RS256", map[string]any{"exp": clock.Add(time.Hour).Unix()})); err != nil || fetches != before+1 {
		t.Fatalf("ttl refetch: err=%v fetches=%d->%d", err, before, fetches)
	}
}

func TestAccessVerifierBackoffAfterFailure(t *testing.T) {
	k1 := genKey(t)
	var mu sync.Mutex
	fetches := 0
	certs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fetches++
		mu.Unlock()
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer certs.Close()
	clock := time.Now()
	v := NewAccessVerifier(testTeam, testAud)
	v.CertsURL = certs.URL
	v.now = func() time.Time { return clock }

	for i := 0; i < 5; i++ {
		if _, err := v.Verify(signJWT(t, k1, "k1", "RS256", nil)); err == nil {
			t.Fatal("expected failure while certs endpoint is down")
		}
	}
	if fetches != 1 {
		t.Fatalf("fetches during backoff = %d, want 1", fetches)
	}
	clock = clock.Add(31 * time.Second)
	_, _ = v.Verify(signJWT(t, k1, "k1", "RS256", nil))
	if fetches != 2 {
		t.Fatalf("fetches after backoff = %d, want 2", fetches)
	}
}

func TestAccessVerifierUnknownKidRefreshLimit(t *testing.T) {
	k1, k2 := genKey(t), genKey(t)
	var mu sync.Mutex
	fetches := 0
	certs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fetches++
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kid": "k1", "kty": "RSA", "n": b64(k1.N.Bytes()), "e": b64(big.NewInt(int64(k1.E)).Bytes()),
		}}})
	}))
	defer certs.Close()
	clock := time.Now()
	v := NewAccessVerifier(testTeam, testAud)
	v.CertsURL = certs.URL
	v.now = func() time.Time { return clock }
	if _, err := v.Verify(signJWT(t, k1, "k1", "RS256", nil)); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(59 * time.Second)
	for i := 0; i < 5; i++ {
		if _, err := v.Verify(signJWT(t, k2, "zz", "RS256", nil)); err == nil {
			t.Fatal("unknown kid accepted")
		}
	}
	if fetches != 1 {
		t.Fatalf("fetches within 60s = %d, want 1", fetches)
	}
	clock = clock.Add(2 * time.Second)
	_, _ = v.Verify(signJWT(t, k2, "zz", "RS256", nil))
	if fetches != 2 {
		t.Fatalf("fetches after 60s = %d, want 2", fetches)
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
