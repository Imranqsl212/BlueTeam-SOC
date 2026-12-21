//go:build darwin || linux

package wincollector

import (
	"os"
	"path/filepath"
)

// The platform-neutral fixture harness runs on Unix without a live probe.
func finalName(f *os.File) (string, error) {
	path, err := filepath.Abs(f.Name())
	if err != nil {
		return "", errWatch
	}
	return filepath.EvalSymlinks(path)
}
