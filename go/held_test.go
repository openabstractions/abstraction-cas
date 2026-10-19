package cas

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/openabstractions/abstraction-identity/fileid"
	"github.com/openabstractions/abstraction-identity/go/privatedir"
)

// privateFolder makes a folder only this account can change, as OA's own
// state folders are. The test's temporary folder may grant other accounts
// the right to change its entries, and a replace there is refused
// (CAS-WIN-ENTRY).
func privateFolder(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "private")
	if err := privatedir.Make(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

// holdFolder opens dir as a held folder, as a caller of the held form does.
func holdFolder(t *testing.T, dir string) fileid.Handle {
	t.Helper()
	h, err := fileid.Open(context.Background(), fileid.Self, dir, fileid.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	return h
}

func setValue(v string) func([]byte) ([]byte, error) {
	return func([]byte) ([]byte, error) { return []byte(v), nil }
}

// A pathname writer and a held writer of one folder and leaf take one lock
// (CAS-HELD-LOCK ruling 2) and lose no update; a held read sees the result.
func TestHeldAndPathWritersShareOneLock(t *testing.T) {
	dir := privateFolder(t)
	parent := holdFolder(t, dir)
	path := filepath.Join(dir, "counter-record")
	ctx := context.Background()
	const n = 100
	var wg sync.WaitGroup
	errs := make(chan error, 2*n)
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range n {
			errs <- ChangeLimitContext(ctx, path, 64, increment)
		}
	}()
	go func() {
		defer wg.Done()
		for range n {
			errs <- ChangeLimitAt(ctx, parent, "counter-record", 64, increment)
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := ReadLimitAt(ctx, parent, "counter-record", 64)
	if err != nil || counter(got) != 2*n {
		t.Fatalf("held read = %q, %v, want %d updates", got, err, 2*n)
	}
	// Delete removes the record under the same lock, and the staged files
	// are gone.
	if err := ChangeLimitAt(ctx, parent, "counter-record", 64, func([]byte) ([]byte, error) { return nil, Delete }); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadLimitAt(ctx, parent, "counter-record", 64); got != nil || err != nil {
		t.Fatalf("after Delete: %q, %v", got, err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != "counter-record.lock" {
			t.Errorf("left %s in the held folder", e.Name())
		}
	}
	if _, err := ReadLimitAt(ctx, fileid.Handle{}, "counter-record", 64); !errors.Is(err, fileid.ErrNoFile) {
		t.Errorf("zero handle: %v, want fileid.ErrNoFile", err)
	}
}
