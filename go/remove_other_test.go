//go:build !windows

package cas

import (
	"path/filepath"
	"testing"
)

func TestRemoveMatchesLiteralPOSIXLockLeaf(t *testing.T) {
	path := filepath.Join(t.TempDir(), `record:with\a-backslash`)
	if err := Write(path, nil, []byte("old")); err != nil {
		t.Fatal(err)
	}
	if err := Remove(path, []byte("old")); err != nil {
		t.Fatal(err)
	}
	if data, err := Read(path); err != nil || data != nil {
		t.Fatalf("removed name now reads %q, %v", data, err)
	}
}
