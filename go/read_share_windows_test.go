package cas

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

// A CAS read shares delete: a writer replaces the record while the read
// holds it, and the read keeps the previous contents.
func TestReadHoldDoesNotBlockReplace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "record.json")
	if err := Write(path, nil, []byte("old")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, bounded := range []bool{false, true} {
		held, err := openRecord(root, path, bounded)
		if err != nil {
			t.Fatal(err)
		}
		before, err := Read(path)
		if err != nil {
			t.Fatal(err)
		}
		next := append([]byte("new-"), before...)
		if err := Write(path, before, next); err != nil {
			t.Fatalf("replace while a read (bounded %v) holds the record: %v", bounded, err)
		}
		if got, err := io.ReadAll(held); err != nil || string(got) != string(before) {
			t.Fatalf("held read %q, %v; want %q", got, err, before)
		}
		held.Close()
		if got, err := Read(path); err != nil || string(got) != string(next) {
			t.Fatalf("record %q, %v; want %q", got, err, next)
		}
	}
}
