//go:build unix

package privatefs

import (
	"os"
	"path/filepath"
	"syscall"
)

// ErrLockBusy is the native non-blocking flock conflict.
const ErrLockBusy = syscall.EWOULDBLOCK

func private(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && info.Mode().Perm()&0077 == 0 &&
		(info.IsDir() || (info.Mode().IsRegular() && stat.Nlink == 1))
}

// CheckDir rejects links and directories accessible to other accounts.
func CheckDir(path string) error {
	info, err := os.Lstat(filepath.Clean(path))
	if err != nil {
		return err
	}
	if !info.IsDir() || !private(info) {
		return errUnsafe
	}
	return nil
}

// CheckFile checks metadata without opening the file. Closing a second
// descriptor can drop a SQLite connection's POSIX locks on this process.
func CheckFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || !private(info) {
		return errUnsafe
	}
	return nil
}

// CheckDatabaseFile does not open a second descriptor on a locked database.
func CheckDatabaseFile(path string) error { return CheckFile(path) }

// MkdirAll creates missing state directories and checks the final directory.
func MkdirAll(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	return CheckDir(path)
}

// Mkdir creates one private directory and never reuses an existing entry.
func Mkdir(path string) error {
	if err := os.Mkdir(path, 0700); err != nil {
		return err
	}
	return CheckDir(path)
}

func openFile(path string, how mode) (*os.File, error) {
	flags := syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	switch how {
	case newFile:
		flags |= os.O_CREATE | os.O_EXCL | os.O_WRONLY
	case lockFile:
		flags |= os.O_CREATE | os.O_RDWR
	}
	f, err := os.OpenFile(path, flags, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !private(info) {
		f.Close()
		return nil, errUnsafe
	}
	return f, nil
}

func lock(f *os.File, exclusive, nonblock bool) error {
	op := syscall.LOCK_SH
	if exclusive {
		op = syscall.LOCK_EX
	}
	if nonblock {
		op |= syscall.LOCK_NB
	}
	return syscall.Flock(int(f.Fd()), op)
}

func replace(temp, path string) error {
	if err := os.Rename(temp, path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
