package proto

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
)

func TestLongLine(t *testing.T) {
	big := strings.Repeat("a", 3<<20)
	in := `{"x":"` + big + `"}` + "\n" + `{"y":1}` + "\n"
	r := NewReader(strings.NewReader(in))
	l1, err := r.Next()
	if err != nil || len(l1) != len(big)+8 {
		t.Fatalf("long line: len=%d err=%v", len(l1), err)
	}
	l2, err := r.Next()
	if err != nil || string(l2) != `{"y":1}` {
		t.Fatalf("second: %q %v", l2, err)
	}
	if _, err := r.Next(); err != io.EOF {
		t.Fatalf("want EOF, got %v", err)
	}
}

func TestPartialReads(t *testing.T) {
	big := strings.Repeat("b", 200000)
	in := `{"a":1}` + "\n" + `{"b":"` + big + `"}` + "\n"
	r := NewReader(iotest.OneByteReader(strings.NewReader(in)))
	l1, err := r.Next()
	if err != nil || string(l1) != `{"a":1}` {
		t.Fatalf("%q %v", l1, err)
	}
	l2, err := r.Next()
	if err != nil || len(l2) != len(big)+8 {
		t.Fatalf("len=%d err=%v", len(l2), err)
	}
}

func TestMultipleAndEOF(t *testing.T) {
	r := NewReader(strings.NewReader("{\"a\":1}\r\n\n{\"b\":2}\n{\"c\":3}"))
	for _, want := range []string{`{"a":1}`, `{"b":2}`, `{"c":3}`} {
		got, err := r.Next()
		if err != nil || string(got) != want {
			t.Fatalf("want %s got %q %v", want, got, err)
		}
	}
	if _, err := r.Next(); err != io.EOF {
		t.Fatalf("want EOF, got %v", err)
	}
	if _, err := NewReader(strings.NewReader("")).Next(); err != io.EOF {
		t.Fatalf("empty: want EOF, got %v", err)
	}
}

func TestWriterConcurrent(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := w.Write([]byte(`{"k":"` + strings.Repeat("z", 1000) + `"}`)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	r := NewReader(&buf)
	n := 0
	for {
		l, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil || !json.Valid(l) {
			t.Fatalf("bad line: %v", err)
		}
		n++
	}
	if n != 50 {
		t.Fatalf("got %d lines", n)
	}
	if err := w.Write([]byte("a\nb")); err == nil {
		t.Fatal("expected newline error")
	}
}

func TestEnvelopeRoundTrip(t *testing.T) {
	payload := json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"ping",  "params":{"a":[1, 2]}}`)
	in := Envelope{Type: TypeMCP, Payload: payload, Status: "ok"}
	b, err := in.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	out, err := ParseEnvelope(b)
	if err != nil {
		t.Fatal(err)
	}
	if out.Type != TypeMCP || out.Status != "ok" {
		t.Fatalf("got %+v", out)
	}
	var c1, c2 bytes.Buffer
	_ = json.Compact(&c1, payload)
	_ = json.Compact(&c2, out.Payload)
	if c1.String() != c2.String() {
		t.Fatalf("payload changed: %s vs %s", c1.String(), c2.String())
	}
}
