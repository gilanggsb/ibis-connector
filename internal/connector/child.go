package connector

import (
	"errors"
	"io"
	"log"
	"os/exec"
	"sync"
	"time"

	"github.com/local/mira-ibis-bridge/internal/proto"
)

// ErrNoChild means no child process is running.
var ErrNoChild = errors.New("ibisOffice process is not running")

// Child runs one MCP server process over stdio. Start, Stop and Restart reap
// the process, so no zombie is left behind.
type Child struct {
	// NewCmd builds a fresh command for each start.
	NewCmd func() *exec.Cmd
	// OnLine gets each line the child writes to stdout.
	OnLine func(line []byte)
	// OnExit is called after the child ended on its own or was stopped.
	OnExit func(err error)
	// StopGrace is how long Stop waits after closing stdin before it kills.
	StopGrace time.Duration

	mu  sync.Mutex
	cur *proc
}

type proc struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	w     *proto.Writer
	done  chan struct{}
}

// Running reports whether a child is alive.
func (c *Child) Running() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cur != nil
}

// Start launches the child. It does nothing if one already runs.
func (c *Child) Start() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cur != nil {
		return nil
	}
	cmd := c.NewCmd()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	p := &proc{cmd: cmd, stdin: stdin, w: proto.NewWriter(stdin), done: make(chan struct{})}
	c.cur = p
	go c.pump(p, stdout)
	return nil
}

// pump reads stdout until EOF, then reaps the process.
func (c *Child) pump(p *proc, stdout io.Reader) {
	r := proto.NewReader(stdout)
	for {
		line, err := r.Next()
		if err != nil {
			break
		}
		if c.OnLine != nil {
			c.OnLine(append([]byte(nil), line...))
		}
	}
	// If the reader stopped but the process lives on, Wait would block on the
	// pipe; closing stdin and waiting is the normal path for a clean exit.
	err := p.cmd.Wait()
	c.mu.Lock()
	if c.cur == p {
		c.cur = nil
	}
	c.mu.Unlock()
	if c.OnExit != nil {
		c.OnExit(err)
	}
	close(p.done)
}

// Write sends one JSON-RPC message to the child.
func (c *Child) Write(msg []byte) error {
	c.mu.Lock()
	p := c.cur
	c.mu.Unlock()
	if p == nil {
		return ErrNoChild
	}
	return p.w.Write(msg)
}

// Stop ends the child and waits until it is reaped.
func (c *Child) Stop() {
	c.mu.Lock()
	p := c.cur
	// Detach now so Running is false and Start makes a fresh process while
	// this one is still shutting down (its stdin is about to close).
	c.cur = nil
	c.mu.Unlock()
	if p == nil {
		return
	}
	grace := c.StopGrace
	if grace <= 0 {
		grace = 2 * time.Second
	}
	_ = p.stdin.Close()
	select {
	case <-p.done:
		return
	case <-time.After(grace):
	}
	if p.cmd.Process != nil {
		if err := p.cmd.Process.Kill(); err != nil {
			log.Printf("connector: kill child: %v", err)
		}
	}
	<-p.done
}

// Restart stops the child and starts a new one.
func (c *Child) Restart() error {
	c.Stop()
	return c.Start()
}
