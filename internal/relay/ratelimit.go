package relay

import (
	"sync"
	"time"
)

// window is a per-key sliding-window limiter: at most limit events per span.
type window struct {
	limit int
	span  time.Duration

	mu   sync.Mutex
	hits map[string][]time.Time
}

func newWindow(limit int, span time.Duration) *window {
	return &window{limit: limit, span: span, hits: map[string][]time.Time{}}
}

// recent drops events older than span and returns the rest. Caller holds w.mu.
func (w *window) recent(key string, now time.Time) []time.Time {
	kept := w.hits[key][:0]
	for _, t := range w.hits[key] {
		if now.Sub(t) < w.span {
			kept = append(kept, t)
		}
	}
	return kept
}

// blocked reports whether key is at its limit. It records nothing.
func (w *window) blocked(key string, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	kept := w.recent(key, now)
	w.hits[key] = kept
	return len(kept) >= w.limit
}

// add records one event for key.
func (w *window) add(key string, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.hits[key] = append(w.recent(key, now), now)
}

// allow records one event and reports true, or reports false (recording
// nothing) when key is at its limit.
func (w *window) allow(key string, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	kept := w.recent(key, now)
	if len(kept) >= w.limit {
		w.hits[key] = kept
		return false
	}
	w.hits[key] = append(kept, now)
	return true
}
