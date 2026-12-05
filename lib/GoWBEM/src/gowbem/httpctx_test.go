package gowbem

import (
	"bytes"
	"io"
	"testing"
)

// zeroReader avoids allocating a 64 MiB buffer just to test the size guard.
type zeroReader struct{ remaining int }

func (z *zeroReader) Read(p []byte) (int, error) {
	if z.remaining == 0 {
		return 0, io.EOF
	}
	n := len(p)
	if n > z.remaining {
		n = z.remaining
	}
	for i := 0; i < n; i++ {
		p[i] = 0
	}
	z.remaining -= n
	return n, nil
}

func TestReadResponseWithinLimit(t *testing.T) {
	data, err := readResponse(bytes.NewReader([]byte("ok")))
	if err != nil || string(data) != "ok" {
		t.Fatalf("data=%q err=%v", data, err)
	}
}

func TestReadResponseOverLimit(t *testing.T) {
	_, err := readResponse(&zeroReader{remaining: MaxResponseBytes + 1})
	if err == nil {
		t.Fatal("expected an error for an oversized CIM response")
	}
}
