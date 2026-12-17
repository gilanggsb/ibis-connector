package connector

import (
	"context"
	"testing"
	"time"
)

func newPingBridge(t *testing.T, base string) (*Bridge, func()) {
	t.Helper()
	b, err := NewBridge(Config{RelayURL: base, DeviceToken: deviceToken}, fakeChild())
	if err != nil {
		t.Fatal(err)
	}
	b.MinBackoff, b.MaxBackoff = 20*time.Millisecond, 100*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = b.Run(ctx) }()
	return b, func() { cancel(); <-done }
}

func TestPingOKAndMiraStillWorks(t *testing.T) {
	store := newTestStore(t)
	srv := newRelayServer(store)
	ts, base := startRelay(t, srv, "")
	defer ts.Close()
	b, stop := newPingBridge(t, base)
	defer stop()
	waitFor(t, "device online", deviceOnline(srv))

	res := b.Ping(context.Background())
	if !res.RelayOK || !res.IbisOK {
		t.Fatalf("ping failed: %+v", res)
	}
	// MIRA traffic still works after a ping.
	rpc(t, base, 1, "tools/list")
}

func TestPingRelayDownNoHang(t *testing.T) {
	store := newTestStore(t)
	srv := newRelayServer(store)
	ts, base := startRelay(t, srv, "")
	b, stop := newPingBridge(t, base)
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
