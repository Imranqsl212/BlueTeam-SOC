package main

import (
	"fmt"
	"os"
	"path/filepath"

	"bluesoc/internal/privatefs"
)

func lockLiteHome(db string) (*os.File, error) {
	lock, err := privatefs.TryLock(filepath.Join(filepath.Dir(db), ".bluesoc-home.lock"))
	if err != nil {
		return nil, fmt.Errorf("cannot lock private home, check permissions and other instances: %w", err)
	}
	return lock, nil
}
