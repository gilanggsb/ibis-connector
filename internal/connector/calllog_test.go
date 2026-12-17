package connector

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	testJWT   = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"
	testToken = "Zk3j9Qw2LmN8vXcB5tYr7HpA1sDf"
)

func TestSanitizeTable(t *testing.T) {
	cases := []struct {
		name, in string
		gone     []string
		keep     []string
	}{
		{"key", `{"token":"abc","password":"p","Authorization":"x","api_key":"k","apiKey":"k2","cookie":"c","session_id":"s","client-secret":"z"}`,
			[]string{`"abc"`, `"p"`, `"k2"`, `"c"`, `"s"`, `"z"`}, []string{"***"}},
		{"nested", `{"a":{"b":[{"Password":"hunter2"}]}}`, []string{"hunter2"}, []string{"***"}},
		{"bearer", `{"h":"Bearer abc.def-123"}`, []string{"abc.def"}, []string{"***"}},
		{"jwt", `{"v":"` + testJWT + `"}`, []string{"eyJhbGci", "dozjg"}, []string{"***"}},
		{"long", `{"v":"` + testToken + `"}`, []string{testToken}, []string{"***"}},
		{"normal", `{"path":"/Users/me/Documents/report.txt","q":"hello world","n":5}`, nil,
			[]string{"/Users/me/Documents/report.txt", "hello world", `"n":5`}},
		{"long word kept", `{"v":"internationalizationconfiguration"}`, nil, []string{"internationalizationconfiguration"}},
	}
	for _, c := range cases {
		got := SanitizeJSON(json.RawMessage(c.in))
		for _, g := range c.gone {
			if strings.Contains(got, g) {
				t.Errorf("%s: %q still in %q", c.name, g, got)
			}
		}
		for _, k := range c.keep {
			if !strings.Contains(got, k) {
				t.Errorf("%s: %q missing in %q", c.name, k, got)
			}
		}
	}
	long := SanitizeJSON(json.RawMessage(`{"v":"` + strings.Repeat("a b ", 100) + `"}`))
	if len([]rune(long)) > MaxFieldLen {
		t.Errorf("not cut: %d", len(long))
	}
	if got := MaskString("failed with Bearer " + testToken); strings.Contains(got, testToken) {
		t.Errorf("bearer in text: %q", got)
	}
}

func req(id int, method, params string) (json.RawMessage, string, json.RawMessage) {
	return json.RawMessage(fmt.Sprint(id)), method, json.RawMessage(params)
}

func TestCallLogPairsAndErrors(t *testing.T) {
	dir := t.TempDir()
	c, err := NewCallLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	c.now = func() time.Time { return now }

	c.Begin(req(1, "tools/call", `{"name":"read_file","arguments":{"path":"/a/b","token":"`+testToken+`"}}`))
	c.Begin(req(2, "tools/list", `{}`))
	c.Begin(req(3, "tools/call", `{"name":"x","arguments":{}}`))
	c.Begin(json.RawMessage("4"), "notifications/initialized", nil)
	c.Begin(nil, "notifications/x", nil)
	now = now.Add(150 * time.Millisecond)
	c.End([]byte(`{"jsonrpc":"2.0","id":1,"result":{"content":[]}}`))
	c.End([]byte(`{"jsonrpc":"2.0","id":2,"error":{"code":-1,"message":"boom Bearer ` + testToken + `"}}`))
	c.Fail(json.RawMessage("3"), "child gone")
	c.End([]byte(`{"jsonrpc":"2.0","method":"notifications/progress"}`)) // no panic

	got := c.Recent(0) // newest first
	if len(got) != 4 {
		t.Fatalf("entries = %d", len(got))
	}
	byID := map[string]CallEntry{}
	for _, e := range got {
		byID[e.ID] = e
	}
	e1 := byID["1"]
	if e1.Status != CallOK || e1.Tool != "read_file" || e1.DurationMS != 150 || e1.ResultBytes == 0 || e1.Method != "tools/call" {
		t.Errorf("e1 = %+v", e1)
	}
	if !strings.Contains(e1.Args, "/a/b") || strings.Contains(e1.Args, testToken) {
		t.Errorf("args = %q", e1.Args)
	}
	if e := byID["2"]; e.Status != CallError || strings.Contains(e.Error, testToken) || e.Error == "" {
		t.Errorf("e2 = %+v", e)
	}
	if e := byID["3"]; e.Status != CallError || e.Error != "child gone" {
		t.Errorf("e3 = %+v", e)
	}
	if byID["4"].Status != CallPending {
		t.Errorf("e4 = %+v", byID["4"])
	}
	if r := c.Recent(2); len(r) != 2 || r[0].ID != "4" {
		t.Errorf("Recent(2) = %+v", r)
	}

	// timeout
	now = now.Add(CallMaxWait)
	if e := c.Recent(1)[0]; e.Status != CallTimedOut {
		t.Errorf("timeout entry = %+v", e)
	}

	data, _ := os.ReadFile(filepath.Join(dir, "calls.jsonl"))
	if strings.Contains(string(data), testToken) {
		t.Error("token in calls.jsonl")
	}
	if n := strings.Count(string(data), "\n"); n != 4 {
		t.Errorf("file lines = %d\n%s", n, data)
	}
	if st, _ := os.Stat(filepath.Join(dir, "calls.jsonl")); st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", st.Mode())
	}
}

func TestCallLogRingLimit(t *testing.T) {
	c, _ := NewCallLog("")
	for i := 1; i <= RingSize+50; i++ {
		c.Begin(json.RawMessage(fmt.Sprint(i)), "ping", nil)
		c.End([]byte(fmt.Sprintf(`{"id":%d,"result":{}}`, i)))
	}
	got := c.Recent(0)
	if len(got) != RingSize {
		t.Fatalf("ring = %d", len(got))
	}
	if got[0].ID != fmt.Sprint(RingSize+50) || got[len(got)-1].ID != "51" {
		t.Errorf("order: first %s last %s", got[0].ID, got[len(got)-1].ID)
	}
}

func TestRotator(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x.log")
	r, err := newRotator(p, 100, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	line := []byte(strings.Repeat("a", 59) + "\n")
	for i := 0; i < 10; i++ {
		if _, err := r.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"x.log", "x.log.1", "x.log.2"} {
		st, err := os.Stat(filepath.Join(dir, f))
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if st.Size() > 100 {
			t.Errorf("%s size %d", f, st.Size())
		}
	}
	if _, err := os.Stat(p + ".3"); err == nil {
		t.Error("kept too many files")
	}
}

func TestSetupLoggingWritesAndMasks(t *testing.T) {
	dir := t.TempDir()
	prev := log.Writer()
	defer log.SetOutput(prev)
	defer SetDefaultCalls(nil)
	calls, closeFn, err := SetupLogging(dir)
	if err != nil {
		t.Fatal(err)
	}
	if DefaultCalls() != calls {
		t.Error("default not set")
	}
	log.Printf("hello Bearer %s", testToken)
	closeFn()
	data, err := os.ReadFile(filepath.Join(dir, "connector.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "hello") || strings.Contains(string(data), testToken) {
		t.Errorf("connector.log = %q", data)
	}
}

func TestSetupLoggingLongLine(t *testing.T) {
	dir := t.TempDir()
	prev := log.Writer()
	defer log.SetOutput(prev)
	defer SetDefaultCalls(nil)
	_, closeFn, err := SetupLogging(dir)
	if err != nil {
		t.Fatal(err)
	}
	log.Printf("%s Bearer %s end", strings.Repeat("x ", 150), testToken)
	log.Printf("second")
	closeFn()
	data, _ := os.ReadFile(filepath.Join(dir, "connector.log"))
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 || !strings.HasSuffix(lines[0], "end") || !strings.HasSuffix(lines[1], "second") {
		t.Errorf("lines = %q", lines)
	}
	if strings.Contains(string(data), testToken) {
		t.Error("token in connector.log")
	}
}

func TestBridgeRecordsCalls(t *testing.T) {
	// End to end through toChild/fromChild without a relay: child unreachable.
	c, _ := NewCallLog("")
	b := &Bridge{Child: &Child{}, Calls: c}
	b.Child.OnLine = b.fromChild
	b.replyError(json.RawMessage("7"), "nope") // unknown id: no entry, no panic
	c.Begin(json.RawMessage("7"), "tools/call", json.RawMessage(`{"name":"t"}`))
	b.replyError(json.RawMessage("7"), "nope")
	if e := c.Recent(1)[0]; e.Status != CallError || e.Error != "nope" || e.Tool != "t" {
		t.Errorf("entry = %+v", e)
	}
	var nilLog *CallLog
	nilLog.Begin(json.RawMessage("1"), "x", nil)
	nilLog.End(nil)
	if nilLog.Recent(5) != nil {
		t.Error("nil recorder returned entries")
	}
}
