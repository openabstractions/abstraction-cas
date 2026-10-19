package cas

import "golang.org/x/sys/unix"

func renameAsideExclusive(dir int, from, to string) error {
	return unix.Renameat2(dir, from, dir, to, unix.RENAME_NOREPLACE)
}
