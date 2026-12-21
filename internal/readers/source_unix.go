//go:build darwin || linux

package readers

import (
	"os"
	"path/filepath"
	"syscall"
)

func openSource(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrSourceType
	}
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

func sourcePath(f *os.File) (string, error) {
	canonical, err := filepath.EvalSymlinks(f.Name())
	if err != nil {
		return "", err
	}
	return filepath.Abs(canonical)
}

func sourceIdentity(_ *os.File, info os.FileInfo) (sourceID, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 {
		return sourceID{}, ErrSourceType
	}
	return sourceID{device: uint64(stat.Dev), inode: uint64(stat.Ino)}, nil
}
