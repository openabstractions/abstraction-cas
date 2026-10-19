//go:build !windows

package cas

import (
	"errors"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

func openMutationRecord(dir *os.File, name, path string) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open CAS record for mutation", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

func renameAsideRecord(dir, file *os.File, from, to, path string) error {
	dirfd := int(dir.Fd())
	var held, named unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &held); err != nil {
		return err
	}
	if err := unix.Fstatat(dirfd, from, &named, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrChanged
		}
		return err
	}
	if held.Dev != named.Dev || held.Ino != named.Ino || named.Mode&unix.S_IFMT != unix.S_IFREG {
		return ErrChanged
	}
	// Other writers of this record use the same lock. POSIX does not have
	// a compare-and-rename-by-inode, so keep both names inside the held parent.
	if err := renameAsideExclusive(dirfd, from, to); err != nil {
		return &os.LinkError{Op: "set aside", Old: file.Name(), New: path, Err: err}
	}
	return nil
}

func syncAsideParent(dir *os.File) error {
	if err := dir.Sync(); err != nil && !dirFlushUnsupported(err) {
		return err
	}
	return nil
}
