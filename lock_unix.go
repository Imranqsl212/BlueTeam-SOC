//go:build unix

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// The guided launcher owns the whole home, including the receiver. A second
// process must not bootstrap or restore that directory on another port.
func lockLiteHome(db string) (*os.File, error) {
	root, err := os.Open(filepath.Dir(db))
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(root.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		root.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.New("another Blue SOC instance is using this home. Stop it first or use a separate -home directory")
		}
		return nil, fmt.Errorf("cannot lock this home. Choose a private local filesystem with advisory locking: %w", err)
	}
	return root, nil
}
