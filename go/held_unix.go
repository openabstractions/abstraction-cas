//go:build darwin || linux

package cas

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"sync"

	"github.com/openabstractions/abstraction-identity/fileid"
	"github.com/openabstractions/abstraction-identity/go/privatedir"
	"golang.org/x/sys/unix"
)

type leafMode int

const (
	leafRead leafMode = iota
	leafMutate
	leafLock
	leafCreateLock
)

// heldParentRule applies O7-DIR's unshared-parent rule (CheckHeldParent). A
// sticky folder group or others may write passes it and is shared: there an
// absent record is created only by an exclusive rename (CAS-STICKY-LEAF
// ruling 4).
func heldParentRule(parent fileid.Handle) (shared, err error) {
	if err := privatedir.CheckHeldParent(parent); err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(parent.File().Fd()), &st); err != nil {
		return nil, &os.PathError{Op: "stat held folder", Path: parent.FileID().Path(), Err: err}
	}
	if st.Mode&0o022 != 0 {
		return fmt.Errorf("%w: group or others may write %s", errors.ErrUnsupported, parent.FileID().Path()), nil
	}
	return nil, nil
}

// openHeldLeaf opens name relative to the held folder with O_NOFOLLOW. A
// symbolic link at the name is ErrLink and stays as it is; a lock is created
// with O_CREAT|O_EXCL first (CAS-STICKY-LEAF ruling 3).
func openHeldLeaf(folder heldFolder, name string, mode leafMode) (*os.File, error) {
	flags := unix.O_RDONLY
	switch mode {
	case leafLock:
		flags = unix.O_RDWR
	case leafCreateLock:
		flags = unix.O_RDWR | unix.O_CREAT | unix.O_EXCL
	}
	fd, err := unix.Openat(int(folder.h.File().Fd()), name, flags|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			return nil, fmt.Errorf("%w: %s is a symbolic link", fileid.ErrLink, folder.path(name))
		}
		return nil, &os.PathError{Op: "open", Path: folder.path(name), Err: err}
	}
	return os.NewFile(uintptr(fd), folder.path(name)), nil
}

// leafRule requires a regular file and, for a leaf CAS did not just create,
// an owner that is this process's effective user or root (CAS-STICKY-LEAF
// ruling 2). The rule applies in every held folder.
func leafRule(h fileid.Handle, existing bool) error {
	var st unix.Stat_t
	if err := unix.Fstat(int(h.File().Fd()), &st); err != nil {
		return &os.PathError{Op: "stat", Path: h.FileID().Path(), Err: err}
	}
	return entryRule(h.FileID().Path(), &st, existing)
}

func entryRule(path string, st *unix.Stat_t, existing bool) error {
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG:
	case unix.S_IFLNK:
		return fmt.Errorf("%w: %s is a symbolic link", fileid.ErrLink, path)
	default:
		return fmt.Errorf("%w: %s", errBoundedIrregular, path)
	}
	if euid := os.Geteuid(); existing && int(st.Uid) != euid && st.Uid != 0 {
		return fmt.Errorf("%w: %s is owned by uid %d; the folder is shared with another account", errors.ErrUnsupported, path, st.Uid)
	}
	return nil
}

// heldLockNamed reports whether the lock f holds is still the entry the
// held folder names, by fstatat with AT_SYMLINK_NOFOLLOW against fstat.
func heldLockNamed(folder heldFolder, name string, f *os.File) (bool, error) {
	var held, named unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &held); err != nil {
		return false, err
	}
	err := unix.Fstatat(int(folder.h.File().Fd()), name, &named, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return false, nil
	}
	if err != nil {
		return false, &os.PathError{Op: "stat", Path: folder.path(name), Err: err}
	}
	if named.Mode&unix.S_IFMT == unix.S_IFLNK {
		return false, fmt.Errorf("%w: %s is a symbolic link", fileid.ErrLink, folder.path(name))
	}
	return held.Dev == named.Dev && held.Ino == named.Ino, nil
}

// replaceAllowed is nil on POSIX: the last look and the owner rule bound a
// present-entry replace in every admitted folder.
func replaceAllowed(heldFolder) error { return nil }

// lastLook reads the entry at name with AT_SYMLINK_NOFOLLOW immediately
// before the final renameat or unlinkat and compares it with the record the
// compare read: same device and inode, a regular file with one link, and an
// owner the leaf rule admits (CAS-POSIX-ENTRY ruling 1(b)). A zero rec
// requires the name to be absent.
func lastLook(folder heldFolder, name string, rec fileid.Handle) error {
	var named unix.Stat_t
	err := unix.Fstatat(int(folder.h.File().Fd()), name, &named, unix.AT_SYMLINK_NOFOLLOW)
	if rec.File() == nil {
		switch {
		case errors.Is(err, unix.ENOENT):
			return nil
		case err != nil:
			return &os.PathError{Op: "stat", Path: folder.path(name), Err: err}
		case named.Mode&unix.S_IFMT == unix.S_IFLNK:
			return fmt.Errorf("%w: %s is a symbolic link", fileid.ErrLink, folder.path(name))
		}
		return ErrMoved
	}
	if errors.Is(err, unix.ENOENT) {
		return ErrMoved
	}
	if err != nil {
		return &os.PathError{Op: "stat", Path: folder.path(name), Err: err}
	}
	if err := entryRule(folder.path(name), &named, true); err != nil {
		if errors.Is(err, errBoundedIrregular) {
			return ErrMoved
		}
		return err
	}
	if !sameEntry(rec, &named) {
		return ErrMoved
	}
	if named.Nlink != 1 {
		return fmt.Errorf("%w: %s has %d names", fileid.ErrLink, folder.path(name), named.Nlink)
	}
	return nil
}

// sameEntry reports whether st, read from a name, is the file rec holds.
func sameEntry(rec fileid.Handle, st *unix.Stat_t) bool {
	var held unix.Stat_t
	if err := unix.Fstat(int(rec.File().Fd()), &held); err != nil {
		return false
	}
	return held.Dev == st.Dev && held.Ino == st.Ino
}

// removeHeld unlinks the compared record after the last look.
func removeHeld(folder heldFolder, name string, rec fileid.Handle) error {
	if err := lastLook(folder, name, rec); err != nil {
		return err
	}
	if betweenLastLookAndRename != nil {
		betweenLastLookAndRename(folder.path(name))
	}
	if err := unix.Unlinkat(int(folder.h.File().Fd()), name, 0); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return ErrMoved
		}
		return &os.PathError{Op: "remove", Path: folder.path(name), Err: err}
	}
	return syncHeld(folder)
}

// putHeld moves the staged file tmp to name. An absent record is created by
// an exclusive rename where the file system offers one (CAS-POSIX-ENTRY
// ruling 3), and only by one in a shared folder (CAS-STICKY-LEAF ruling 4).
// A present record is replaced after the last look, by an exchange where
// Linux offers one.
func putHeld(folder heldFolder, name, tmp string, _ fileid.Handle, rec fileid.Handle) error {
	if rec.File() == nil {
		err := renameAsideExclusive(int(folder.h.File().Fd()), tmp, name)
		switch {
		case err == nil:
			return nil
		case errors.Is(err, unix.EEXIST):
			return ErrMoved
		case !flagRefused(err):
			return &os.LinkError{Op: "rename", Old: folder.path(tmp), New: folder.path(name), Err: err}
		case folder.shared != nil:
			return fmt.Errorf("%w; its file system has no exclusive rename", folder.shared)
		}
		logFlagRefused("an exclusive rename", err)
	} else if exchanged, err := exchangeHeld(folder, name, tmp, rec); exchanged || err != nil {
		return err
	}
	return renameAfterLastLook(folder, name, tmp, rec)
}

// renameAfterLastLook is CAS-POSIX-ENTRY ruling 1: the last look, then
// renameat on the entry alone. The interval between them is open only to
// the same account (ruling 2).
func renameAfterLastLook(folder heldFolder, name, tmp string, rec fileid.Handle) error {
	if err := lastLook(folder, name, rec); err != nil {
		return err
	}
	if betweenLastLookAndRename != nil {
		betweenLastLookAndRename(folder.path(name))
	}
	dir := int(folder.h.File().Fd())
	if err := unix.Renameat(dir, tmp, dir, name); err != nil {
		return &os.LinkError{Op: "rename", Old: folder.path(tmp), New: folder.path(name), Err: err}
	}
	return nil
}

// flagRefused reports a file system that refuses a rename flag; the call
// then falls back to the last look and a plain rename.
func flagRefused(err error) bool {
	return errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTSUP)
}

var flagRefusedOnce sync.Map // one log line per refused flag

func logFlagRefused(what string, err error) {
	if _, logged := flagRefusedOnce.LoadOrStore(what, true); !logged {
		log.Printf("cas: the file system refuses %s (%v); a held write uses the last look and a plain rename", what, err)
	}
}

// discardStaged closes and unlinks the staged file.
func discardStaged(folder heldFolder, tmp string, staged fileid.Handle) error {
	err := staged.Close()
	if unlinkErr := unix.Unlinkat(int(folder.h.File().Fd()), tmp, 0); unlinkErr != nil && !errors.Is(unlinkErr, fs.ErrNotExist) {
		err = errors.Join(err, &os.PathError{Op: "remove", Path: folder.path(tmp), Err: unlinkErr})
	}
	return err
}

// syncHeld flushes the held folder through a descriptor opened from it.
func syncHeld(folder heldFolder) error {
	fd, err := unix.Openat(int(folder.h.File().Fd()), ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return &os.PathError{Op: "open", Path: folder.h.FileID().Path(), Err: err}
	}
	d := os.NewFile(uintptr(fd), folder.h.FileID().Path())
	err = d.Sync()
	if err != nil && dirFlushUnsupported(err) {
		err = nil
	}
	return errors.Join(err, d.Close())
}
