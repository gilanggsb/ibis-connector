package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Timeouts of one Ping, per target.
const (
	relayPingTimeout = 5 * time.Second
	ibisPingTimeout  = 5 * time.Second
)

// pingIDPrefix starts the JSON-RPC id of every internal ping. MIRA sends
// numeric ids (or its own strings), never one that starts with this text, so
// a reply carrying such an id is ours. fromChild consumes it: it is NOT
// forwarded to the Relay and NOT recorded in the call log (the ping never
// goes through Calls.Begin, so it never shows up as a MIRA call; source=ping
// is not used).
const pingIDPrefix = "ibis-connector-ping-"

// PingResult is the outcome of one Bridge.Ping. An empty Err means success.
type PingResult struct {
	RelayOK  bool
	RelayRTT time.Duration
	RelayErr string
	IbisOK   bool
	IbisRTT  time.Duration
	IbisErr  string
}

// String renders the result as short text for a dialog.
func (r PingResult) String() string {
	line := func(name string, ok bool, rtt time.Duration, err string) string {
		if ok {
			return fmt.Sprintf("%s: OK (%d ms)", name, rtt.Milliseconds())
		}
		return fmt.Sprintf("%s: FAILED (%s)", name, err)
	}
	return line("Relay", r.RelayOK, r.RelayRTT, r.RelayErr) + "\n" +
		line("ibisOffice", r.IbisOK, r.IbisRTT, r.IbisErr)
}

// pingWaiters maps ping ids to the channel waiting for the child's reply.
type pingWaiters struct {
	mu  sync.Mutex
	seq uint64
	m   map[string]chan struct{}
}

func (p *pingWaiters) add() (id string, ch chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seq++
	if p.m == nil {
		p.m = map[string]chan struct{}{}
	}
	id = fmt.Sprintf("%s%d", pingIDPrefix, p.seq)
	ch = make(chan struct{}, 1)
	p.m[id] = ch
	return id, ch
}

func (p *pingWaiters) remove(id string) {
	p.mu.Lock()
	delete(p.m, id)
	p.mu.Unlock()
}

// consume reports whether line is the reply to an internal ping. If so it
// wakes the waiter and the caller must drop the line.
func (p *pingWaiters) consume(line []byte) bool {
	if !bytes.Contains(line, []byte(pingIDPrefix)) {
		return false
	}
	var head struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(line, &head) != nil {
		return false
	}
	var id string
	if json.Unmarshal(head.ID, &id) != nil || !strings.HasPrefix(id, pingIDPrefix) {
		return false
	}
	p.mu.Lock()
	ch := p.m[id]
	delete(p.m, id)
	p.mu.Unlock()
	if ch != nil {
		ch <- struct{}{}
	}
	return true
}

// Ping checks the Relay link (WebSocket ping, round trip) and ibisOffice (an
// MCP "ping" request on the child's stdio; any reply, even an error, proves
// the process answers). It starts the child if it is not running. Each check
// has its own timeout and the two run in parallel, so a dead Relay does not
// hang the call.
func (b *Bridge) Ping(ctx context.Context) PingResult {
	var res PingResult
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		res.RelayRTT, res.RelayErr = b.pingRelay(ctx)
		res.RelayOK = res.RelayErr == ""
	}()
	go func() {
		defer wg.Done()
		res.IbisRTT, res.IbisErr = b.pingIbis(ctx)
		res.IbisOK = res.IbisErr == ""
	}()
	wg.Wait()
	return res
}

func (b *Bridge) pingRelay(ctx context.Context) (time.Duration, string) {
	b.mu.Lock()
	ws := b.conn
	b.mu.Unlock()
	if ws == nil {
		return 0, "not connected to the relay"
	}
	pctx, cancel := context.WithTimeout(ctx, relayPingTimeout)
	defer cancel()
	start := time.Now()
	if err := ws.Ping(pctx); err != nil {
		return 0, errText(err)
	}
	return time.Since(start), ""
}

func (b *Bridge) pingIbis(ctx context.Context) (time.Duration, string) {
	if !b.Child.Running() {
		if err := b.Child.Start(); err != nil {
			return 0, err.Error()
		}
	}
	id, ch := b.pings.add()
	defer b.pings.remove(id)
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "ping"})
	start := time.Now()
	if err := b.Child.Write(msg); err != nil {
		// The bridge may have stopped the child just now (relay disconnect
		// teardown). Start a fresh one and try once more.
		if err := b.Child.Start(); err != nil {
			return 0, err.Error()
		}
		if err := b.Child.Write(msg); err != nil {
			return 0, err.Error()
		}
	}
	t := time.NewTimer(ibisPingTimeout)
	defer t.Stop()
	select {
	case <-ch:
		return time.Since(start), ""
	case <-t.C:
		return 0, "no reply within " + ibisPingTimeout.String()
	case <-ctx.Done():
		return 0, ctx.Err().Error()
	}
}

func errText(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return err.Error()
}
