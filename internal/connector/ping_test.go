package connector

import (
	"context"
	"testing"
	"time"
)

func newPingBridge(t *testing.T, base string) (*Bridge, *CallLog, func()) {
	t.Helper()
	calls, err := NewCallLog(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewBridge(Config{RelayURL: base, DeviceToken: deviceToken}, fakeChild())
	if err != nil {
		t.Fatal(err)
	}
	b.Calls = calls
	b.MinBackoff, b.MaxBackoff = 20*time.Millisecond, 100*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = b.Run(ctx) }()
	return b, calls, func() { cancel(); <-done; calls.Close() }
}

func TestPingOKAndNotRecorded(t *testing.T) {
	store := newTestStore(t)
	srv := newRelayServer(store)
	ts, base := startRelay(t, srv, "")
	defer ts.Close()
	b, calls, stop := newPingBridge(t, base)
	defer stop()
	waitFor(t, "device online", deviceOnline(srv))

	res := b.Ping(context.Background())
	if !res.RelayOK || !res.IbisOK {
		t.Fatalf("ping failed: %+v", res)
	}
	if n := len(calls.Recent(10)); n != 0 {
		t.Fatalf("ping recorded as %d call(s)", n)
	}
	// MIRA traffic still works and is recorded after a ping.
	rpc(t, base, 1, "tools/list")
	if n := len(calls.Recent(10)); n != 1 {
		t.Fatalf("want 1 recorded call, got %d", n)
	}
}

func TestPingRelayDownNoHang(t *testing.T) {
	store := newTestStore(t)
	srv := newRelayServer(store)
	ts, base := startRelay(t, srv, "")
	b, _, stop := newPingBridge(t, base)
	defer stop()
	waitFor(t, "device online", deviceOnline(srv))
	killRelay(ts)
	// Wait until the bridge has torn the session down (it stops the child on
	// disconnect); a ping during teardown races with that Stop.
	waitFor(t, "bridge offline", func() bool {
		b.mu.Lock()
		down := b.conn == nil
		b.mu.Unlock()
		return down && !b.Child.Running()
	})

	start := time.Now()
	res := b.Ping(context.Background())
	if time.Since(start) > 8*time.Second {
		t.Fatalf("ping took %v", time.Since(start))
	}
	if res.RelayOK || res.RelayErr == "" {
		t.Fatalf("relay should fail: %+v", res)
	}
	if !res.IbisOK {
		t.Fatalf("ibis should answer: %+v ibisErr=%q", res.String(), res.IbisErr)
	}
}
