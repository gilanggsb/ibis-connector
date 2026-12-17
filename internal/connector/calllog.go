package connector

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Call recorder limits.
const (
	RingSize       = 500
	MaxFieldLen    = 200
	CallMaxWait    = 5 * time.Minute
	LogRotateBytes = 5 << 20
	LogKeepOld     = 2
)

// Call status values.
const (
	CallPending  = "pending"
	CallOK       = "ok"
	CallError    = "error"
	CallTimedOut = "timeout"
)

// CallEntry is one recorded MIRA request. All text fields are sanitized.
type CallEntry struct {
	Time        time.Time `json:"time"`
	ID          string    `json:"id"`
	Method      string    `json:"method"`
	Tool        string    `json:"tool,omitempty"`
	Args        string    `json:"args,omitempty"`
	Status      string    `json:"status"`
	Error       string    `json:"error,omitempty"`
	DurationMS  int64     `json:"duration_ms"`
	ResultBytes int       `json:"result_bytes"`
}

// CallLog records calls in a ring of the last RingSize entries and in a
// rotating JSONL file. A nil *CallLog is valid and records nothing.
type CallLog struct {
	now func() time.Time

	mu      sync.Mutex
	ring    []*CallEntry
	pending map[string]*CallEntry
	file    *rotator
}

// NewCallLog makes a recorder. If dir is not empty, finished calls are also
// appended to dir/calls.jsonl.
func NewCallLog(dir string) (*CallLog, error) {
	c := &CallLog{now: time.Now, pending: map[string]*CallEntry{}}
	if dir != "" {
		r, err := newRotator(filepath.Join(dir, "calls.jsonl"), LogRotateBytes, LogKeepOld)
		if err != nil {
			return nil, err
		}
		c.file = r
	}
	return c, nil
}

// Close closes the log file.
func (c *CallLog) Close() error {
	if c == nil || c.file == nil {
		return nil
	}
	return c.file.Close()
}

// Begin records a request. id is the raw JSON-RPC id, params the raw params.
// Notifications (no id) are not recorded.
func (c *CallLog) Begin(id json.RawMessage, method string, params json.RawMessage) {
	if c == nil || len(id) == 0 || string(id) == "null" {
		return
	}
	e := &CallEntry{
		Time:   c.now(),
		ID:     MaskString(string(id)),
		Method: MaskString(method),
		Status: CallPending,
	}
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if len(params) > 0 && json.Unmarshal(params, &p) == nil {
		if method == "tools/call" {
			e.Tool = MaskString(p.Name)
			e.Args = SanitizeJSON(p.Arguments)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked()
	key := string(id)
	if old, ok := c.pending[key]; ok { // id reused: close the old one
		c.finishLocked(key, old, CallError, "superseded", 0)
	}
	c.pending[key] = e
	c.ring = append(c.ring, e)
	if len(c.ring) > RingSize {
		drop := c.ring[0]
		c.ring = append([]*CallEntry(nil), c.ring[1:]...)
		for k, v := range c.pending {
			if v == drop {
				delete(c.pending, k)
			}
		}
	}
}

// End records the reply for a request. payload is the raw JSON-RPC response
// line from the child. Lines with no matching id (notifications) are ignored.
func (c *CallLog) End(payload []byte) {
	if c == nil {
		return
	}
	var head struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(payload, &head) != nil || len(head.ID) == 0 || head.Method != "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.pending[string(head.ID)]
	if !ok {
		return
	}
	if head.Error != nil {
		c.finishLocked(string(head.ID), e, CallError, head.Error.Message, len(payload))
		return
	}
	c.finishLocked(string(head.ID), e, CallOK, "", len(payload))
}

// Fail records a local error reply (the child could not be reached).
func (c *CallLog) Fail(id json.RawMessage, msg string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.pending[string(id)]; ok {
		c.finishLocked(string(id), e, CallError, msg, 0)
	}
}

// Recent returns up to n newest entries, newest first. n <= 0 means all.
func (c *CallLog) Recent(n int) []CallEntry {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked()
	if n <= 0 || n > len(c.ring) {
		n = len(c.ring)
	}
	out := make([]CallEntry, 0, n)
	for i := len(c.ring) - 1; i >= 0 && len(out) < n; i-- {
		e := *c.ring[i]
		if e.Status == CallPending {
			e.DurationMS = c.now().Sub(e.Time).Milliseconds()
		}
		out = append(out, e)
	}
	return out
}

// sweepLocked marks calls with no reply after CallMaxWait.
func (c *CallLog) sweepLocked() {
	now := c.now()
	for k, e := range c.pending {
		if now.Sub(e.Time) >= CallMaxWait {
			c.finishLocked(k, e, CallTimedOut, "no reply", 0)
		}
	}
}

func (c *CallLog) finishLocked(key string, e *CallEntry, status, errMsg string, size int) {
	delete(c.pending, key)
	e.Status = status
	e.Error = cut(MaskString(errMsg))
	e.ResultBytes = size
	e.DurationMS = c.now().Sub(e.Time).Milliseconds()
	if c.file != nil {
		if b, err := json.Marshal(e); err == nil {
			_, _ = c.file.Write(append(b, '\n'))
		}
	}
}

var defaultCalls *CallLog

// SetDefaultCalls sets the recorder that NewBridge gives to new bridges.
func SetDefaultCalls(c *CallLog) { defaultCalls = c }

// DefaultCalls returns the shared recorder (may be nil).
func DefaultCalls() *CallLog { return defaultCalls }

// LogDir is <UserConfigDir>/ibis-connector/logs.
func LogDir() (string, error) {
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "ibis-connector", "logs"), nil
}

// SetupLogging sends the std log to stderr and to dir/connector.log, and
// installs a shared call recorder writing dir/calls.jsonl. The returned
// function closes both files.
func SetupLogging(dir string) (*CallLog, func(), error) {
	rot, err := newRotator(filepath.Join(dir, "connector.log"), LogRotateBytes, LogKeepOld)
	if err != nil {
		return nil, nil, err
	}
	calls, err := NewCallLog(dir)
	if err != nil {
		_ = rot.Close()
		return nil, nil, err
	}
	log.SetOutput(io.MultiWriter(os.Stderr, &maskWriter{w: rot}))
	SetDefaultCalls(calls)
	return calls, func() { _ = calls.Close(); _ = rot.Close() }, nil
}

// maskWriter masks secret-looking strings in each log write.
type maskWriter struct{ w io.Writer }

func (m *maskWriter) Write(p []byte) (int, error) {
	if _, err := m.w.Write([]byte(maskNoCut(string(p)))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// rotator is an append-only file that rotates at max bytes, keeping `keep`
// old files (name.1, name.2, ...). Files are mode 0600.
type rotator struct {
	path string
	max  int64
	keep int
	mu   sync.Mutex
	f    *os.File
	size int64
}

func newRotator(path string, max int64, keep int) (*rotator, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	r := &rotator{path: path, max: max, keep: keep}
	if err := r.open(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *rotator) open() error {
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_ = f.Chmod(0o600)
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	r.f, r.size = f, st.Size()
	return nil
}

func (r *rotator) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return 0, os.ErrClosed
	}
	if r.size > 0 && r.size+int64(len(p)) > r.max {
		if err := r.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	return n, err
}

func (r *rotator) rotate() error {
	_ = r.f.Close()
	r.f = nil
	for i := r.keep; i >= 1; i-- {
		from := r.path
		if i > 1 {
			from = fmt.Sprintf("%s.%d", r.path, i-1)
		}
		to := fmt.Sprintf("%s.%d", r.path, i)
		if i == r.keep {
			_ = os.Remove(to)
		}
		_ = os.Rename(from, to)
	}
	return r.open()
}

func (r *rotator) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}

// Sanitizer.

var (
	secretKey = regexp.MustCompile(`(?i)token|password|passwd|secret|authorization|api[_-]?key|cookie|session`)
	reBearer  = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+`)
	reJWT     = regexp.MustCompile(`\b[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	reLong    = regexp.MustCompile(`[A-Za-z0-9_-]{24,}`)
)

// MaskString hides secret-looking parts of s: Bearer values, JWTs and long
// high-entropy runs. The result is cut to MaxFieldLen runes.
func MaskString(s string) string {
	s = reBearer.ReplaceAllString(s, "***")
	s = reJWT.ReplaceAllString(s, "***")
	s = reLong.ReplaceAllStringFunc(s, func(m string) string {
		if highEntropy(m) {
			return "***"
		}
		return m
	})
	return cut(s)
}

// highEntropy is true when a run mixes at least two of lower, upper, digit.
func highEntropy(s string) bool {
	var lo, up, dg bool
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
			lo = true
		case r >= 'A' && r <= 'Z':
			up = true
		case r >= '0' && r <= '9':
			dg = true
		}
	}
	n := 0
	for _, b := range []bool{lo, up, dg} {
		if b {
			n++
		}
	}
	return n >= 2
}

func cut(s string) string {
	r := []rune(s)
	if len(r) <= MaxFieldLen {
		return s
	}
	return string(r[:MaxFieldLen])
}

// SanitizeJSON masks secret keys and secret-looking values in raw JSON, then
// returns compact JSON cut to MaxFieldLen. Non-JSON input is masked as text.
func SanitizeJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return MaskString(string(raw))
	}
	b, err := json.Marshal(sanitizeValue(v))
	if err != nil {
		return ""
	}
	return cut(strings.TrimSpace(string(b)))
}

func sanitizeValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			if secretKey.MatchString(k) {
				t[k] = "***"
			} else {
				t[k] = sanitizeValue(x)
			}
		}
		return t
	case []any:
		for i, x := range t {
			t[i] = sanitizeValue(x)
		}
		return t
	case string:
		return maskNoCut(t)
	}
	return v
}

// maskNoCut masks a string value without cutting (the whole JSON is cut later).
func maskNoCut(s string) string {
	s = reBearer.ReplaceAllString(s, "***")
	s = reJWT.ReplaceAllString(s, "***")
	return reLong.ReplaceAllStringFunc(s, func(m string) string {
		if highEntropy(m) {
			return "***"
		}
		return m
	})
}
