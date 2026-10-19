package cas

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"

	identity "github.com/openabstractions/abstraction-identity"
)

// ErrChanged reports that SetAside's held entry is absent, valid, or changed
// while it was inspected. Reread the record before deciding what to do next.
var ErrChanged = errors.New("cas: the damaged record changed")

// SetAside renames a damaged regular file under the canonical CAS lock.
// The predicate runs under that lock and must be pure and bounded. It must
// not call CAS. An entry larger than max is damaged without a content read.
// A free name beside path is used, appending -2, -3, and so on on collisions.
// A nonempty name records a completed rename even if closing or syncing the
// file afterwards returns an error.
func SetAside(path string, max int64, damaged func([]byte) bool, now time.Time) (name string, err error) {
	if max <= 0 || max == math.MaxInt64 {
		return "", errors.New("cas: invalid read limit")
	}
	if damaged == nil {
		return "", errors.New("cas: missing damage predicate")
	}
	pl, err := beside(path)
	if err != nil {
		return "", err
	}
	lock, err := lockFileAt(pl)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	parentPath := filepath.Dir(pl.target)
	parent, err := removalParent(context.Background(), parentPath, pl.targetParent)
	if err != nil {
		return "", err
	}
	defer parent.Close()
	if err := verifyRemovalLock(parent, filepath.Base(pl.lock), lock); err != nil {
		return "", err
	}
	leaf := filepath.Base(pl.target)
	var file *os.File
	err = retry(func() error {
		var openErr error
		file, openErr = openMutationRecord(parent.File(), leaf, pl.target)
		return openErr
	})
	if errors.Is(err, fs.ErrNotExist) {
		return "", ErrChanged
	}
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	stamp, info, err := identity.FileStamp(file)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", &os.PathError{Op: "set aside", Path: pl.target, Err: ErrMoved}
	}
	if info.Size() <= max {
		data, err := io.ReadAll(io.LimitReader(file, max))
		if err != nil {
			return "", err
		}
		if !damaged(data) {
			return "", ErrChanged
		}
	}
	prefix := leaf + ".bad-" + now.UTC().Format("20060102T150405.000000000Z")
	for index := 1; ; index++ {
		aside := prefix
		if index > 1 {
			aside += "-" + strconv.Itoa(index)
		}
		targetName := filepath.Join(parentPath, aside)
		err := retry(func() error {
			current, _, err := identity.FileStamp(file)
			if err != nil {
				return err
			}
			if current != stamp {
				return ErrChanged
			}
			return renameAsideRecord(parent.File(), file, leaf, aside, targetName)
		})
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		return targetName, syncAsideParent(parent.File())
	}
}
