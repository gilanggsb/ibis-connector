package connector

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/local/mira-ibis-bridge/internal/relay"
)

// TestMain lets the test binary act as a fake MCP stdio server.
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_MCP") == "1" {
		fakeMCP()
		return
	}
	os.Exit(m.Run())
}

// fakeMCP answers each request with {pid, method}. Notifications get no reply.
func fakeMCP() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 1<<20), 32<<20)
	for sc.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil || len(m.ID) == 0 {
			continue
		}
		fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"pid":%d,"method":%q}}`+"\n", m.ID, os.Getpid(), m.Method)
	}
}

func fakeChild() *Child {
	return &Child{
		StopGrace: 2 * time.Second,
		NewCmd: func() *exec.Cmd {
			cmd := exec.Command(os.Args[0])
			cmd.Env = append(os.Environ(), "FAKE_MCP=1")
			return cmd
		},
	}
}

// Tokens of the device paired by newTestStore. Tests run one at a time.
var miraToken, deviceToken string

// newTestStore returns a store with one paired device (alice/laptop) and sets
// miraToken and deviceToken to its tokens.
func newTestStore(t *testing.T) *relay.PairStore {
	t.Helper()
	store := relay.NewPairStore(filepath.Join(t.TempDir(), "tokens.json"))
	code, err := store.NewCodeFor("alice", "laptop")
	if err != nil {
		t.Fatal(err)
	}
	res, err := store.RedeemPair(code)
	if err != nil {
		t.Fatal(err)
	}
	miraToken, deviceToken = res.MiraToken, res.Token
	return store
}

func newRelayServer(store *relay.PairStore) *relay.Server {
	return relay.NewServer(relay.Config{
		DeviceLookup: store.LookupDeviceToken,
		MiraLookup:   store.LookupMiraToken,
		Timeout:      5 * time.Second,
	})
}

func deviceOnline(srv *relay.Server) func() bool {
	return func() bool { return srv.DeviceOnline("alice/laptop") }
}

// startRelay serves s on addr ("" = random port) and returns the base URL.
func startRelay(t *testing.T, s *relay.Server, addr string) (*httptest.Server, string) {
	t.Helper()
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	var l net.Listener
	var err error
	for i := 0; i < 50; i++ {
		if l, err = net.Listen("tcp", addr); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewUnstartedServer(s.Handler())
	ts.Listener.Close()
	tl := &trackListener{Listener: l}
	ts.Listener = tl
	ts.Start()
	closers.Store(ts, tl)
	return ts, ts.URL
}

// closers maps a test server to its listener, so killRelay can drop hijacked
// (WebSocket) connections, which httptest does not close.
var closers sync.Map

type trackListener struct {
	net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

func (l *trackListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.mu.Lock()
		l.conns = append(l.conns, c)
		l.mu.Unlock()
	}
	return c, err
}

// killRelay simulates a relay crash: all sockets are closed at once.
func killRelay(ts *httptest.Server) {
	v, _ := closers.Load(ts)
	tl := v.(*trackListener)
	tl.Listener.Close()
	tl.mu.Lock()
	for _, c := range tl.conns {
		c.Close()
	}
	tl.mu.Unlock()
	ts.Close()
}

func post(t *testing.T, base, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, base+"/mcp", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+miraToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func rpc(t *testing.T, base string, id int, method string) (pid int) {
	t.Helper()
	code, body := post(t, base, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q}`, id, method))
	if code != 200 {
		t.Fatalf("status %d: %s", code, body)
	}
	var out struct {
		Result struct {
			PID    int    `json:"pid"`
			Method string `json:"method"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || out.Result.Method != method {
		t.Fatalf("bad response %q (%v)", body, err)
	}
	return out.Result.PID
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func alive(pid int) bool {
	if runtime.GOOS == "windows" {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

type runner struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func startBridge(t *testing.T, base string) *runner {
	t.Helper()
	b, err := NewBridge(Config{RelayURL: base, DeviceToken: deviceToken}, fakeChild())
	if err != nil {
		t.Fatal(err)
	}
	b.MinBackoff, b.MaxBackoff = 20*time.Millisecond, 100*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	r := &runner{cancel: cancel, done: make(chan struct{})}
	go func() { defer close(r.done); _ = b.Run(ctx) }()
	t.Cleanup(r.stop)
	return r
}

func (r *runner) stop() {
	r.cancel()
	<-r.done
}

func TestMessagesBothWaysAndRestartOnInitialize(t *testing.T) {
	srv := newRelayServer(newTestStore(t))
	ts, base := startRelay(t, srv, "")
	defer ts.Close()
	r := startBridge(t, base)
	waitFor(t, "connector", deviceOnline(srv))

	pid1 := rpc(t, base, 1, "initialize")
	if pid1 == os.Getpid() {
		t.Fatal("child must be a separate process")
	}
	// Notification: 202, and the same child stays.
	if code, _ := post(t, base, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); code != 202 {
		t.Fatalf("notification status %d", code)
	}
	if pid := rpc(t, base, 2, "tools/list"); pid != pid1 {
		t.Fatalf("child changed without initialize: %d != %d", pid, pid1)
	}
	// A second initialize restarts the child.
	pid2 := rpc(t, base, 3, "initialize")
	if pid2 == pid1 {
		t.Fatal("child was not restarted on initialize")
	}
	waitFor(t, "old child gone", func() bool { return !alive(pid1) })

	// No zombies: after stopping the bridge the last child is gone.
	r.stop()
	waitFor(t, "last child gone", func() bool { return !alive(pid2) })
}

func TestReconnectAfterRelayRestart(t *testing.T) {
	store := newTestStore(t)
	srv := newRelayServer(store)
	ts, base := startRelay(t, srv, "")
	addr := strings.TrimPrefix(base, "http://")
	startBridge(t, base)
	waitFor(t, "connector", deviceOnline(srv))
	rpc(t, base, 1, "initialize")

	killRelay(ts)

	srv2 := newRelayServer(store)
	ts2, base2 := startRelay(t, srv2, addr)
	defer ts2.Close()
	waitFor(t, "reconnect", deviceOnline(srv2))
	rpc(t, base2, 2, "initialize")
}

func TestPairAndConfig(t *testing.T) {
	store := relay.NewPairStore(filepath.Join(t.TempDir(), "tokens.json"))
	srv := relay.NewServer(relay.Config{DeviceLookup: store.LookupDeviceToken, MiraLookup: store.LookupMiraToken, PairHandler: store.PairHandler()})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	code, err := store.NewCodeFor("alice", "laptop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PairFull(context.Background(), ts.URL, "000000x"); err == nil {
		t.Fatal("wrong code must fail")
	}
	res, err := PairFull(context.Background(), ts.URL+"/", code)
	tok := res.Token
	if err != nil || tok == "" {
		t.Fatalf("pair: %q %v", tok, err)
	}
	if _, ok := store.LookupDeviceToken(tok); !ok {
		t.Fatal("token not accepted by relay")
	}

	path := filepath.Join(t.TempDir(), "sub", "config.json")
	want := Config{RelayURL: ts.URL, DeviceToken: tok, AllowDir: "/tmp/x", IbisPath: "/bin/ibis", Paused: true}
	if err := want.Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig(path)
	if err != nil || got != want {
		t.Fatalf("config round trip: %+v %v", got, err)
	}
	if empty, err := LoadConfig(filepath.Join(t.TempDir(), "none.json")); err != nil || empty != (Config{}) {
		t.Fatalf("missing file: %+v %v", empty, err)
	}
}

func TestFindIbisAndArgs(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "ibis")
	if err := os.WriteFile(exe, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if p, err := FindIbisOffice(exe); err != nil || p != exe {
		t.Fatalf("override: %q %v", p, err)
	}
	if _, err := FindIbisOffice(exe + "-missing"); err == nil {
		t.Fatal("bad override must fail")
	}
	// Windows candidates come from the environment.
	env := func(k string) string {
		if k == "ProgramFiles" {
			return `C:\PF`
		}
		return ""
	}
	if c := ibisCandidates("windows", env); len(c) == 0 || !strings.Contains(c[0], "ibisOffice.exe") {
		t.Fatalf("windows candidates: %v", c)
	}
	if got := strings.Join(IbisArgs("/data"), " "); got != "--mcp --running-app --allow-dir /data" {
		t.Fatalf("args: %q", got)
	}
}

func TestEndpoint(t *testing.T) {
	cases := []struct {
		in, path string
		ws       bool
		want     string
	}{
		{"https://r.example.com", "/connect", true, "wss://r.example.com/connect"},
		{"http://127.0.0.1:8787/", "/pair", false, "http://127.0.0.1:8787/pair"},
		{"ws://h:1/base", "/pair", false, "http://h:1/base/pair"},
	}
	for _, c := range cases {
		got, err := endpoint(c.in, c.path, c.ws)
		if err != nil || got != c.want {
			t.Errorf("endpoint(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	if _, err := endpoint("ftp://x", "/p", false); err == nil {
		t.Error("bad scheme must fail")
	}
}

func TestChildLargeLineAndStop(t *testing.T) {
	var mu sync.Mutex
	var buf bytes.Buffer
	c := fakeChild()
	c.OnLine = func(l []byte) { mu.Lock(); buf.Write(l); mu.Unlock() }
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	big := `{"jsonrpc":"2.0","id":1,"method":"` + strings.Repeat("a", 2<<20) + `"}`
	if err := c.Write([]byte(big)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "big reply", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return buf.Len() > 2<<20
	})
	c.Stop()
	if c.Running() {
		t.Fatal("child still running after Stop")
	}
	if err := c.Write([]byte("{}")); err != ErrNoChild {
		t.Fatalf("want ErrNoChild, got %v", err)
	}
}

func TestKeepalivePingsAndReconnectOnDeadServer(t *testing.T) {
	// Healthy relay: the connection survives several short ping intervals.
	srv := newRelayServer(newTestStore(t))
	ts, base := startRelay(t, srv, "")
	defer ts.Close()
	b, err := NewBridge(Config{RelayURL: base, DeviceToken: deviceToken}, fakeChild())
	if err != nil {
		t.Fatal(err)
	}
	b.PingInterval, b.PingTimeout = 30*time.Millisecond, time.Second
	b.MinBackoff, b.MaxBackoff = 20*time.Millisecond, 100*time.Millisecond
	var offline int32
	b.OnStatus = func(state, _ string) {
		if state == "offline" {
			atomic.AddInt32(&offline, 1)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = b.Run(ctx) }()
	defer func() { cancel(); <-done }()
	waitFor(t, "connector", deviceOnline(srv))
	time.Sleep(300 * time.Millisecond)
	if n := atomic.LoadInt32(&offline); n != 0 {
		t.Fatalf("healthy connection dropped %d times", n)
	}
	rpc(t, base, 1, "initialize")

	// Dead server: accepts the socket but never reads, so no pong comes back.
	var dials int32
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		atomic.AddInt32(&dials, 1)
		defer c.CloseNow()
		<-r.Context().Done()
		time.Sleep(2 * time.Second)
	}))
	defer dead.Close()
	b2, err := NewBridge(Config{RelayURL: dead.URL, DeviceToken: deviceToken}, fakeChild())
	if err != nil {
		t.Fatal(err)
	}
	b2.PingInterval, b2.PingTimeout = 30*time.Millisecond, 100*time.Millisecond
	b2.MinBackoff, b2.MaxBackoff = 20*time.Millisecond, 50*time.Millisecond
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan struct{})
	go func() { defer close(done2); _ = b2.Run(ctx2) }()
	defer func() { cancel2(); <-done2 }()
	waitFor(t, "reconnect after ping failure", func() bool { return atomic.LoadInt32(&dials) >= 2 })
}
