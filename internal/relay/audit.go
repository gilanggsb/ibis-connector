package relay

import (
	"bufio"
	"encoding/json"
	"net/http"
	"os"
	"time"
)

const auditMaxLines = 200

// AuditEntry is one line of the append-only audit log.
type AuditEntry struct {
	Time   time.Time `json:"time"`
	Who    string    `json:"who"`    // admin username
	Action string    `json:"action"` // pair, revoke
	Target string    `json:"target"` // user/device, or user
	Detail string    `json:"detail,omitempty"`
}

func (a *Admin) audit(e AuditEntry) {
	e.Time = a.now().UTC()
	b, _ := json.Marshal(e)
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := os.OpenFile(a.AuditPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

func (a *Admin) listAudit(w http.ResponseWriter) func() {
	return func() {
		a.mu.Lock()
		f, err := os.Open(a.AuditPath)
		a.mu.Unlock()
		out := []AuditEntry{}
		if err == nil {
			defer f.Close()
			sc := bufio.NewScanner(f)
			sc.Buffer(make([]byte, 64<<10), 1<<20)
			for sc.Scan() {
				var e AuditEntry
				if json.Unmarshal(sc.Bytes(), &e) == nil {
					out = append(out, e)
					if len(out) > auditMaxLines {
						out = out[1:]
					}
				}
			}
		}
		// Newest first.
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
		writeJSON(w, out)
	}
}
