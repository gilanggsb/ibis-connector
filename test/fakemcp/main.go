// Command fakemcp is a tiny fake MCP stdio server (newline-delimited
// JSON-RPC) used by test/e2e_multi.sh in place of ibisOffice. It ignores its args.
// Set FAKEMCP_NAME to make it identify itself (default "fakemcp").
// Every result also carries "pid" and "method", and the error for an unknown
// method names it, so tests can tell which process answered what.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
)

type req struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func main() {
	name := os.Getenv("FAKEMCP_NAME")
	if name == "" {
		name = "fakemcp"
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	out := bufio.NewWriter(os.Stdout)
	reply := func(id json.RawMessage, method string, result map[string]any) {
		result["pid"], result["method"] = os.Getpid(), method
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
		out.Write(b)
		out.WriteByte('\n')
		out.Flush()
	}
	for sc.Scan() {
		var r req
		if json.Unmarshal(sc.Bytes(), &r) != nil || len(r.ID) == 0 {
			continue // notifications get no reply
		}
		switch r.Method {
		case "initialize":
			reply(r.ID, r.Method, map[string]any{
				"protocolVersion": "2025-03-26",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": name, "version": "0.0.1"},
			})
		case "ping":
			reply(r.ID, r.Method, map[string]any{})
		case "tools/list":
			reply(r.ID, r.Method, map[string]any{"tools": []any{map[string]any{
				"name":        "echo",
				"description": "Echo the arguments",
				"inputSchema": map[string]any{"type": "object"},
			}}})
		case "tools/call":
			var p struct {
				Arguments json.RawMessage `json:"arguments"`
			}
			_ = json.Unmarshal(r.Params, &p)
			reply(r.ID, r.Method, map[string]any{"content": []any{map[string]any{
				"type": "text", "text": fmt.Sprintf("echo from %s: %s", name, p.Arguments),
			}}})
		default:
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": r.ID,
				"error": map[string]any{"code": -32601, "message": "method not found: " + r.Method}})
			out.Write(b)
			out.WriteByte('\n')
			out.Flush()
		}
	}
}
