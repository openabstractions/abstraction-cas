//go:build darwin || linux

package cas

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	identity "github.com/openabstractions/abstraction-identity"
)

// shareSpelling marks dir as a network volume for identity.LocalPath, as a
// network file system on Linux or a volume without MNT_LOCAL on macOS reads.
func shareSpelling(t *testing.T, dir string) string {
	t.Helper()
	t.Cleanup(identity.TreatVolumeAsNetwork(dir))
	return dir
}

// A lock on a volume that does not say whether it is local answers
// unavailable with reason volume:not_answering, never "not on a local drive".
func TestCASLockAnswersUnavailableWhenTheVolumeIsSlow(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(identity.TreatVolumeAsNotAnswering(dir))
	err := Write(filepath.Join(dir, "record"), nil, []byte("v"))
	var unavailable *UnavailableError
	if !errors.As(err, &unavailable) || unavailable.Reason != ReasonVolumeNotAnswering {
		t.Fatalf("Write on a volume that does not answer = %v, want unavailable %s", err, ReasonVolumeNotAnswering)
	}
	if errors.Is(err, identity.ErrNotLocalPath) || !errors.Is(err, identity.ErrLocalityUnknown) {
		t.Fatalf("Write on a volume that does not answer = %v, want locality unknown only", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "record")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("the record was written: %v", statErr)
	}
}

// A change with no context of its own ends at the default call time on a
// volume that does not answer, and answers unavailable.
func TestCASChangeWithNoContextEndsAtTheDefaultCallTime(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(identity.TreatVolumeAsNotAnswering(dir))
	err := ChangeLimit(filepath.Join(dir, "record"), 64, func(cur []byte) ([]byte, error) { return []byte("v"), nil })
	var unavailable *UnavailableError
	if !errors.As(err, &unavailable) || unavailable.Reason != ReasonVolumeNotAnswering {
		t.Fatalf("ChangeLimit on a volume that does not answer = %v, want unavailable %s", err, ReasonVolumeNotAnswering)
	}
}
