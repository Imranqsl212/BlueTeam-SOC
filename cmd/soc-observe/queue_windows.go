package main

import (
	"os"
	"path/filepath"

	"bluesoc/internal/privatefs"
)

// Require an owner-only DACL for the destination directory, lock and queue.
// privatefs uses LockFileEx without waiting and write-through replacement.
func lockQueue(path string) (*os.File, error) {
	if err := privatefs.MkdirAll(filepath.Dir(path)); err != nil {
		return nil, err
	}
	return privatefs.TryLock(path + ".lock")
}

func publishQueue(path string, data []byte) error {
	return privatefs.WriteFile(path, data)
}
