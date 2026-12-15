package cas

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A folder replaced after the write resolved it is refused: nothing lands
// in the replacement, and the moved folder keeps its old value.
func TestWriteRefusesAFolderReplacedAfterItsWalk(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "records")
	p := filepath.Join(dir, "rec.json")
	if err := Write(p, nil, []byte("old")); err != nil {
		t.Fatal(err)
	}
	pl, err := beside(p)
	if err != nil {
		t.Fatal(err)
	}
	tmp, err := stageIn(pl.stage, filepath.Base(pl.target), []byte("new"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := renameInFolder(pl, tmp); !errors.Is(err, ErrMoved) {
		t.Fatalf("rename into a replaced folder answered %v, want ErrMoved", err)
	}
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the replacement folder holds a value: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "moved", "rec.json")); string(got) != "old" {
		t.Fatalf("the moved folder holds %q", got)
	}
}
