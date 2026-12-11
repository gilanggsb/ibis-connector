// Package proto holds the shared wire types between Relay and Connector.
package proto

import "encoding/json"

// Message types for Envelope.Type.
const (
	// TypeMCP carries one JSON-RPC message in Envelope.Payload.
	TypeMCP = "mcp"
	// TypeStatus carries connector status in Envelope.Status.
	TypeStatus = "status"
	// TypeError carries a transport-level error in Envelope.Error.
	TypeError = "error"
)

// Envelope is the message sent over the WebSocket between Relay and Connector.
type Envelope struct {
	// Type is one of the Type* constants.
	Type string `json:"type"`
	// Payload is one raw JSON-RPC message (request, response or notification).
	// It is kept as raw JSON so the relay forwards it byte for byte.
	Payload json.RawMessage `json:"payload,omitempty"`
	// Status is a short status text, for example "ok" or "no_running_app".
	Status string `json:"status,omitempty"`
	// Error is a human-readable error text.
	Error string `json:"error,omitempty"`
}

// Marshal encodes the envelope as JSON.
func (e Envelope) Marshal() ([]byte, error) { return json.Marshal(e) }

// ParseEnvelope decodes an envelope from JSON.
func ParseEnvelope(b []byte) (Envelope, error) {
	var e Envelope
	err := json.Unmarshal(b, &e)
	return e, err
}
