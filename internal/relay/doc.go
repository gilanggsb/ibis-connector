// Package relay implements the VPS side: an MCP Streamable-HTTP endpoint for
// MIRA and a WebSocket endpoint for the Connector.
//
// MIRA HTTP client findings (checked against the MIRA source).
//
// MIRA (src/mcp/client.rs) builds its remote MCP client with rmcp's
// StreamableHttpClientTransport. The only config MIRA sets is the URL and,
// when the server entry has `auth_token`, `config.auth_header(token)`. rmcp
// then sends `Authorization: Bearer <token>` on every request. The rmcp crate
// is not vendored in the MIRA repo, so the points below about rmcp come from
// the MCP 2025-03-26 Streamable HTTP spec and the rmcp client behavior; they
// must be confirmed by the real E2E test (T6).
//
//   - Every client message is a POST to the endpoint. rmcp sends
//     `Accept: application/json, text/event-stream` and
//     `Content-Type: application/json`. A server may answer a request with
//     either `application/json` or an SSE stream. The relay answers with a
//     single `application/json` body. That is allowed and is the simplest.
//   - Notifications (and client responses) must get `202 Accepted` with no
//     body. rmcp treats 202 as success for these.
//   - The server assigns `Mcp-Session-Id` in the response to `initialize`.
//     rmcp stores it and sends it on every later request. rmcp also sends
//     `DELETE` with the session id when it closes: answer 204.
//   - After the `initialized` notification, rmcp opens `GET` with
//     `Accept: text/event-stream` to receive server-initiated messages. If the
//     server answers `405 Method Not Allowed`, rmcp treats it as "no standalone
//     stream" and goes on. That is what the MVP does (GET -> 405).
//   - Because the relay never opens SSE, server-initiated messages from
//     ibisOffice are logged and dropped (see Hub.deliver).
//   - rmcp may add `MCP-Protocol-Version` on later requests. The relay ignores
//     it and does not validate it.
//   - A JSON-RPC error body with HTTP 200 is used for "offline" and "timeout",
//     so MIRA shows the message to the model instead of a transport failure.
package relay
