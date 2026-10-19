package cas

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/openabstractions/abstraction-identity/fileid"
)

// removeAt runs under the lock shared with the existing writers. Bind both
// names to the physical placement and confirm the acquired lock is the one
// still named there before comparing and removing the data entry.
func removeAt(ctx context.Context, pl placed, held *os.File, base []byte) error {
	if pl.targetParent.IsZero() && base != nil {
		// A Placement may admit a missing parent before taking its lock.
		// A file that appeared there was not in the admitted placement.
		return ErrMoved
	}
	parent, err := removalParent(ctx, filepath.Dir(pl.target), pl.targetParent)
	if err != nil {
		return err
	}
	defer parent.Close()
	lockParent := parent
	if !parent.FileID().Equal(pl.lockParent) {
		lockParent, err = removalParent(ctx, filepath.Dir(pl.lock), pl.lockParent)
		if err != nil {
			return err
		}
		defer lockParent.Close()
	}
	if err := verifyRemovalLock(lockParent, filepath.Base(pl.lock), held); err != nil {
		return err
	}
	return removeRecord(ctx, parent.File(), filepath.Base(pl.target), pl.target, base)
}

func removalParent(ctx context.Context, path string, expected fileid.FileID) (fileid.Handle, error) {
	h, err := fileid.Open(ctx, fileid.Self, path, fileid.Options{Read: true})
	if errors.Is(err, fs.ErrNotExist) {
		return fileid.Handle{}, ErrMoved
	}
	if err != nil {
		return fileid.Handle{}, err
	}
	if !h.FileID().IsDir() || (!expected.IsZero() && !h.FileID().Equal(expected)) {
		return fileid.Handle{}, errors.Join(ErrMoved, h.Close())
	}
	return h, nil
}

func matchRemovalValue(ctx context.Context, file *os.File, base []byte) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if base == nil || !info.Mode().IsRegular() || info.Size() != int64(len(base)) {
		return ErrMoved
	}
	cur, err := io.ReadAll(io.LimitReader(file, int64(len(base))))
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !same(cur, base) {
		return ErrMoved
	}
	return nil
}

func absentRemoval(ctx context.Context, base []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if base != nil {
		return ErrMoved
	}
	return nil
}
