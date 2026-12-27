package servicevps

import (
	"errors"
	"os"
	"path/filepath"
)

type reviewHome struct {
	root, cache, translator os.FileInfo
}

// The list-only control and the CLI must leave the same runtime directories.
// The sample itself is checked by the CLI exercise. No cache files are allowed.
func inspectReviewHome(path, sample string, translated bool) (reviewHome, error) {
	var h reviewHome
	invalid := errors.New("unexpected private review directory or contents")
	directory := func(path string) (os.FileInfo, error) {
		entry, err := os.Lstat(path)
		if err != nil || entry.Mode() != os.ModeDir|0700 {
			return nil, invalid
		}
		return entry, nil
	}
	var err error
	if h.root, err = directory(path); err != nil {
		return h, err
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return h, invalid
	}
	found := false
	for _, entry := range entries {
		if sample != "" && entry.Name() == sample {
			if _, err = directory(filepath.Join(path, sample)); err != nil {
				return h, err
			}
			found = true
			continue
		}
		if !translated || entry.Name() != ".cache" {
			return h, invalid
		}
		cache := filepath.Join(path, ".cache")
		if h.cache, err = directory(cache); err != nil {
			return h, err
		}
		children, err := os.ReadDir(cache)
		if err != nil || len(children) != 1 || children[0].Name() != "rosetta" {
			return h, invalid
		}
		runtimeDir := filepath.Join(cache, "rosetta")
		if h.translator, err = directory(runtimeDir); err != nil {
			return h, err
		}
		children, err = os.ReadDir(runtimeDir)
		if err != nil || len(children) != 0 {
			return h, invalid
		}
	}
	if sample != "" && !found {
		return h, invalid
	}
	return h, nil
}

func (before reviewHome) unchanged(path, sample string) bool {
	after, err := inspectReviewHome(path, sample, before.cache != nil)
	if err != nil || !os.SameFile(before.root, after.root) {
		return false
	}
	return before.cache == nil || after.cache != nil && os.SameFile(before.cache, after.cache) &&
		os.SameFile(before.translator, after.translator)
}
