//go:build darwin || linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"bluesoc/internal/privatefs"
)

// Existing Unix queues may live in a shared parent. Keep the file and its
// separate advisory lock private without changing the parent's permissions.
func lockQueue(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	name := path + ".lock"
	f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("expected a regular queue lock")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	current, err := os.Lstat(name)
	if err != nil || !os.SameFile(info, current) || privatefs.CheckFile(name) != nil {
		f.Close()
		return nil, errors.New("expected a private, stable queue lock")
	}
	return f, nil
}

func publishQueue(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".soc-observe-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = privatefs.CheckFile(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	// Persist the new directory entry. On error, a retry recognizes the
	// exact published sample as a duplicate.
	return syncDirectory(dir)
}

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
