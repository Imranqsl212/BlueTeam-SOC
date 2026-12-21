package privatefs

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateLockReaderLifetime(t *testing.T) {
	path := filepath.Join(privateDir(t), "lifetime.lock")
	first, err := TryLockShared(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := TryLockShared(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	excluded := func(take func(string) (*os.File, error)) {
		t.Helper()
		f, err := take(path)
		if f != nil {
			f.Close()
			t.Fatal("incompatible lock granted")
		}
		if !errors.Is(err, ErrLockBusy) {
			t.Fatal("expected native lock contention", err)
		}
	}
	excluded(TryLock)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	excluded(TryLock)
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	exclusive, err := TryLock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer exclusive.Close()
	excluded(TryLockShared)
	excluded(TryLock)
}

func privateDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "test", "state")
	for i := 0; i < 2; i++ {
		if err := MkdirAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := CheckDir(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPrivateReplacementWithAnOpenReader(t *testing.T) {
	dir := privateDir(t)
	path := filepath.Join(dir, "receipt")
	if _, err := ReadFile(path, 16); !os.IsNotExist(err) {
		t.Fatal("missing file identity lost", err)
	}
	if err := WriteFile(path, []byte("before")); err != nil {
		t.Fatal(err)
	}
	old, err := openFile(path, readOnly)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if err := WriteFile(path, []byte("after")); err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(old); err != nil || string(b) != "before" {
		t.Fatal("replaced an open file in place", err)
	}
	if b, err := ReadFile(path, 5); err != nil || string(b) != "after" {
		t.Fatal("wrong new file", err)
	}
	if _, err := ReadFile(path, 4); err == nil {
		t.Fatal("read past size bound")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "receipt" {
		t.Fatal("unexpected files after replacement", err)
	}
}

func TestPrivateLocksExcludeWriters(t *testing.T) {
	path := filepath.Join(privateDir(t), "lock")
	if WriterBusy(path) {
		t.Fatal("missing lock considered busy")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("inspection created a lock")
	}
	held, err := TryLock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if !WriterBusy(path) {
		t.Fatal("missed exclusive writer")
	}
	if other, err := TryLock(path); err == nil {
		other.Close()
		t.Fatal("concurrent exclusive locks")
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	shared, err := Lock(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer shared.Close()
	if WriterBusy(path) {
		t.Fatal("shared readers blocked each other")
	}
	if other, err := TryLock(path); err == nil {
		other.Close()
		t.Fatal("shared lock did not exclude writer")
	}
}

func TestRejectHardlinksAndDirectories(t *testing.T) {
	dir := privateDir(t)
	original := filepath.Join(dir, "original")
	if err := WriteFile(original, []byte("synthetic")); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Link(original, alias); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{original, alias, dir} {
		if err := CheckFile(p); err == nil {
			t.Fatal("accepted invalid file")
		}
		if _, err := ReadFile(p, 16); err == nil {
			t.Fatal("unsafe read")
		}
		if err := WriteFile(p, []byte("changed")); err == nil {
			t.Fatal("unsafe replacement")
		}
		if lock, err := TryLock(p); err == nil {
			lock.Close()
			t.Fatal("unsafe lock")
		}
	}
	if b, err := os.ReadFile(original); err != nil || string(b) != "synthetic" {
		t.Fatal("modified original")
	}
}
