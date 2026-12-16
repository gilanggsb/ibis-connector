package main

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"
)

// healthcheck sends one GET to the local listen address. Any answer below 500
// means the server is up (the relay has no dedicated health route).
func healthcheck(listen string) error {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + net.JoinHostPort(host, port) + "/")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 500 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

// checkAuthToken rejects weak legacy tokens. Empty is allowed (legacy mode off).
func checkAuthToken(tok string) error {
	if tok == "" {
		return nil
	}
	if tok == "CHANGE_ME" {
		return errors.New("RELAY_AUTH_TOKEN is still the CHANGE_ME placeholder")
	}
	if len(tok) < 32 {
		return fmt.Errorf("RELAY_AUTH_TOKEN is too short (%d chars, need at least 32)", len(tok))
	}
	return nil
}
