package relay

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
	code, err := p.NewCode()
	if err != nil || len(code) != 6 {
		t.Fatalf("code=%q err=%v", code, err)
	}
	tok, err := p.Redeem(code)
	if err != nil || tok == "" {
		t.Fatalf("redeem: %q %v", tok, err)
	}
	if !p.Verify(tok) {
		t.Fatal("token should verify")
	}
	if p.Verify("nope") || p.Verify("") {
		t.Fatal("wrong token must not verify")
	}
	// The raw token must not be on disk.
	b, _ := os.ReadFile(p.path)
	if strings.Contains(string(b), tok) {
		t.Fatal("raw token stored on disk")
	}
}

func TestPairReusedCode(t *testing.T) {
	p, _ := newTestStore(t)
	code, _ := p.NewCode()
	if _, err := p.Redeem(code); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Redeem(code); err != ErrInvalidCode {
		t.Fatalf("want ErrInvalidCode, got %v", err)
	}
}

func TestPairExpiredCode(t *testing.T) {
	p, now := newTestStore(t)
	code, _ := p.NewCode()
	*now = now.Add(CodeTTL + time.Second)
	if _, err := p.Redeem(code); err != ErrInvalidCode {
		t.Fatalf("want ErrInvalidCode, got %v", err)
	}
}

func TestPairWrongCode(t *testing.T) {
	p, _ := newTestStore(t)
	code, _ := p.NewCode()
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	if _, err := p.Redeem(wrong); err != ErrInvalidCode {
		t.Fatalf("want ErrInvalidCode, got %v", err)
	}
}

func TestPairRateLimit(t *testing.T) {
	p, now := newTestStore(t)
	code, _ := p.NewCode()
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	for i := 0; i < MaxWrongPerMinute; i++ {
		if _, err := p.Redeem(wrong); err != ErrInvalidCode {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	// Even the right code is blocked now.
	if _, err := p.Redeem(code); err != ErrRateLimited {
		t.Fatalf("want ErrRateLimited, got %v", err)
	}
	// After a minute the limit resets.
	*now = now.Add(61 * time.Second)
	if _, err := p.Redeem(code); err != nil {
		t.Fatalf("after window: %v", err)
	}
}

func TestRevoke(t *testing.T) {
	p, _ := newTestStore(t)
	code, _ := p.NewCode()
	tok, _ := p.Redeem(code)
	if err := p.Revoke(); err != nil {
		t.Fatal(err)
	}
	if p.Verify(tok) {
		t.Fatal("token should be revoked")
	}
}

func TestPairHTTP(t *testing.T) {
	p, _ := newTestStore(t)
	code, _ := p.NewCode()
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
