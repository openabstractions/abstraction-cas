//go:build !windows

package cas

import (
	"context"
	"errors"
	"io/fs"
	"os"

	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/fileid"
	"golang.org/x/sys/unix"
)

func verifyRemovalLock(parent fileid.Handle, name string, lock *os.File) error {
	var held, named unix.Stat_t
	if err := unix.Fstat(int(lock.Fd()), &held); err != nil {
		return err
	}
	// CAS accepts native POSIX names, including a literal backslash. Pass
	// the physical leaf directly to the kernel instead of splitting it.
	if err := unix.Fstatat(int(parent.File().Fd()), name, &named, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrMoved
		}
		return err
	}
	if held.Dev != named.Dev || held.Ino != named.Ino || named.Mode&unix.S_IFMT != unix.S_IFREG {
		return ErrMoved
	}
	return nil
}

func removeRecord(ctx context.Context, dir *os.File, name, path string, base []byte) (err error) {
	dirfd := int(dir.Fd())
	fd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return absentRemoval(ctx, base)
	}
	if err != nil {
		return &os.PathError{Op: "open for removal", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	defer func() { err = errors.Join(err, f.Close()) }()
	before, _, err := identity.FileStamp(f)
	if err != nil {
		return err
	}
	if err := matchRemovalValue(ctx, f, base); err != nil {
		return err
	}
	if err := checkCommit(ctx); err != nil {
		return err
	}
	after, _, err := identity.FileStamp(f)
	if err != nil {
		return err
	}
	if before != after {
		return ErrMoved
	}
	var held, named unix.Stat_t
	if err := unix.Fstat(fd, &held); err != nil {
		return &os.PathError{Op: "stat before removal", Path: path, Err: err}
	}
	if err := unix.Fstatat(dirfd, name, &named, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrMoved
		}
		return &os.PathError{Op: "stat name before removal", Path: path, Err: err}
	}
	if held.Dev != named.Dev || held.Ino != named.Ino || named.Mode&unix.S_IFMT != unix.S_IFREG || named.Size != int64(len(base)) {
		return ErrMoved
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// unlinkat with no directory flag is file-only. This identity check and
	// unlink rely on the same lock as Write and Change to exclude other CAS
	// writers. POSIX does not provide an atomic compare-and-unlink by inode.
	if err := unix.Unlinkat(dirfd, name, 0); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrMoved
		}
		return &os.PathError{Op: "remove", Path: path, Err: err}
	}
	if err := dir.Sync(); err != nil && !dirFlushUnsupported(err) {
		return err
	}
	return nil
}
