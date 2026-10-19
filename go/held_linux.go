package cas

import (
	"errors"
	"fmt"
	"os"

	"github.com/openabstractions/abstraction-identity/fileid"
	"golang.org/x/sys/unix"
)

// exchangeHeld replaces a present record with renameat2(RENAME_EXCHANGE)
// after the last look, then checks the displaced entry, now at tmp, against
// the compared record. On a difference it exchanges back and answers
// ErrMoved (CAS-POSIX-ENTRY ruling 3). A file system that refuses the flag
// answers false, and the caller uses the plain rename.
func exchangeHeld(folder heldFolder, name, tmp string, rec fileid.Handle) (bool, error) {
	if err := lastLook(folder, name, rec); err != nil {
		return true, err
	}
	if betweenLastLookAndRename != nil {
		betweenLastLookAndRename(folder.path(name))
	}
	dir := int(folder.h.File().Fd())
	err := unix.Renameat2(dir, tmp, dir, name, unix.RENAME_EXCHANGE)
	if flagRefused(err) {
		logFlagRefused("an exchange rename", err)
		return false, nil
	}
	if err != nil {
		return true, &os.LinkError{Op: "exchange", Old: folder.path(tmp), New: folder.path(name), Err: err}
	}
	var displaced unix.Stat_t
	if err := unix.Fstatat(dir, tmp, &displaced, unix.AT_SYMLINK_NOFOLLOW); err == nil && sameEntry(rec, &displaced) {
		//unchecked: the record is replaced; a displaced file left under the staged name is one Sweep removes
		unix.Unlinkat(dir, tmp, 0)
		return true, nil
	}
	if err := unix.Renameat2(dir, tmp, dir, name, unix.RENAME_EXCHANGE); err != nil {
		// The staged name now holds the swapped-in entry: keep it.
		return true, keepStaged{errors.Join(ErrMoved, fmt.Errorf("cas: exchanging %s back: %w", folder.path(name), err))}
	}
	return true, ErrMoved
}
