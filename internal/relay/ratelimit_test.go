package relay

import (
	"testing"
	"time"
)

func TestWindowAllowsThenBlocks(t *testing.T) {
	w := newWindow(3, time.Minute)
	now := time.Now()
	for i := 0; i < 3; i++ {
		if !w.allow("a", now) {
			t.Fatalf("event %d must be allowed", i)
		}
	}
	// Exactly at the limit: blocked.
	if w.allow("a", now) || !w.blocked("a", now) {
		t.Fatal("event at the limit must be blocked")
	}
	if !w.allow("b", now) {
		t.Fatal("other key must not be affected")
	}
	if w.allow("a", now.Add(59*time.Second)) {
		t.Fatal("still inside the window: blocked")
	}
	if !w.allow("a", now.Add(time.Minute)) {
		t.Fatal("after the window: allowed again")
	}
}
