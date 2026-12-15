package cas

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/openabstractions/abstraction-identity/fileid"
)

// The held form (CAS-L3) changes a record in a folder the caller holds open.
// Every name opens relative to the held handle and follows no link: the lock
// <name>.lock, the record, the staged file, the rename and the cleanup. The
// lock is the one a pathname writer of that folder and leaf takes (CAS-L1),
// so pathname writers and held writers exclude each other.

// ReadLimitAt is ReadLimitContext of name in the folder parent holds.
func ReadLimitAt(ctx context.Context, parent fileid.Handle, name string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 || maxBytes == math.MaxInt64 {
		return nil, errors.New("cas: invalid read limit")
	}
	folder, err := admitHeld(ctx, parent, name)
	if err != nil {
		return nil, err
	}
	rec, cur, err := readHeld(ctx, folder, name, maxBytes, false)
	if err != nil {
		return nil, err
	}
	return cur, rec.Close()
}

// ChangeLimitAt is ChangeLimitContext of name in the folder parent holds.
// WithCommitCheck applies to it unchanged.
func ChangeLimitAt(ctx context.Context, parent fileid.Handle, name string, maxBytes int64, edit func([]byte) ([]byte, error)) error {
	if maxBytes <= 0 || maxBytes == math.MaxInt64 {
		return errors.New("cas: invalid read limit")
	}
	folder, err := admitHeld(ctx, parent, name)
	if err != nil {
		return err
	}
	lock, err := lockHeld(ctx, folder, name+".lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	rec, cur, err := readHeld(ctx, folder, name, maxBytes, true)
	if err != nil {
		return err
	}
	defer rec.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	next, err := edit(cur)
	if err == Delete && next == nil {
		if cur == nil {
			return absentRemoval(ctx, nil)
		}
		if err := checkCommit(ctx); err != nil {
			return err
		}
		return removeHeld(folder, name, rec)
	}
	if err != nil {
		return err
	}
	if int64(len(next)) > maxBytes {
		return ErrTooLarge
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if same(cur, next) {
		return nil
	}
	if next == nil {
		return ErrNoValue
	}
	if cur != nil {
		if err := replaceAllowed(folder); err != nil {
			return err
		}
	}
	return commitHeld(ctx, folder, name, rec, next)
}

// heldFolder is an admitted held parent. shared, when set, says why accounts
// other than the caller's may change its entries: on POSIX a sticky folder
// group or others may write, on Windows a folder CheckOwnNamespace refuses.
type heldFolder struct {
	h      fileid.Handle
	shared error
}

func (f heldFolder) path(name string) string { return filepath.Join(f.h.FileID().Path(), name) }

// admitHeld checks the held parent once per call: a folder (a zero handle is
// fileid.ErrNoFile), a leaf name SafeName accepts, a local volume read
// through the handle (CAS-L2 by fileid.LocalHandle), and the platform's
// parent rule.
func admitHeld(ctx context.Context, parent fileid.Handle, name string) (heldFolder, error) {
	if parent.File() == nil || parent.FileID().IsZero() {
		return heldFolder{}, fileid.ErrNoFile
	}
	if err := ctx.Err(); err != nil {
		return heldFolder{}, err
	}
	if !parent.FileID().IsDir() {
		return heldFolder{}, fmt.Errorf("cas: %s is not a folder", parent.FileID().Path())
	}
	if err := fileid.SafeName(name); err != nil {
		return heldFolder{}, err
	}
	if err := fileid.LocalHandle(ctx, parent); err != nil {
		return heldFolder{}, oneHost(err)
	}
	shared, err := heldParentRule(parent)
	if err != nil {
		return heldFolder{}, err
	}
	return heldFolder{h: parent, shared: shared}, nil
}

// oneHost maps identity's locality answers: a path off this host's local
// volumes is refused as one the lock cannot hold, and a volume that has not
// yet said whether it is local answers an *UnavailableError the caller can
// retry.
func oneHost(err error) error {
	var unknown *fileid.LocalityUnknownError
	if errors.As(err, &unknown) {
		log.Printf("cas: the volume at %s did not say whether it is local within the caller's %v; the write can be tried again", unknown.Mount, unknown.Waited.Round(time.Millisecond))
		return &UnavailableError{Reason: ReasonVolumeNotAnswering, Err: err}
	}
	if errors.Is(err, fileid.ErrNotLocalPath) {
		return fmt.Errorf("cas: the lock holds within one host: %w", err)
	}
	return err
}

// ReasonVolumeNotAnswering is the reason of an UnavailableError for a volume
// that did not say whether it is local in the caller's time.
const ReasonVolumeNotAnswering = "volume:not_answering"

// UnavailableError answers a lock or write that cannot go ahead now and can
// be tried again. Reason names why; Err is the cause.
type UnavailableError struct {
	Reason string
	Err    error
}

func (e *UnavailableError) Error() string {
	return "cas: unavailable (" + e.Reason + "): " + e.Err.Error()
}

// Unwrap is the cause.
func (e *UnavailableError) Unwrap() error { return e.Err }

// admitLeaf turns a lock or record f, opened relative to the held folder,
// into a Handle before anything acts on it: FromFile admits its volume
// through the descriptor and refuses a link object, and LocalHandle judges a
// file mounted at the leaf by its own volume (CAS-LOCAL-HANDLE ruling 10).
// The leaf must be a regular file with one name, the name the folder holds
// it under; an existing leaf must also pass the platform's owner rule. f is
// closed; the Handle owns a duplicate.
func admitLeaf(ctx context.Context, f *os.File, name string, existing bool) (fileid.Handle, error) {
	h, err := fileid.FromFile(ctx, f)
	//unchecked: the Handle holds its own duplicate; this close releases only the raw open
	f.Close()
	if err != nil {
		return fileid.Handle{}, oneHost(err)
	}
	refuse := func(err error) (fileid.Handle, error) { return fileid.Handle{}, errors.Join(err, h.Close()) }
	if err := fileid.LocalHandle(ctx, h); err != nil {
		return refuse(oneHost(err))
	}
	if err := leafRule(h, existing); err != nil {
		return refuse(err)
	}
	if h.FileID().Links() != 1 {
		return refuse(fmt.Errorf("%w: %s has %d names", fileid.ErrLink, h.FileID().Path(), h.FileID().Links()))
	}
	if held := filepath.Base(h.FileID().Path()); held != name {
		return refuse(fmt.Errorf("%w: the folder holds %q as %q", fileid.ErrUnsafeName, name, held))
	}
	return h, nil
}

// lockHeld takes the exclusive lock in the held folder, creating the lock
// file exclusively first. An existing lock is opened without following a
// link and admitted before it is locked. The caller's deadline bounds the
// wait.
func lockHeld(ctx context.Context, folder heldFolder, name string) (*os.File, error) {
	return acquire(ctx, false, lockFile{
		open: func() (*os.File, error) {
			for range maxLockReopens {
				f, err := openRetrying(ctx, func() (*os.File, error) { return openHeldLeaf(folder, name, leafCreateLock) })
				if err == nil {
					h, err := admitLeaf(ctx, f, name, false)
					return h.File(), err
				}
				if !errors.Is(err, fs.ErrExist) {
					return nil, err
				}
				f, err = openRetrying(ctx, func() (*os.File, error) { return openHeldLeaf(folder, name, leafLock) })
				if errors.Is(err, fs.ErrNotExist) {
					continue // removed by its holder between the two opens
				}
				if err != nil {
					return nil, err
				}
				h, err := admitLeaf(ctx, f, name, true)
				return h.File(), err
			}
			return nil, errLockFileMoving
		},
		named: func(f *os.File) (bool, error) { return heldLockNamed(folder, name, f) },
	})
}

// readHeld opens the record relative to the held folder and reads it within
// maxBytes. An absent record answers a zero Handle and nil bytes. Under the
// lock (mutate) the record is opened for the removal and the last look the
// change may make.
func readHeld(ctx context.Context, folder heldFolder, name string, maxBytes int64, mutate bool) (fileid.Handle, []byte, error) {
	mode := leafRead
	if mutate {
		mode = leafMutate
	}
	f, err := openRetrying(ctx, func() (*os.File, error) { return openHeldLeaf(folder, name, mode) })
	if errors.Is(err, fs.ErrNotExist) {
		return fileid.Handle{}, nil, nil
	}
	if err != nil {
		return fileid.Handle{}, nil, err
	}
	h, err := admitLeaf(ctx, f, name, true)
	if err != nil {
		return fileid.Handle{}, nil, err
	}
	size := int64(0)
	if info, statErr := h.File().Stat(); statErr == nil {
		size = info.Size()
	}
	data, err := readBounded(ctx, h.File(), size, maxBytes)
	if err != nil {
		return fileid.Handle{}, nil, errors.Join(err, h.Close())
	}
	if data == nil {
		data = []byte{}
	}
	return h, data, nil
}

// commitHeld stages data in the held folder and puts it at name: over the
// compared record rec, or exclusively when rec is zero. Staging, flush and
// replace order are those of ChangeLimitContext.
func commitHeld(ctx context.Context, folder heldFolder, name string, rec fileid.Handle, data []byte) error {
	staged, tmp, err := stageHeld(folder, name, data)
	if err != nil {
		return err
	}
	if afterStage != nil {
		afterStage(folder.path(tmp))
	}
	err = ctx.Err()
	if err == nil {
		err = checkCommit(ctx)
	}
	if err == nil {
		err = putHeld(folder, name, tmp, staged, rec)
	}
	var keep keepStaged
	if errors.As(err, &keep) {
		return errors.Join(err, staged.Close())
	}
	if err != nil {
		return errors.Join(err, discardStaged(folder, tmp, staged))
	}
	return errors.Join(staged.Close(), syncHeld(folder))
}

// keepStaged marks a failure after which the staged name holds another
// entry than the staged file, so the cleanup only closes the staged file.
type keepStaged struct{ error }

func (e keepStaged) Unwrap() error { return e.error }

// stageHeld creates <name>.<unique>.tmp exclusively in the held folder, the
// name Sweep removes after a killed writer, and writes and flushes data.
func stageHeld(folder heldFolder, name string, data []byte) (fileid.Handle, string, error) {
	for range 100 {
		tmp := name + "." + strconv.FormatUint(rand.Uint64(), 36) + ".tmp"
		staged, err := fileid.CreateExclusive(folder.h, tmp)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return fileid.Handle{}, "", err
		}
		_, err = staged.File().Write(data)
		if err == nil {
			err = staged.File().Sync()
		}
		if err != nil {
			return fileid.Handle{}, "", errors.Join(err, discardStaged(folder, tmp, staged))
		}
		return staged, tmp, nil
	}
	return fileid.Handle{}, "", fmt.Errorf("cas: no free staging name beside %s", folder.path(name))
}

// betweenLastLookAndRename, when set, runs between the last look at the
// record's entry and the final rename; tests change the entry there.
var betweenLastLookAndRename func(path string)
