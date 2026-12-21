package fleet

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"bluesoc/internal/privatefs"
)

func TestReceiverLifetime(t *testing.T) {
	dir := testDir(t)
	first, err := AcquireReceiver(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	// A fresh service owns its lease before creating the transaction lock.
	requireError(t, ExportLegacy(dir, testDir(t)), ErrRegistryBusy)
	m := openIndexTest(t, first.Dir(), nil)
	second, err := AcquireReceiver(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	mustGrant(t, m, testSpec)
	dst := testDir(t)
	check := func() {
		t.Helper()
		requireError(t, ExportLegacy(dir, dst), ErrRegistryBusy)
		if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("busy export left a destination", err)
		}
	}
	check()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	check()
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ExportLegacy(dir, dst); err != nil {
		t.Fatal(err)
	}
	if err := privatefs.CheckFile(filepath.Join(dir, receiverLock)); err != nil {
		t.Fatal("lock file must remain private and reusable", err)
	}
	guard, err := lockReceiver(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer guard.Close()
	if lease, err := AcquireReceiver(dir); err == nil {
		lease.Close()
		t.Fatal("receiver ignored exclusive lease")
	} else {
		requireError(t, err, ErrRegistryBusy)
	}
}

// Exercise the final no-replace operation separately from the early check:
// a directory created between validation and publication must survive, even
// when it is empty. Only this attempt's staging area may be removed.
func TestLegacyPublicationPreservesConcurrentDestination(t *testing.T) {
	root := t.TempDir()
	dst := filepath.Join(root, "rollback")
	if err := privatefs.Mkdir(dst); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeLegacy(dst, []byte("authority"), []byte("registry"), map[string]string{"lab": "link"}); err == nil {
		t.Fatal("published over an existing directory")
	}
	after, err := os.Stat(dst)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("destination replaced")
	}
	if files, err := os.ReadDir(dst); err != nil || len(files) != 0 {
		t.Fatal("destination changed")
	}
	if files, err := os.ReadDir(root); err != nil || len(files) != 1 || files[0].Name() != "rollback" {
		t.Fatal("failed publish left staging files")
	}
}

func TestExportRequiresExistingRegistry(t *testing.T) {
	dir, dst := testDir(t), testDir(t)
	if err := privatefs.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	if err := ExportLegacy(dir, dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("uninitialized registry accepted", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("uninitialized directory changed")
	}
	if _, err := AcquireReceiver(""); !errors.Is(err, ErrInvalid) {
		t.Fatal("empty directory accepted", err)
	}
}
