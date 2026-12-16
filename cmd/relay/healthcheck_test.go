package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHealthcheck(t *testing.T) {
	code := 404
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }))
	defer ts.Close()
	addr := strings.TrimPrefix(ts.URL, "http://")
	if err := healthcheck(addr); err != nil {
		t.Fatalf("404 should be healthy: %v", err)
	}
	code = 500
	if err := healthcheck(addr); err == nil {
		t.Fatal("500 should be unhealthy")
	}
	ts.Close()
	if err := healthcheck(addr); err == nil {
		t.Fatal("closed server should be unhealthy")
	}
}

func TestCheckAuthToken(t *testing.T) {
	if checkAuthToken("") != nil {
		t.Error("empty should be allowed")
	}
	if checkAuthToken("short") == nil {
		t.Error("short should be rejected")
	}
	if checkAuthToken("CHANGE_ME") == nil {
		t.Error("CHANGE_ME should be rejected")
	}
	if checkAuthToken(strings.Repeat("a", 31)) == nil {
		t.Error("31 chars should be rejected")
	}
	if checkAuthToken(strings.Repeat("a", 32)) != nil {
		t.Error("32 chars should be accepted")
	}
}
