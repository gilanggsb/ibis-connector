package connector

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/local/mira-ibis-bridge/internal/calllog"
)

// Log file limits.
const (
	LogRotateBytes = 5 << 20
	LogKeepOld     = 2
)

// LogDir is <UserConfigDir>/ibis-connector/logs.
func LogDir() (string, error) {
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "ibis-connector", "logs"), nil
}

// SetupLogging sends the std log to stderr and to dir/connector.log. The
// returned function closes the file.
func SetupLogging(dir string) (func(), error) {
	rot, err := newRotator(filepath.Join(dir, "connector.log"), LogRotateBytes, LogKeepOld)
	if err != nil {
		return nil, err
	}
	log.SetOutput(io.MultiWriter(os.Stderr, &maskWriter{w: rot}))
	return func() { _ = rot.Close() }, nil
}

// maskWriter masks secret-looking strings in each log write.
type maskWriter struct{ w io.Writer }

func (m *maskWriter) Write(p []byte) (int, error) {
	if _, err := m.w.Write([]byte(calllog.MaskNoCut(string(p)))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// rotator is an append-only file that rotates at max bytes, keeping `keep`
// old files (name.1, name.2, ...). Files are mode 0600.
type rotator struct {
	path string
	max  int64
	keep int
	mu   sync.Mutex
	f    *os.File
	size int64
}

func newRotator(path string, max int64, keep int) (*rotator, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	r := &rotator{path: path, max: max, keep: keep}
	if err := r.open(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *rotator) open() error {
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_ = f.Chmod(0o600)
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	r.f, r.size = f, st.Size()
	return nil
}

func (r *rotator) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return 0, os.ErrClosed
	}
	if r.size > 0 && r.size+int64(len(p)) > r.max {
		if err := r.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	return n, err
}

func (r *rotator) rotate() error {
	_ = r.f.Close()
	r.f = nil
	for i := r.keep; i >= 1; i-- {
		from := r.path
		if i > 1 {
			from = fmt.Sprintf("%s.%d", r.path, i-1)
		}
		to := fmt.Sprintf("%s.%d", r.path, i)
		if i == r.keep {
			_ = os.Remove(to)
		}
		_ = os.Rename(from, to)
	}
	return r.open()
}

func (r *rotator) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}
