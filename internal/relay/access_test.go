package relay

import (
	"crypto/rsa"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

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
