//go:build unix

package privatefs

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestUnixSharedFlockInterop(t *testing.T) {
	path := filepath.Join(privateDir(t), "lease")
	first, err := TryLockShared(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	native, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer native.Close()
	take := func(mode int) error {
		return syscall.Flock(int(native.Fd()), mode|syscall.LOCK_NB)
	}
	if err := take(syscall.LOCK_SH); err != nil {
		t.Fatal("native reader could not share the lock", err)
	}
	if err := take(syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if err := take(syscall.LOCK_EX); !errors.Is(err, ErrLockBusy) {
		t.Fatal("native writer did not see the reader", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := take(syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if reader, err := TryLockShared(path); err == nil {
		reader.Close()
		t.Fatal("reader ignored an exclusive native lock")
	} else if !errors.Is(err, ErrLockBusy) {
		t.Fatal("expected native contention", err)
	}
}

func TestRefuseSymlinksFIFOsAndPublicFiles(t *testing.T) {
	dir := privateDir(t)
	target := filepath.Join(dir, "target")
	if err := WriteFile(target, []byte("synthetic")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	public := filepath.Join(dir, "other")
	if err := WriteFile(public, []byte("public")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(public, 0644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{link, fifo, public} {
		if _, err := ReadFile(path, 16); err == nil {
			t.Fatal("unsafe read")
		}
		if err := WriteFile(path, []byte("changed")); err == nil {
			t.Fatal("unsafe replacement")
		}
		if lock, err := TryLock(path); err == nil {
			lock.Close()
			t.Fatal("unsafe lock")
		}
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if MkdirAll(dir) == nil || WriteFile(target, []byte("changed")) == nil {
		t.Fatal("wrote to a shared folder")
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "synthetic" {
		t.Fatal("modified original")
	}
}
