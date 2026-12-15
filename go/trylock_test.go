package cas

import (
	"context"
	"path/filepath"
	"testing"
)

func TestTryLockWaitsForNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record")
	release, acquired, err := TryLock(path, false)
	if err != nil || !acquired {
		t.Fatalf("free lock: acquired %v, %v", acquired, err)
	}
	if held, err := LockHeld(path); err != nil || !held {
		t.Fatalf("TryLock did not hold the lock LockContext takes: %v %v", held, err)
	}
	if _, again, err := TryLock(path, false); err != nil || again {
		t.Fatalf("held lock: acquired %v, %v", again, err)
	}
	if _, shared, err := TryLock(path, true); err != nil || shared {
		t.Fatalf("held lock, shared attempt: acquired %v, %v", shared, err)
	}
	release()
	unlock, err := LockContext(context.Background(), path, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, acquired, err := TryLock(path, false); err != nil || acquired {
		t.Fatalf("lock held by LockContext: acquired %v, %v", acquired, err)
	}
	unlock()
}
