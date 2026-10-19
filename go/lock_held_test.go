package cas

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// LockHeld reads an exclusive holder's lock without waiting, creates nothing for
// a lock nobody made, and leaves the lock free for the next holder.
func TestLockHeldProbesTheLockOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "claim")
	if held, err := LockHeld(filepath.Join(dir, "missing", "claim")); held || err != nil {
		t.Fatalf("a missing folder: %v %v", held, err)
	}
	if held, err := LockHeld(path); held || err != nil {
		t.Fatalf("a missing lock file: %v %v", held, err)
	}
	if _, err := os.Stat(path + ".lock"); !os.IsNotExist(err) {
		t.Fatalf("the probe made the lock file: %v", err)
	}
	unlock, err := LockContext(context.Background(), path, false)
	if err != nil {
		t.Fatal(err)
	}
	if held, err := LockHeld(path); !held || err != nil {
		t.Fatalf("an exclusive holder: %v %v", held, err)
	}
	unlock()
	if held, err := LockHeld(path); held || err != nil {
		t.Fatalf("a released lock: %v %v", held, err)
	}
	again, err := LockContext(context.Background(), path, false)
	if err != nil {
		t.Fatalf("the probe kept the lock: %v", err)
	}
	again()
}
