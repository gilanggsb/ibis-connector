package relay

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/local/mira-ibis-bridge/internal/calllog"
)

const (
	callRingPerUser = 1000
	callMaxFileSize = 20 << 20
	callOldFiles    = 3
	callDefaultList = 200
	callMaxList     = 1000
)

// Entry is one recorded MIRA call. All text fields are masked before storing.
// Full results are never stored, only their size.
type Entry struct {
	Time   time.Time `json:"time"`
	User   string    `json:"user"`
	Device string    `json:"device"`
	ID     string    `json:"id"`
	Method string    `json:"method"`
	Tool   string    `json:"tool,omitempty"`
	Args   string    `json:"args,omitempty"`
	Status string    `json:"status"` // ok | error | timeout
	Error  string    `json:"error,omitempty"`
	DurMS  int64     `json:"dur_ms"`
	Size   int       `json:"size"`
}

// CallLog keeps the last calls per user in memory and appends them to a JSONL
// file (mode 0600, rotated at 20 MB, 3 old files kept).
type CallLog struct {
	path string

	mu    sync.Mutex
	rings map[string][]Entry // user -> oldest first
}

// NewCallLog opens the log at path and loads the tail of the current file.
// An empty path keeps entries in memory only.
func NewCallLog(path string) *CallLog {
	c := &CallLog{path: path, rings: make(map[string][]Entry)}
	c.load()
	return c
}

func (c *CallLog) load() {
	if c.path == "" {
		return
	}
	f, err := os.Open(c.path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.User != "" {
			c.push(e)
		}
	}
}

// push adds to the ring. Caller holds c.mu (or is single-threaded).
func (c *CallLog) push(e Entry) {
	r := append(c.rings[e.User], e)
	if len(r) > callRingPerUser {
		r = append([]Entry(nil), r[len(r)-callRingPerUser:]...)
	}
	c.rings[e.User] = r
}

// Record masks the entry, stores it in memory and appends it to the file.
func (c *CallLog) Record(e Entry) {
	if c == nil {
		return
	}
	e.ID = calllog.Cut(calllog.MaskString(e.ID))
	e.Method = calllog.MaskString(e.Method)
	e.Tool = calllog.MaskString(e.Tool)
	e.Args = calllog.MaskString(e.Args)
	e.Error = calllog.MaskString(e.Error)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.push(e)
	if c.path == "" {
		return
	}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	c.rotateLocked()
	f, err := os.OpenFile(c.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

func (c *CallLog) rotateLocked() {
	st, err := os.Stat(c.path)
	if err != nil || st.Size() < callMaxFileSize {
		return
	}
	_ = os.Remove(fmt.Sprintf("%s.%d", c.path, callOldFiles))
	for i := callOldFiles - 1; i >= 1; i-- {
		_ = os.Rename(fmt.Sprintf("%s.%d", c.path, i), fmt.Sprintf("%s.%d", c.path, i+1))
	}
	_ = os.Rename(c.path, c.path+".1")
}

// callFilter selects entries. Empty fields match everything.
type callFilter struct {
	User, Device, Status, Q string
	Limit                   int
}

// Query returns matching entries, newest first.
func (c *CallLog) Query(f callFilter) []Entry {
	out := []Entry{}
	if c == nil {
		return out
	}
	if f.Limit <= 0 {
		f.Limit = callDefaultList
	}
	if f.Limit > callMaxList {
		f.Limit = callMaxList
	}
	q := strings.ToLower(f.Q)
	c.mu.Lock()
	defer c.mu.Unlock()
	var users []string
	if f.User != "" {
		users = []string{f.User}
	} else {
		for u := range c.rings {
			users = append(users, u)
		}
	}
	for _, u := range users {
		for _, e := range c.rings[u] {
			if f.Device != "" && e.Device != f.Device {
				continue
			}
			if f.Status != "" && e.Status != f.Status {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(e.Method+" "+e.Tool+" "+e.Args+" "+e.Error), q) {
				continue
			}
			out = append(out, e)
		}
	}
	// Newest first.
	sortNewest(out)
	if len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out
}

func sortNewest(s []Entry) {
	sort.SliceStable(s, func(i, j int) bool { return s[i].Time.After(s[j].Time) })
}

func (a *Admin) listCalls(w http.ResponseWriter, r *http.Request) func() {
	return func() {
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		writeJSON(w, a.Calls.Query(callFilter{
			User: q.Get("user"), Device: q.Get("device"), Status: q.Get("status"),
			Q: q.Get("q"), Limit: limit,
		}))
	}
}
