package proto

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"sync"
)

// Reader reads newline-delimited messages. There is no line length limit.
type Reader struct {
	br *bufio.Reader
}

// NewReader returns a Reader on r.
func NewReader(r io.Reader) *Reader {
	return &Reader{br: bufio.NewReaderSize(r, 64*1024)}
}

// Next returns the next non-empty line without the trailing newline (and CR).
// At clean end of input it returns io.EOF. A final line without a newline is
// returned first; io.EOF comes on the next call.
func (r *Reader) Next() ([]byte, error) {
	for {
		var line []byte
		for {
			chunk, err := r.br.ReadSlice('\n')
			line = append(line, chunk...)
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if err != nil {
				if err == io.EOF && len(bytes.TrimSpace(line)) > 0 {
					return bytes.TrimRight(line, "\r\n"), nil
				}
				return nil, err
			}
			break
		}
		line = bytes.TrimRight(line, "\r\n")
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		return line, nil
	}
}

// Writer writes one JSON object per line. It is safe for concurrent use.
type Writer struct {
	mu sync.Mutex
	w  io.Writer
}

// NewWriter returns a Writer on w.
func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

// Write writes msg followed by a newline in a single Write call.
// msg must be one JSON object; newlines inside it are rejected.
func (w *Writer) Write(msg []byte) error {
	if bytes.ContainsAny(msg, "\r\n") {
		return errors.New("proto: message contains a newline")
	}
	buf := make([]byte, 0, len(msg)+1)
	buf = append(buf, msg...)
	buf = append(buf, '\n')
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err := w.w.Write(buf)
	return err
}
