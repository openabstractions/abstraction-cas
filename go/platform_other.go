//go:build !windows

package cas

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func renameFile(tmp, path string) error { return renameRoot(nil, tmp, path) }

func renameFileAtCommit(ctx context.Context, tmp, path string) error {
	return renameRoot(ctx, tmp, path)
}

func placementInput(path string) string { return path }

func transient(error) bool { return false }

func flock(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }

func tryFlock(f *os.File) (bool, error) { return tryFlockMode(f, false) }

// lockStillNamed reports whether the lock file f holds is still the one path
// names. A retention pass unlinks a lock file whose data file is gone while it
// holds that lock; a writer that opened the file before the unlink acquires a
// lock nobody else can see and must reopen the path.
func lockStillNamed(f *os.File, path string) (bool, error) {
	held, err := f.Stat()
	if err != nil {
		return false, err
	}
	named, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return os.SameFile(held, named), nil
}

func tryFlockMode(f *os.File, shared bool) (bool, error) {
	mode := syscall.LOCK_EX
	if shared {
		mode = syscall.LOCK_SH
	}
	err := syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return false, nil
	}
	return false, err
}

// volumeOf is the device number of the directory's file system.
func volumeOf(dir string) (uint64, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(dir, &st); err != nil {
		return 0, &os.PathError{Op: "stat", Path: dir, Err: err}
	}
	return uint64(st.Dev), nil
}

// Opening a FIFO for reading blocks before Stat can reject it. Nonblocking
// open preserves regular-file behavior and lets the handle type be checked.
// openRecord opens the record path names inside root, the folder holding
// it. A bounded read does not wait for a FIFO's writer.
func openRecord(root *os.Root, path string, bounded bool) (*os.File, error) {
	if bounded {
		return root.OpenFile(filepath.Base(path), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	}
	return root.Open(filepath.Base(path))
}

// renameInFolder replaces the placement's data file with tmp through an
// os.Root at their shared folder.
func renameInFolder(pl placed, tmp string) error { return renameFile(tmp, pl.target) }
