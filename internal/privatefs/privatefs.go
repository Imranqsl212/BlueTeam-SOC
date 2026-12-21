// Package privatefs confines Fleet credentials, locks and queue files to the
// current account. Writes require an existing private directory. A grant may
// also be read from a shared directory if the opened file itself is private.
package privatefs

import (
	"crypto/rand"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
)

// SQLiteURI encodes literal filename characters and keeps a Windows
// drive letter in the path, never in a URI authority.
func SQLiteURI(abs string) string {
	path := filepath.ToSlash(abs)
	if filepath.VolumeName(abs) != "" && len(path) > 1 && path[1] == ':' {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

var errUnsafe = errors.New("expected private state owned exclusively by this account")

// OpenRead verifies that the opened handle is a private regular file.
func OpenRead(path string) (*os.File, error) { return openFile(path, readOnly) }

// ReadFile checks the opened file before reading any bytes. It rejects links,
// non-regular files, and files that grow beyond the limit during the read.
func ReadFile(path string, limit int64) ([]byte, error) {
	f, err := openFile(path, readOnly)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() > limit || limit < 0 {
		return nil, errors.New("invalid private file size")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New("cannot read bounded private file")
	}
	return data, nil
}

// WriteFile synchronizes a new private file and replaces the old one in its
// own directory. Refuse to replace a link, device or non-private destination.
func WriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := CheckDir(dir); err != nil {
		return err
	}
	if err := CheckFile(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	temp := filepath.Join(dir, ".pending-"+rand.Text())
	f, err := openFile(temp, newFile)
	if err != nil {
		return err
	}
	defer os.Remove(temp)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return replace(temp, path)
}

type mode uint8

const (
	readOnly mode = iota
	newFile
	lockFile
)

// Lock waits for a shared or exclusive advisory lock. Close releases it.
func Lock(path string, exclusive bool) (*os.File, error) {
	return acquire(path, exclusive, false)
}

// TryLock returns an exclusive lock or fails immediately. Close releases it.
func TryLock(path string) (*os.File, error) {
	return acquire(path, true, true)
}

// TryLockShared allows concurrent readers but fails immediately if an
// exclusive lock is held. Close releases it. Both TryLock functions preserve
// the native ErrLockBusy so callers can distinguish unsafe files from contention.
func TryLockShared(path string) (*os.File, error) {
	return acquire(path, false, true)
}

func acquire(path string, exclusive, nonblock bool) (*os.File, error) {
	if err := CheckDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	f, err := openFile(path, lockFile)
	if err != nil {
		return nil, err
	}
	if err := lock(f, exclusive, nonblock); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// WriterBusy probes an existing lock without creating a file or waiting.
// Inconclusive probes are treated as a possible concurrent writer.
func WriterBusy(path string) bool {
	f, err := openFile(path, readOnly)
	if err != nil {
		return !os.IsNotExist(err)
	}
	defer f.Close()
	return lock(f, false, true) != nil
}
