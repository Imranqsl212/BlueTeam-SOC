package fleet

import "golang.org/x/sys/unix"

func publishLegacy(stage, dest string) error {
	return unix.RenamexNp(stage, dest, unix.RENAME_EXCL)
}
