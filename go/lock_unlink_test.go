package cas

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A retention pass removes the lock file of a record that is gone while it
// holds that lock. Two writers already waiting on the old lock file and one
// arriving after the removal still exclude each other: a waiter that
// acquires the unlinked file sees that the path names another file or none
// and reopens the path. On Windows the removal itself fails while any
// handle is open. Either way at most one writer holds the lock.
func TestWaitersOnARemovedLockFileStillExcludeEachOther(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record.json")
	lock := path + ".lock"
	remover, err := LockContext(context.Background(), path, false)
	if err != nil {
		t.Fatal(err)
	}
	var holders, most atomic.Int32
	critical := func() {
		n := holders.Add(1)
		for {
			m := most.Load()
			if n <= m || most.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		holders.Add(-1)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	wg.Add(2)
	// One waiter polls with a context; the other blocks in the kernel lock
	// through Change, as Sweep and an uncancellable Change do.
	go func() {
		defer wg.Done()
		release, err := LockContext(context.Background(), path, false)
		if err != nil {
			errs <- err
			return
		}
		critical()
		release()
	}()
	go func() {
		defer wg.Done()
		errs <- Change(path, func([]byte) ([]byte, error) {
			critical()
			return []byte("written"), nil
		})
	}()
	// Both waiters have opened the lock file and wait on it.
	time.Sleep(300 * time.Millisecond)
	// On Windows the delete fails: the remover's own handle shares no
	// delete. Elsewhere a waiter slower than the sleep finds the file gone
	// and creates it anew.
	removeErr := os.Remove(lock)
	if runtime.GOOS == "windows" && removeErr == nil {
		t.Fatal("a lock file a holder has open was deleted")
	}
	if runtime.GOOS != "windows" && removeErr != nil {
		t.Fatal(removeErr)
	}
	remover()
	wg.Add(1)
	go func() {
		defer wg.Done()
		release, err := LockContext(context.Background(), path, false)
		if err != nil {
			errs <- err
			return
		}
		critical()
		release()
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := most.Load(); got != 1 {
		t.Fatalf("%d writers held the lock at once", got)
	}
	if data, err := Read(path); err != nil || string(data) != "written" {
		t.Fatalf("record %q, %v", data, err)
	}
}

// A lock handle that acquired a file the path no longer names is not held.
func TestLockStillNamedRefusesAnUnlinkedLockFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows refuses to delete an open lock file")
	}
	lock := filepath.Join(t.TempDir(), "record.json.lock")
	f, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if named, err := lockStillNamed(f, lock); err != nil || !named {
		t.Fatalf("a lock file its path names: %v %v", named, err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if named, err := lockStillNamed(f, lock); err != nil || named {
		t.Fatalf("an unlinked lock file: %v %v", named, err)
	}
	g, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if named, err := lockStillNamed(f, lock); err != nil || named {
		t.Fatalf("a lock file replaced at its path: %v %v", named, err)
	}
}
