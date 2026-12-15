package cas

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// cancelAfter cancels its context once its first step has been read.
type cancelAfter struct {
	r      *bytes.Reader
	cancel context.CancelFunc
}

func (c *cancelAfter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.cancel()
	return n, err
}

// A read of a large record stops between its steps when its caller's context
// ends, and a small record reads in one small step.
func TestReadStopsWhenItsCallerEnds(t *testing.T) {
	data := bytes.Repeat([]byte("r"), 3<<20)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	got, err := readBounded(ctx, &cancelAfter{r: bytes.NewReader(data), cancel: cancel}, int64(len(data)), int64(len(data)))
	if !errors.Is(err, context.Canceled) || got != nil {
		t.Fatalf("a read whose caller ended after one step returned %d bytes, %v", len(got), err)
	}
	path := filepath.Join(t.TempDir(), "record")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadLimitContext(t.Context(), path, int64(len(data))); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("a read within its caller returned %d bytes, %v", len(got), err)
	}
	small := []byte("small record")
	if got, err := readBounded(t.Context(), bytes.NewReader(small), int64(len(small)), 1<<20); err != nil || !bytes.Equal(got, small) || cap(got) > 4<<10 {
		t.Fatalf("a small read took %d bytes of room: %v", cap(got), err)
	}
}
