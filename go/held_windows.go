package cas

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"unsafe"

	"github.com/openabstractions/abstraction-identity/fileid"
	"github.com/openabstractions/abstraction-identity/go/privatedir"
	"golang.org/x/sys/windows"
)

type leafMode int

const (
	leafRead leafMode = iota
	leafMutate
	leafLock
	leafCreateLock
)

// heldParentRule reads whether only this account, SYSTEM and Administrators
// can change the held folder's entries (CheckOwnNamespace). A folder that
// fails is shared: there a present record is never replaced (CAS-WIN-ENTRY
// ruling 5).
func heldParentRule(parent fileid.Handle) (shared, err error) {
	return privatedir.CheckOwnNamespace(parent), nil
}

// openHeldLeaf opens name relative to the held folder with
// FILE_OPEN_REPARSE_POINT, so a link at the name opens as itself and
// FromFile refuses it. Every open adds READ_CONTROL for the leaf's
// namespace check.
//   - A read shares everything, so writers' renames proceed.
//   - A record under the lock is opened with DELETE and shares only reading:
//     the comparison and the removal act on this one pinned entry.
//   - The lock shares no deletion, so its name holds while it is held, and is
//     created with FILE_CREATE first.
func openHeldLeaf(folder heldFolder, name string, mode leafMode) (*os.File, error) {
	access := uint32(windows.GENERIC_READ | windows.READ_CONTROL | windows.SYNCHRONIZE)
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	disposition := uint32(windows.FILE_OPEN)
	switch mode {
	case leafMutate:
		access |= windows.DELETE
		share = windows.FILE_SHARE_READ
	case leafLock, leafCreateLock:
		access |= windows.GENERIC_WRITE
		share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
		if mode == leafCreateLock {
			disposition = windows.FILE_CREATE
		}
	}
	h, err := ntOpenIn(windows.Handle(folder.h.File().Fd()), name, access, share, disposition)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: folder.path(name), Err: err}
	}
	return os.NewFile(uintptr(h), folder.path(name)), nil
}

func ntOpenIn(dir windows.Handle, name string, access, share, disposition uint32) (windows.Handle, error) {
	u, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	oa := windows.OBJECT_ATTRIBUTES{Length: uint32(unsafe.Sizeof(windows.OBJECT_ATTRIBUTES{})),
		RootDirectory: dir, ObjectName: u, Attributes: windows.OBJ_CASE_INSENSITIVE}
	var h windows.Handle
	var iosb windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, access, &oa, &iosb, nil, 0, share, disposition,
		windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if status, ok := err.(windows.NTStatus); ok {
		return 0, status.Errno()
	}
	return h, err
}

// leafRule requires a file and, for a leaf CAS did not just create, an owner
// and DACL CheckOwnNamespace admits, in every held folder (CAS-WIN-ENTRY
// ruling 4).
func leafRule(h fileid.Handle, existing bool) error {
	if h.FileID().IsDir() {
		return fmt.Errorf("%w: %s", errBoundedIrregular, h.FileID().Path())
	}
	if existing {
		return privatedir.CheckOwnNamespace(h)
	}
	return nil
}

// heldLockNamed is true: the lock handle shares no deletion, so no process
// can delete or rename the lock while it is held.
func heldLockNamed(heldFolder, string, *os.File) (bool, error) { return true, nil }

// replaceAllowed refuses a present-entry replace in a folder accounts outside
// this one, SYSTEM and Administrators may change: Windows has no
// conditional replace (CAS-WIN-ENTRY ruling 6).
func replaceAllowed(folder heldFolder) error {
	if folder.shared == nil {
		return nil
	}
	if errors.Is(folder.shared, errors.ErrUnsupported) {
		return fmt.Errorf("cas: an existing record is replaced only in a folder no other account can change: %w", folder.shared)
	}
	return fmt.Errorf("cas: an existing record is replaced only in a folder no other account can change: %w: %w", errors.ErrUnsupported, folder.shared)
}

// removeHeld deletes the compared record through its pinned handle.
func removeHeld(folder heldFolder, name string, rec fileid.Handle) error {
	if err := deleteThrough(windows.Handle(rec.File().Fd())); err != nil {
		return removePathError(folder.path(name), err)
	}
	return syncHeld(folder)
}

func deleteThrough(h windows.Handle) error {
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS | windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE)
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfoEx, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)))
}

// putHeld renames the staged handle into the held folder. An absent record
// is created without replacing, so a name that appeared answers ErrMoved. A
// present record is replaced after the last look by file ID through a
// relative open that follows no reparse point (CAS-POSIX-ENTRY ruling 4).
func putHeld(folder heldFolder, name, tmp string, staged fileid.Handle, rec fileid.Handle) error {
	del, err := reopenForDelete(staged)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(del)
	flags := uint32(0)
	if rec.File() != nil {
		key, err := fileid.FileKeyOf(rec.File())
		if err != nil {
			return err
		}
		// The pinned handle shares no deletion and would refuse the replace.
		//unchecked: a read-only handle; the caller's deferred close repeats it
		rec.Close()
		if err := lastLookByID(folder, name, key); err != nil {
			return err
		}
		flags = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS
	}
	if betweenLastLookAndRename != nil {
		betweenLastLookAndRename(folder.path(name))
	}
	err = retry(func() error {
		return renameHeldFile(nil, del, folder.h.File(), name, folder.path(tmp), folder.path(name), flags)
	})
	if errors.Is(err, fs.ErrExist) {
		return ErrMoved
	}
	return err
}

// lastLookByID opens the entry at name without following a reparse point
// and compares its file ID with the compared record's.
func lastLookByID(folder heldFolder, name, key string) error {
	h, err := ntOpenIn(windows.Handle(folder.h.File().Fd()), name, windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrMoved
	}
	if err != nil {
		return &os.PathError{Op: "open", Path: folder.path(name), Err: err}
	}
	f := os.NewFile(uintptr(h), folder.path(name))
	defer f.Close()
	var tag struct{ FileAttributes, ReparseTag uint32 }
	if err := windows.GetFileInformationByHandleEx(h, windows.FileAttributeTagInfo, (*byte)(unsafe.Pointer(&tag)), uint32(unsafe.Sizeof(tag))); err != nil {
		return err
	}
	const nameSurrogate = 0x20000000
	if tag.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 && tag.ReparseTag&nameSurrogate != 0 {
		return fmt.Errorf("%w: %s is a link", fileid.ErrLink, folder.path(name))
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return ErrMoved
	}
	now, err := fileid.FileKeyOf(f)
	if err != nil {
		return err
	}
	if now != key {
		return ErrMoved
	}
	if info.NumberOfLinks != 1 {
		return fmt.Errorf("%w: %s has %d names", fileid.ErrLink, folder.path(name), info.NumberOfLinks)
	}
	return nil
}

// reopenForDelete opens the staged handle's own file object again with
// DELETE, for the rename and the cleanup.
func reopenForDelete(staged fileid.Handle) (windows.Handle, error) {
	return ntOpenIn(windows.Handle(staged.File().Fd()), "", windows.DELETE|windows.SYNCHRONIZE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN)
}

// discardStaged deletes the staged file through its own file object and
// closes it.
func discardStaged(_ heldFolder, _ string, staged fileid.Handle) error {
	del, err := reopenForDelete(staged)
	if err == nil {
		err = deleteThrough(del)
		err = errors.Join(err, windows.CloseHandle(del))
	}
	return errors.Join(err, staged.Close())
}

// syncHeld flushes the held folder through a handle opened from it.
func syncHeld(folder heldFolder) error { return flushRemovalParent(folder.h.File()) }
