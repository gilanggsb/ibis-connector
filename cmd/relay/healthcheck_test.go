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
