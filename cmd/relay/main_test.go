package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestMain lets the test binary act as the relay CLI when RELAY_TEST_CLI=1.
func TestMain(m *testing.M) {
	if os.Getenv("RELAY_TEST_CLI") == "1" {
		os.Args = append([]string{"relay"}, os.Args[1:]...)
		main()
		return
	}
	os.Exit(m.Run())
}

func runCLI(t *testing.T, args ...string) error {
	t.Helper()
	store := filepath.Join(t.TempDir(), "store.json")
	cmd := exec.Command(os.Args[0], append(args, "--store", store)...)
	cmd.Env = append(os.Environ(), "RELAY_TEST_CLI=1")
	return cmd.Run()
}

func TestCLIRequiresUser(t *testing.T) {
	for _, args := range [][]string{
		{"revoke"},
		{"revoke", "--device", "laptop"},
		{"pair"},
		{"pair", "--user", "alice"},
		{"pair", "--device", "laptop"},
	} {
		if err := runCLI(t, args...); err == nil {
			t.Errorf("relay %v: want non-zero exit", args)
		}
	}
	if err := runCLI(t, "pair", "--user", "alice", "--device", "laptop"); err != nil {
		t.Errorf("pair with --user and --device: %v", err)
	}
}
