package relay

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	secretPass  = "hunter2-planted"
	secretToken = "Bearer sk-planted-secret-token-123"
)

func callBodyFor(id int, tool, args string) string {
	b, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": json.RawMessage(args)},
	})
	return string(b)
}

func apiCalls(t *testing.T, e *adminEnv, sid, query string) (int, string, []Entry) {
	t.Helper()
	resp, body := e.do(t, "GET", "/admin/api/calls"+query, sid, "", nil)
	var out []Entry
	if resp.StatusCode == 200 {
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatalf("bad json: %v: %s", err, body)
		}
	}
	return resp.StatusCode, body, out
}

func TestCallsRecordedAndQueried(t *testing.T) {
	e := newAdminEnv(t)
	addTestDevice(t, e.store, "alice", "laptop", deviceTok, miraTok)
	addTestDevice(t, e.store, "bob", "pc", "dev-bob", "mira-bob") // never connects
	dialConnector(t, e.ts, deviceTok, func(h rpcHead) string {
		if strings.Contains(string(h.Params), "failing") {
			return `{"isError":true,"content":[{"type":"text","text":"boom ` + secretToken + `"}]}`
		}
		return `{"content":[{"type":"text","text":"full result must not be stored"}]}`
	})
	waitFor(t, func() bool { return e.srv.DeviceOnline("alice/laptop") })

	post(t, e.ts, miraTok, "", callBodyFor(1, "ibis.search", `{"q":"cats","password":"`+secretPass+`"}`))
	post(t, e.ts, miraTok, "", callBodyFor(2, "failing", `{}`))
	post(t, e.ts, "mira-bob", "", callBodyFor(3, "ibis.search", `{}`)) // offline

	sid := e.ready(t)
	code, body, all := apiCalls(t, e, sid, "")
	if code != 200 || len(all) != 3 {
		t.Fatalf("calls: %d %d entries %s", code, len(all), body)
	}
	for _, s := range []string{secretPass, "sk-planted-secret-token", "full result must not"} {
		if strings.Contains(body, s) {
			t.Errorf("API output leaks %q", s)
		}
	}
	// Newest first, with user, device, tool, status.
	if all[0].User != "bob" || all[0].Device != "pc" || all[0].Status != "error" {
		t.Errorf("offline entry: %+v", all[0])
	}
	if all[1].Status != "error" || !strings.Contains(all[1].Error, "boom") || all[1].Tool != "failing" {
		t.Errorf("isError entry: %+v", all[1])
	}
	ok := all[2]
	if ok.User != "alice" || ok.Device != "laptop" || ok.Tool != "ibis.search" || ok.Method != "tools/call" ||
		ok.Status != "ok" || ok.ID != "1" || ok.Size == 0 || ok.DurMS < 0 || ok.Time.IsZero() {
		t.Errorf("ok entry: %+v", ok)
	}
	if !strings.Contains(ok.Args, "cats") || !strings.Contains(ok.Args, "***") {
		t.Errorf("args summary not masked as expected: %q", ok.Args)
	}

	// Filters.
	if _, _, l := apiCalls(t, e, sid, "?user=alice"); len(l) != 2 {
		t.Errorf("user=alice: %d", len(l))
	}
	if _, _, l := apiCalls(t, e, sid, "?user=alice&device=laptop&status=error"); len(l) != 1 || l[0].Tool != "failing" {
		t.Errorf("alice error filter: %+v", l)
	}
	if _, _, l := apiCalls(t, e, sid, "?q=CATS"); len(l) != 1 {
		t.Errorf("q filter: %d", len(l))
	}
	if _, _, l := apiCalls(t, e, sid, "?limit=1"); len(l) != 1 {
		t.Errorf("limit: %d", len(l))
	}
	if code, body, l := apiCalls(t, e, sid, "?user=nobody"); code != 200 || len(l) != 0 || strings.TrimSpace(body) != "[]" {
		t.Errorf("unknown user: %d %q", code, body)
	}

	// File: mode 0600, no secrets, no full result.
	st, err := os.Stat(e.callsPath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", st.Mode().Perm())
	}
	raw, _ := os.ReadFile(e.callsPath)
	for _, s := range []string{secretPass, "sk-planted-secret-token", "full result must not"} {
		if strings.Contains(string(raw), s) {
			t.Errorf("file leaks %q", s)
		}
	}

	// Restart loads the tail.
	again := NewCallLog(e.callsPath)
	if got := again.Query(callFilter{User: "alice"}); len(got) != 2 {
		t.Errorf("after restart: %d entries, want 2", len(got))
	}
}

func TestCallsTimeoutStatus(t *testing.T) {
	r := newTestRelay(t, relayOpts{timeout: 100 * time.Millisecond})
	calls := NewCallLog("")
	r.srv.cfg.Calls = calls
	dialConnector(t, r.ts, deviceTok, nil) // never answers
	waitFor(t, func() bool { return r.srv.DeviceOnline("alice/laptop") })
	post(t, r.ts, miraTok, "", callBodyFor(1, "slow", `{}`))
	got := calls.Query(callFilter{})
	if len(got) != 1 || got[0].Status != "timeout" {
		t.Fatalf("got %+v", got)
	}
}

func TestCallLogRotationAndRing(t *testing.T) {
	path := t.TempDir() + "/c.jsonl"
	c := NewCallLog(path)
	if err := os.WriteFile(path, make([]byte, callMaxFileSize), 0o600); err != nil {
		t.Fatal(err)
	}
	c.Record(Entry{Time: time.Now(), User: "a", Device: "d", Status: "ok"})
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Errorf("no rotated file: %v", err)
	}
	if st, _ := os.Stat(path); st == nil || st.Size() > 1<<10 {
		t.Errorf("current file not fresh: %v", st)
	}
	mem := NewCallLog("")
	for i := 0; i < callRingPerUser+50; i++ {
		mem.Record(Entry{Time: time.Unix(int64(i), 0), User: "a", Status: "ok"})
	}
	if got := mem.Query(callFilter{User: "a", Limit: 5000}); len(got) != callRingPerUser {
		t.Errorf("ring size %d, want %d", len(got), callRingPerUser)
	}
}
