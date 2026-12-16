package relay

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func newTestStore(t *testing.T) (*PairStore, *time.Time) {
	t.Helper()
	p := NewPairStore(filepath.Join(t.TempDir(), "tokens.json"))
	now := time.Unix(1_700_000_000, 0)
	p.now = func() time.Time { return now }
	return p, &now
}

func TestPairValidCode(t *testing.T) {
	p, _ := newTestStore(t)
	code, err := p.NewCodeFor("alice", "laptop")
	if err != nil || len(code) != 6 {
		t.Fatalf("code=%q err=%v", code, err)
	}
	r, err := p.RedeemPair(code)
	if err != nil || r.Token == "" || r.MiraToken == "" {
		t.Fatalf("redeem: %+v %v", r, err)
	}
	if k, ok := p.LookupDeviceToken(r.Token); !ok || k != "alice/laptop" {
		t.Fatal("device token should resolve")
	}
	if _, ok := p.LookupDeviceToken("nope"); ok {
		t.Fatal("wrong token must not resolve")
	}
	if _, ok := p.LookupDeviceToken(""); ok {
		t.Fatal("empty token must not resolve")
	}
	// The raw tokens must not be on disk.
	b, _ := os.ReadFile(p.path)
	if strings.Contains(string(b), r.Token) || strings.Contains(string(b), r.MiraToken) {
		t.Fatal("raw token stored on disk")
	}
}

func TestPairReusedCode(t *testing.T) {
	p, _ := newTestStore(t)
	code, _ := p.NewCodeFor("alice", "laptop")
	if _, err := p.RedeemPair(code); err != nil {
		t.Fatal(err)
	}
	if _, err := p.RedeemPair(code); err != ErrInvalidCode {
		t.Fatalf("want ErrInvalidCode, got %v", err)
	}
}

func TestPairExpiredCode(t *testing.T) {
	p, now := newTestStore(t)
	code, _ := p.NewCodeFor("alice", "laptop")
	*now = now.Add(CodeTTL + time.Second)
	if _, err := p.RedeemPair(code); err != ErrInvalidCode {
		t.Fatalf("want ErrInvalidCode, got %v", err)
	}
}

func TestPairWrongCode(t *testing.T) {
	p, _ := newTestStore(t)
	code, _ := p.NewCodeFor("alice", "laptop")
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	if _, err := p.RedeemPair(wrong); err != ErrInvalidCode {
		t.Fatalf("want ErrInvalidCode, got %v", err)
	}
}

func TestPairRateLimit(t *testing.T) {
	p, now := newTestStore(t)
	code, _ := p.NewCodeFor("alice", "laptop")
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	for i := 0; i < MaxWrongPerMinute; i++ {
		if _, err := p.RedeemPair(wrong); err != ErrInvalidCode {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	// Even the right code is blocked now.
	if _, err := p.RedeemPair(code); err != ErrRateLimited {
		t.Fatalf("want ErrRateLimited, got %v", err)
	}
	// After a minute the limit resets.
	*now = now.Add(61 * time.Second)
	if _, err := p.RedeemPair(code); err != nil {
		t.Fatalf("after window: %v", err)
	}
}

func TestPairHTTP(t *testing.T) {
	p, _ := newTestStore(t)
	code, _ := p.NewCodeFor("alice", "laptop")
	h := p.PairHandler()

	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/pair", strings.NewReader(body)))
		return rec
	}
	if rec := post(`{"code":"` + code + `"}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"token"`) {
		t.Fatalf("valid: %d %s", rec.Code, rec.Body)
	}
	if rec := post(`{"code":"` + code + `"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("reused: %d", rec.Code)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/pair", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", rec.Code)
	}
}

func TestValidName(t *testing.T) {
	for _, ok := range []string{"a", "alice", "a_b-c", "0x", strings.Repeat("a", 32)} {
		if !ValidName(ok) {
			t.Errorf("%q should be valid", ok)
		}
	}
	for _, bad := range []string{"", "-a", "_a", "A", "a b", "a/b", "a.b", strings.Repeat("a", 33)} {
		if ValidName(bad) {
			t.Errorf("%q should be invalid", bad)
		}
	}
	p, _ := newTestStore(t)
	if _, err := p.NewCodeFor("Bad/Name", "x"); err != ErrBadName {
		t.Fatalf("want ErrBadName, got %v", err)
	}
}

func TestPerDevicePairAndRevoke(t *testing.T) {
	p, _ := newTestStore(t)
	pair := func(u, d string) Paired {
		t.Helper()
		code, err := p.NewCodeFor(u, d)
		if err != nil {
			t.Fatal(err)
		}
		r, err := p.RedeemPair(code)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	a1 := pair("alice", "laptop")
	a2 := pair("alice", "desk")
	b1 := pair("bob", "laptop")
	if a1.Token == "" || a1.MiraToken == "" || a1.User != "alice" || a1.Device != "laptop" || a1.Token == a1.MiraToken {
		t.Fatalf("bad result %+v", a1)
	}
	if k, ok := p.LookupDeviceToken(a1.Token); !ok || k != "alice/laptop" {
		t.Fatalf("device lookup %q %v", k, ok)
	}
	if k, ok := p.LookupMiraToken(b1.MiraToken); !ok || k != "bob/laptop" {
		t.Fatalf("mira lookup %q %v", k, ok)
	}
	if _, ok := p.LookupMiraToken(a1.Token); ok {
		t.Fatal("device token must not be a MIRA token")
	}
	raw, _ := os.ReadFile(p.path)
	for _, tok := range []string{a1.Token, a1.MiraToken, b1.Token, b1.MiraToken} {
		if strings.Contains(string(raw), tok) {
			t.Fatal("raw token on disk")
		}
	}
	// Re-pair replaces the old tokens of the same device.
	a1b := pair("alice", "laptop")
	if _, ok := p.LookupDeviceToken(a1.Token); ok {
		t.Fatal("old token should be gone after re-pair")
	}
	if devs, _ := p.Devices(); len(devs) != 3 {
		t.Fatalf("want 3 devices, got %d", len(devs))
	}
	// Revoke one device.
	if n, err := p.RevokeDevices("alice", "laptop"); err != nil || n != 1 {
		t.Fatalf("revoke device: %d %v", n, err)
	}
	if _, ok := p.LookupMiraToken(a1b.MiraToken); ok {
		t.Fatal("revoked device still resolves")
	}
	if _, ok := p.LookupMiraToken(a2.MiraToken); !ok {
		t.Fatal("other device of same user must survive")
	}
	// Revoke whole user.
	if n, _ := p.RevokeDevices("alice", ""); n != 1 {
		t.Fatalf("revoke user: %d", n)
	}
	if _, ok := p.LookupMiraToken(b1.MiraToken); !ok {
		t.Fatal("other user must survive")
	}
	known, _ := p.KnownDevices()
	if len(known) != 1 || !known["bob/laptop"] {
		t.Fatalf("known %v", known)
	}
}

func TestLegacyStoreEntriesIgnored(t *testing.T) {
	p, _ := newTestStore(t)
	// A store file written by the old (single-token) version, with a legacy
	// device token and a pending legacy code (no user).
	old := `{"tokens":["` + hashHex("legacy-tok") + `"],"codes":[{"hash":"` + hashHex("123456") +
		`","expires":"2099-01-01T00:00:00Z"}]}`
	if err := os.WriteFile(p.path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	// The store loads, the legacy token resolves nowhere, the legacy code is dead.
	if _, ok := p.LookupDeviceToken("legacy-tok"); ok {
		t.Fatal("legacy token must not resolve as a device token")
	}
	if _, ok := p.LookupMiraToken("legacy-tok"); ok {
		t.Fatal("legacy token must not resolve as a MIRA token")
	}
	if _, err := p.RedeemPair("123456"); err != ErrInvalidCode {
		t.Fatalf("legacy code must not redeem, got %v", err)
	}
	// Per-device pairing still works and the next save drops the legacy entries.
	code, _ := p.NewCodeFor("alice", "laptop")
	if _, err := p.RedeemPair(code); err != nil {
		t.Fatal(err)
	}
	if known, _ := p.KnownDevices(); !known["alice/laptop"] {
		t.Fatal("per-device pairing must work")
	}
	raw, _ := os.ReadFile(p.path)
	if strings.Contains(string(raw), hashHex("legacy-tok")) {
		t.Fatal("legacy token hash should be gone after a save")
	}
}

func TestPresence(t *testing.T) {
	p, now := newTestStore(t)
	code, _ := p.NewCodeFor("alice", "laptop")
	if _, err := p.RedeemPair(code); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Hour)
	if err := p.SetPresence("alice/laptop", true); err != nil {
		t.Fatal(err)
	}
	d, _ := p.Devices()
	if !d[0].Online || !d[0].LastSeen.Equal(*now) {
		t.Fatalf("%+v", d[0])
	}
	*now = now.Add(time.Minute)
	_ = p.SetPresence("alice/laptop", false)
	_ = p.SetPresence("gone/dev", false) // unknown device is ignored
	d, _ = p.Devices()
	if d[0].Online || !d[0].LastSeen.Equal(*now) {
		t.Fatalf("%+v", d[0])
	}
	_ = p.SetPresence("alice/laptop", true)
	_ = p.ResetPresence()
	if d, _ = p.Devices(); d[0].Online {
		t.Fatal("ResetPresence must clear online")
	}
}

func TestConcurrentWritersKeepAllEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	// Two stores on one file stand in for the CLI and the server.
	a, b := NewPairStore(path), NewPairStore(path)
	var wg sync.WaitGroup
	const n = 20
	codes := make(chan string, 2*n)
	for _, s := range []*PairStore{a, b} {
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(s *PairStore) {
				defer wg.Done()
				c, err := s.NewCodeFor("alice", "laptop")
				if err != nil {
					t.Error(err)
					return
				}
				codes <- c
			}(s)
		}
	}
	wg.Wait()
	close(codes)
	f, err := a.load()
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Codes) != 2*n {
		t.Fatalf("lost writes: want %d codes, got %d", 2*n, len(f.Codes))
	}
}

func TestPairHTTPPerDevice(t *testing.T) {
	p, _ := newTestStore(t)
	code, _ := p.NewCodeFor("alice", "laptop")
	rec := httptest.NewRecorder()
	p.PairHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/pair", strings.NewReader(`{"code":"`+code+`"}`)))
	var got Paired
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != 200 {
		t.Fatalf("%d %s %v", rec.Code, rec.Body, err)
	}
	if got.Token == "" || got.MiraToken == "" || got.User != "alice" || got.Device != "laptop" {
		t.Fatalf("%+v", got)
	}
}
