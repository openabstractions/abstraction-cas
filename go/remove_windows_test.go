package cas

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestRemoveWhileWindowsReaderSharesDelete(t *testing.T) {
	for _, sharing := range []struct {
		name  string
		flags uint32
	}{
		{"share-delete", windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE},
		{"hold-delete", windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE},
	} {
		t.Run(sharing.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "record")
			base := []byte("original")
			if err := Write(path, nil, base); err != nil {
				t.Fatal(err)
			}
			name, err := windows.UTF16PtrFromString(path)
			if err != nil {
				t.Fatal(err)
			}
			handle, err := windows.CreateFile(name, windows.GENERIC_READ, sharing.flags, nil, windows.OPEN_EXISTING, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			opened := os.NewFile(uintptr(handle), path)
			defer opened.Close()
			err = Remove(path, base)
			if sharing.flags&windows.FILE_SHARE_DELETE != 0 {
				if err != nil {
					t.Fatal(err)
				}
				if data, err := Read(path); err != nil || data != nil {
					t.Fatalf("removed name now reads %q, %v", data, err)
				}
			} else {
				if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
					t.Fatalf("held file answered %v", err)
				}
				if data, err := Read(path); err != nil || string(data) != string(base) {
					t.Fatalf("refused removal changed data: %q, %v", data, err)
				}
			}
			if data, err := io.ReadAll(opened); err != nil || string(data) != string(base) {
				t.Fatalf("held reader lost its original data: %q, %v", data, err)
			}
		})
	}
}

func TestRemovePreservesWindowsPhysicalParentSpelling(t *testing.T) {
	root := t.TempDir()
	physical := `\\?\` + root + `\x.`
	if err := os.Mkdir(physical, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(physical) })
	normal := filepath.Join(root, "x")
	if err := os.Mkdir(normal, 0o700); err != nil {
		t.Fatal(err)
	}
	decoy := filepath.Join(normal, "record")
	if err := os.WriteFile(decoy, []byte("decoy"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(physical, "record")
	if err := Write(path, nil, []byte("physical")); err != nil {
		t.Fatal(err)
	}
	if err := Remove(path, []byte("physical")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("physical data entry still answers: %v", err)
	}
	if data, err := os.ReadFile(decoy); err != nil || string(data) != "decoy" {
		t.Fatalf("decoy changed: %q, %v", data, err)
	}
}
