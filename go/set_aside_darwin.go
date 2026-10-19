package cas

import "golang.org/x/sys/unix"

func renameAsideExclusive(dir int, from, to string) error {
	return unix.RenameatxNp(dir, from, dir, to, unix.RENAME_EXCL)
}
