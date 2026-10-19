//go:build !windows && !linux && !darwin

package cas

import (
	"errors"
	"os"

	"github.com/openabstractions/abstraction-identity/fileid"
)

// The held form has no descriptor walk on this platform: admission refuses.

type leafMode int

const (
	leafRead leafMode = iota
	leafMutate
	leafLock
	leafCreateLock
)

func heldParentRule(fileid.Handle) (error, error) { return nil, errors.ErrUnsupported }

func openHeldLeaf(heldFolder, string, leafMode) (*os.File, error) { return nil, errors.ErrUnsupported }

func leafRule(fileid.Handle, bool) error { return errors.ErrUnsupported }

func heldLockNamed(heldFolder, string, *os.File) (bool, error) { return false, errors.ErrUnsupported }

func replaceAllowed(heldFolder) error { return errors.ErrUnsupported }

func removeHeld(heldFolder, string, fileid.Handle) error { return errors.ErrUnsupported }

func putHeld(heldFolder, string, string, fileid.Handle, fileid.Handle) error {
	return errors.ErrUnsupported
}

func discardStaged(_ heldFolder, _ string, staged fileid.Handle) error { return staged.Close() }

func syncHeld(heldFolder) error { return errors.ErrUnsupported }
