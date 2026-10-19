package cas

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"syscall"
	"unsafe"

	"github.com/openabstractions/abstraction-identity/fileid"
	"golang.org/x/sys/windows"
)

func verifyRemovalLock(parent fileid.Handle, name string, lock *os.File) error {
	current, err := parent.Beneath(name, fileid.Options{})
	if errors.Is(err, fs.ErrNotExist) {
		return ErrMoved
	}
	if err != nil {
		return err
	}
	defer current.Close()
	holding, err := fileid.FileKeyOf(lock)
	if err != nil {
		return err
	}
	if holding != current.FileID().Key() || current.FileID().IsDir() {
		return ErrMoved
	}
	return nil
}

func removeRecord(ctx context.Context, dir *os.File, name, path string, base []byte) error {
	f, err := openMutationRecord(dir, name, path)
	if errors.Is(err, fs.ErrNotExist) {
		return absentRemoval(ctx, base)
	}
	if err != nil {
		return err
	}
	if err := matchRemovalValue(ctx, f, base); err != nil {
		return errors.Join(err, f.Close())
	}
	if err := checkCommit(ctx); err != nil {
		return errors.Join(err, f.Close())
	}
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS | windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE)
	err = windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileDispositionInfoEx, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)))
	closeErr := f.Close()
	if err != nil {
		return errors.Join(removePathError(path, err), closeErr)
	}
	return errors.Join(closeErr, flushRemovalParent(dir))
}

func openMutationRecord(dir *os.File, name, path string) (*os.File, error) {
	wide, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{Length: uint32(unsafe.Sizeof(windows.OBJECT_ATTRIBUTES{})),
		RootDirectory: windows.Handle(dir.Fd()), ObjectName: wide}
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	// This handle admits both the comparison and the mutation.
	// Its sharing excludes mutation and replacement while both take place.
	err = windows.NtCreateFile(&handle, windows.GENERIC_READ|windows.DELETE|windows.SYNCHRONIZE, &attrs,
		&status, nil, 0, windows.FILE_SHARE_READ, windows.FILE_OPEN,
		windows.FILE_NON_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		if status, ok := err.(windows.NTStatus); ok {
			err = status.Errno()
		}
		return nil, &os.PathError{Op: "open CAS record for mutation", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(handle), path)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_DEVICE) != 0 {
		return nil, errors.Join(ErrMoved, f.Close())
	}
	return f, nil
}

func removePathError(path string, err error) error {
	if status, ok := err.(windows.NTStatus); ok {
		err = status.Errno()
	}
	return &os.PathError{Op: "remove", Path: path, Err: err}
}

func flushRemovalParent(dir *os.File) error {
	name, err := windows.NewNTUnicodeString("")
	if err != nil {
		return err
	}
	attrs := windows.OBJECT_ATTRIBUTES{Length: uint32(unsafe.Sizeof(windows.OBJECT_ATTRIBUTES{})),
		RootDirectory: windows.Handle(dir.Fd()), ObjectName: name}
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&handle, windows.FILE_WRITE_DATA|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE,
		&attrs, &status, nil, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return &os.PathError{Op: "open directory for flush", Path: dir.Name(), Err: err}
	}
	err = flushDirectoryBuffers(syscall.Handle(handle))
	if dirFlushUnsupported(err) {
		err = nil
	}
	return errors.Join(err, windows.CloseHandle(handle))
}
