package main

import "golang.org/x/sys/unix"

func moveNew(old, next string) error {
	return unix.RenamexNp(old, next, unix.RENAME_EXCL)
}
