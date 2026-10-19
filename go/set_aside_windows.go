package cas

import (
	"os"

	"golang.org/x/sys/windows"
)

func renameAsideRecord(dir, file *os.File, _, name, path string) error {
	return renameHeldFile(nil, windows.Handle(file.Fd()), dir, name, file.Name(), path, 0)
}

func syncAsideParent(dir *os.File) error { return flushRemovalParent(dir) }
