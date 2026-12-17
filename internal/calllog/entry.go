package calllog

import "encoding/json"

// Call status values.
const (
	StatusPending = "pending"
	StatusOK      = "ok"
	StatusError   = "error"
	StatusTimeout = "timeout"
)

// Summarize returns the tool name and a masked args summary for a request.
// For methods other than tools/call, tool and args are empty.
func Summarize(method string, params json.RawMessage) (tool, args string) {
	if method != "tools/call" || len(params) == 0 {
		return "", ""
	}
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(params, &p) != nil {
		return "", ""
	}
	return MaskString(p.Name), SanitizeJSON(p.Arguments)
}

// ParseReply reads a JSON-RPC response line. It returns StatusError with the
// masked message for a JSON-RPC error or a result with isError true (message is
// the first text content item), else StatusOK. size is len(payload).
func ParseReply(payload []byte) (status, msg string, size int) {
	size = len(payload)
	var r struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Result *struct {
			IsError bool `json:"isError"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if json.Unmarshal(payload, &r) != nil {
		return StatusOK, "", size
	}
	if r.Error != nil {
		return StatusError, MaskString(r.Error.Message), size
	}
	if r.Result != nil && r.Result.IsError {
		for _, c := range r.Result.Content {
			if c.Type == "text" {
				return StatusError, MaskString(c.Text), size
			}
		}
		return StatusError, "tool error", size
	}
	return StatusOK, "", size
}
